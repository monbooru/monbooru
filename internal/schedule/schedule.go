// Package schedule runs the daily pass over a set's galleries: the clock
// trigger, the catch-up after a missed slot, and the actions each gallery
// is ticked for.
package schedule

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/jobs"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/relations"
	"github.com/monbooru/monbooru/internal/shared/fsx"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/tagger"
)

// Long enough that a cold start does not compete with the operator's
// first pages.
const graceDelay = 5 * time.Minute

// Past its slot by more than this, the clock was asleep or stepped: the
// slot goes to the catch-up rule instead of running late.
const wakeSlack = 2 * time.Minute

const catchUpRetry = time.Minute

type Host interface {
	// View is the schedule a pass reads, with the lookup phases off while
	// monloader is unpaired and the steps of plugins that are off left out,
	// and the configured gallery names.
	View() (config.ScheduleConfig, []string)
	Config() *config.Config
	Naming(name string) gallery.Naming
	// MemoryMark notes the memory in use; the func it returns logs the
	// peak over it for scope.
	MemoryMark() func(scope string)
	// RunPhase has a plugin do its step on one gallery and waits for it; run
	// names the pass, progress hears how far it is.
	RunPhase(ctx context.Context, action, gallery, run string, progress func(done, total int, message string)) error
	PhaseLabel(action string) string
}

// Lookups runs the two lookup phases, which speak monloader's protocol,
// under the job the pass started and returns the lines to record.
type Lookups interface {
	Usable() bool
	PTRReady() bool
	LookupPTR(ctx context.Context, cx *library.Gallery) ([]string, error)
	LookupOnline(ctx context.Context, cx *library.Gallery) ([]string, error)
}

type Scheduler struct {
	set       *library.Set
	jobs      *jobs.Manager
	host      Host
	lookups   Lookups
	statePath string
	done      <-chan struct{}
	// Buffered to 1 with non-blocking sends, so concurrent saves coalesce
	// into one wake-up.
	reload chan struct{}

	mu            sync.Mutex
	lastRun       time.Time
	lastDur       time.Duration
	lastInfo      string
	lookupInfo    []string
	autotagInfo   []string
	galleryOffset int
	catchUpDay    time.Time
}

// statePath keeps the last run out of the config: a timestamp rewritten
// nightly would show in every diff of the operator's file.
func New(set *library.Set, jm *jobs.Manager, host Host, lookups Lookups, statePath string, done <-chan struct{}) *Scheduler {
	return &Scheduler{set: set, jobs: jm, host: host, lookups: lookups, statePath: statePath, done: done, reload: make(chan struct{}, 1)}
}

func (s *Scheduler) RequestReload() {
	select {
	case s.reload <- struct{}{}:
	default:
	}
}

func (s *Scheduler) markCatchUpDay(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catchUpDay = at
}

func (s *Scheduler) catchUpFiredToday(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.catchUpDay.IsZero() && !localDayStart(now).After(localDayStart(s.catchUpDay))
}

func (s *Scheduler) nextOffset(n int) int {
	if n <= 1 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	start := s.galleryOffset % n
	s.galleryOffset = (start + 1) % n
	return start
}

func (s *Scheduler) recordLookup(lines ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookupInfo = append(s.lookupInfo, lines...)
}

func (s *Scheduler) clearLookup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookupInfo = nil
	s.autotagInfo = nil
}

func (s *Scheduler) recordAutotag(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.autotagInfo = append(s.autotagInfo, line)
}

// Run returns once done closes.
func (s *Scheduler) Run() {
	// Its own goroutine: the grace delay must not hold the clock trigger
	// unarmed, or a start shortly before schedule.time misses that day.
	go s.catchUp()
	for {
		next, ok := s.NextFire(time.Now())
		if !ok {
			select {
			case <-s.done:
				return
			case <-s.reload:
				continue
			case <-time.After(time.Hour):
				continue
			}
		}
		logx.Infof("scheduler: next run at %s (in %s)", next.Format(time.RFC3339), max(time.Until(next), 0).Round(time.Second))
	slot:
		for {
			wait, fire, missed := clockWake(next, time.Now())
			switch {
			case missed:
				logx.Infof("scheduler: the %s run went by while this machine was asleep", next.Format(time.RFC3339))
				go s.catchUp()
				break slot
			case fire:
				if s.clockFireOwed(time.Now()) {
					if sched, _ := s.host.View(); !s.RunNow() && sched.EffectiveMode() == config.ScheduleAtTimeCatchup {
						go s.catchUpAfter(catchUpRetry, catchUpRetry)
					}
				} else {
					logx.Infof("scheduler: today's pass already ran; skipping the clock trigger")
				}
				break slot
			}
			select {
			case <-s.done:
				return
			case <-s.reload:
				break slot
			case <-time.After(wait):
			}
		}
	}
}

// Timers run on a clock that stops in suspend, so the wall clock is
// re-read at least every minute.
func clockWake(next, now time.Time) (wait time.Duration, fire, missed bool) {
	if now.Before(next) {
		return min(next.Sub(now), time.Minute), false, false
	}
	if now.Sub(next) > wakeSlack {
		return 0, false, true
	}
	return 0, true, false
}

func (s *Scheduler) catchUp() { s.catchUpAfter(graceDelay, catchUpRetry) }

func (s *Scheduler) catchUpAfter(grace, retry time.Duration) {
	if !s.catchUpOwed() {
		return
	}
	for wait := grace; ; wait = retry {
		select {
		case <-s.done:
			return
		case <-time.After(wait):
		}
		// Re-read: the schedule may have changed during the wait.
		if !s.catchUpOwed() {
			return
		}
		if s.jobs.IsRunning() {
			continue
		}
		logx.Infof("scheduler: running the pass this machine was not awake for")
		s.markCatchUpDay(time.Now())
		if s.RunNow() {
			return
		}
	}
}

func (s *Scheduler) catchUpOwed() bool {
	sched, galleries := s.host.View()
	return shouldCatchUp(sched, galleries, s.LastRun(), time.Now())
}

// The clock skips only a day the startup catch-up covered, or a boot
// before schedule.time would run twice; a manual run does not spend the
// night's pass.
func (s *Scheduler) clockFireOwed(now time.Time) bool {
	sched, _ := s.host.View()
	if sched.EffectiveMode() != config.ScheduleAtTimeCatchup || !s.catchUpFiredToday(now) {
		return true
	}
	// A catch-up the job lane refused recorded no run, so the clock still
	// owes the day.
	return dayPassOwed(s.LastRun(), now)
}

// on_start has no clock trigger, so this check is its only once-per-day
// bound. at_time_catchup owes the most recent slot, so a morning boot
// after an evening slot that ran owes nothing.
func shouldCatchUp(sched config.ScheduleConfig, galleries []string, last, now time.Time) bool {
	switch sched.EffectiveMode() {
	case config.ScheduleAtTimeCatchup, config.ScheduleOnStart:
	default:
		return false
	}
	if !hasWork(sched, galleries) {
		return false
	}
	if t, err := parseTime(sched.Time); err == nil && sched.EffectiveMode() == config.ScheduleAtTimeCatchup {
		return last.Before(mostRecentSlot(t, now))
	}
	return dayPassOwed(last, now)
}

func mostRecentSlot(t clockTime, now time.Time) time.Time {
	local := now.In(time.Local)
	year, month, day := local.Date()
	slot := time.Date(year, month, day, t.hour, t.minute, 0, 0, time.Local)
	if slot.After(local) {
		slot = time.Date(year, month, day-1, t.hour, t.minute, 0, 0, time.Local)
	}
	return slot
}

// The local calendar day, not 24 hours: a boot slightly earlier than
// yesterday's run would otherwise skip a day.
func dayPassOwed(last, now time.Time) bool {
	return last.IsZero() || localDayStart(now).After(localDayStart(last))
}

func localDayStart(t time.Time) time.Time {
	local := t.In(time.Local)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
}

func firesAtTime(sched config.ScheduleConfig, galleries []string) bool {
	if !hasWork(sched, galleries) {
		return false
	}
	mode := sched.EffectiveMode()
	return mode == config.ScheduleAtTime || mode == config.ScheduleAtTimeCatchup
}

func (s *Scheduler) NextFire(now time.Time) (time.Time, bool) {
	sched, galleries := s.host.View()
	if !firesAtTime(sched, galleries) {
		return time.Time{}, false
	}
	t, err := parseTime(sched.Time)
	if err != nil {
		return time.Time{}, false
	}
	year, month, day := now.Date()
	fire := time.Date(year, month, day, t.hour, t.minute, 0, 0, now.Location())
	// A day the catch-up covered is skipped too, so its time is not the
	// next fire.
	if !fire.After(now) || !s.clockFireOwed(now) {
		// day+1, not Add(24h), which slips the local time by an hour
		// across DST.
		fire = time.Date(year, month, day+1, t.hour, t.minute, 0, 0, now.Location())
	}
	return fire, true
}

type clockTime struct{ hour, minute int }

func parseTime(v string) (clockTime, error) {
	t, err := time.Parse("15:04", v)
	if err != nil {
		return clockTime{}, err
	}
	return clockTime{hour: t.Hour(), minute: t.Minute()}, nil
}

func hasWork(sc config.ScheduleConfig, galleries []string) bool {
	for _, action := range sc.Actions() {
		for _, g := range galleries {
			if sc.RunsOn(action, g) {
				return true
			}
		}
	}
	return false
}

// RunNow runs a pass unless a job holds the lane. The lookup phases run
// last: an external limit can cut them short without costing the rest,
// and their writes must not interleave with autotag's.
func (s *Scheduler) RunNow() bool {
	r, err := s.jobs.Reserve()
	if err != nil {
		logx.Warnf("scheduler: skipping run (a job is already running)")
		return false
	}
	defer r.Release()

	started := time.Now()
	s.clearLookup()
	var failures []string
	cancelled := false
	defer func() {
		info := "OK"
		switch {
		case len(failures) > 0:
			info = strings.Join(failures, "; ")
		case cancelled:
			info = "cancelled"
		}
		// A pass the shutdown cut short stays owed, so the next boot's catch-up redoes it.
		s.recordRun(started, time.Since(started), info, !cancelled || !s.stopping())
	}()

	sched, _ := s.host.View()

	// Sorted, then rotated run to run: a budget too small for the first
	// gallery would otherwise starve the rest.
	names := s.set.Names()
	names = rotate(names, s.nextOffset(len(names)))

	// Without this check a cancel would stop only the current phase.
	abort := func() bool {
		if r.Cancelled() {
			logx.Infof("scheduler: run cancelled mid-flight; remaining phases skipped")
			cancelled = true
			return true
		}
		return false
	}
	phase := func(on bool, name string, run func() error) bool {
		if !on {
			return false
		}
		if err := run(); err != nil {
			failures = append(failures, name+": "+err.Error())
		}
		return abort()
	}

	for _, name := range names {
		if abort() {
			return true
		}
		cx := s.set.Get(name)
		runs := func(action string) bool { return sched.RunsOn(action, name) }
		if cx == nil || cx.Closed() || !slices.ContainsFunc(sched.Actions(), runs) {
			continue
		}
		logx.Infof("scheduler: running actions on gallery %q", name)

		if phase(runs(config.ActionSyncGallery) && !cx.Degraded, "sync "+name, func() error { return s.sync(r, cx) }) {
			return true
		}
		if phase(runs(config.ActionRemoveOrphans), "remove-orphans "+name, func() error { return s.removeOrphans(r, cx) }) {
			return true
		}
		if phase(runs(config.ActionRunAutoTaggers) && tagger.IsAvailable(s.host.Config()), "autotag "+name, func() error { return s.autotag(r, cx) }) {
			return true
		}
		if phase(runs(config.ActionFindRelationPairs), "find-pairs "+name, func() error { return s.findRelationPairs(r, cx) }) {
			return true
		}
		if phase(runs(config.ActionLookupPTR), "ptr-lookup "+name, func() error {
			switch {
			case !s.lookups.Usable():
				s.recordLookup("[" + name + "] Lookup skipped: monloader unreachable.")
			case !s.lookups.PTRReady():
				s.recordLookup("[" + name + "] PTR lookup skipped: monloader's index is not ready.")
			default:
				return s.lookup(r, cx, "ptr lookup", s.lookups.LookupPTR)
			}
			return nil
		}) {
			return true
		}
		if phase(runs(config.ActionLookupBooru), "online-lookup "+name, func() error {
			if !s.lookups.Usable() {
				s.recordLookup("[" + name + "] Online lookup skipped: monloader unreachable.")
				return nil
			}
			return s.lookup(r, cx, "online lookup", s.lookups.LookupOnline)
		}) {
			return true
		}
		for _, action := range sched.Plugins {
			if phase(runs(action), action+" "+name, func() error { return s.plugin(r, cx, action, started) }) {
				return true
			}
		}
	}
	return true
}

func (s *Scheduler) startPhase(r *jobs.Reservation, jobType, phase, gallery string) (context.Context, error) {
	if err := r.Start(jobType, gallery); err != nil {
		logx.Warnf("scheduler %s %q: %v", phase, gallery, err)
		return nil, err
	}
	return s.jobs.Context(), nil
}

func rotate(names []string, offset int) []string {
	if offset <= 0 || offset >= len(names) {
		return names
	}
	return append(append([]string(nil), names[offset:]...), names[:offset]...)
}

func (s *Scheduler) lookup(r *jobs.Reservation, cx *library.Gallery, phase string, run func(context.Context, *library.Gallery) ([]string, error)) error {
	ctx, err := s.startPhase(r, models.JobTypeLookup, phase, cx.Name)
	if err != nil {
		return err
	}
	lines, err := run(ctx, cx)
	s.recordLookup(lines...)
	return err
}

func (s *Scheduler) plugin(r *jobs.Reservation, cx *library.Gallery, action string, pass time.Time) error {
	ctx, err := s.startPhase(r, models.JobTypePlugin, action, cx.Name)
	if err != nil {
		return err
	}
	label := s.host.PhaseLabel(action)
	progress := func(done, total int, message string) {
		if message != "" {
			message = " - " + message
		}
		s.jobs.Update(done, total, fmt.Sprintf("[%s] %s%s", cx.Name, label, message))
	}
	progress(0, 0, "")
	started := time.Now()
	err = s.host.RunPhase(ctx, action, cx.Name, pass.UTC().Format(time.RFC3339), progress)
	said := err
	if err != nil && ctx.Err() == nil {
		logx.Warnf("scheduler %s %q: %v", action, cx.Name, err)
		said = fmt.Errorf("[%s] %s: %w", cx.Name, label, err)
	}
	if s.jobs.Settle(ctx, said,
		fmt.Sprintf("[%s] %s cancelled", cx.Name, label),
		fmt.Sprintf("[%s] %s done, %s.", cx.Name, label, time.Since(started).Round(time.Second))) == nil {
		return nil
	}
	return err
}

func (s *Scheduler) findRelationPairs(r *jobs.Reservation, cx *library.Gallery) error {
	ctx, err := s.startPhase(r, models.JobTypeRelations, "find-pairs", cx.Name)
	if err != nil {
		return err
	}
	rc := s.host.Config().Relations
	opts := relations.FindPairsOptions{
		Distance:         int(relations.IncrementalProbeDistance.Load()),
		Replace:          false,
		TagPairs:         rc.TagPairs,
		TagPairThreshold: config.ClampTagPairThreshold(rc.TagPairThreshold),
	}
	added, err := cx.FindPairs(ctx, opts, s.jobs.Update)
	return s.jobs.Settle(ctx, err,
		fmt.Sprintf("[%s] find-pairs cancelled (%d added)", cx.Name, added),
		fmt.Sprintf("[%s] find-pairs added %d %s.", cx.Name, added, models.Plural(added, "candidate", "candidates")))
}

func (s *Scheduler) sync(r *jobs.Reservation, cx *library.Gallery) error {
	ctx, err := s.startPhase(r, models.JobTypeSync, "sync", cx.Name)
	if err != nil {
		return err
	}
	result, err := cx.Sync(ctx, s.host.Config().Gallery.MaxFileSizeMB, s.host.Naming(cx.Name), s.jobs.Update, s.jobs.NoteChange)
	if err := s.jobs.Settle(ctx, err,
		fmt.Sprintf("[%s] sync cancelled (%s)", cx.Name, result.Summary()),
		fmt.Sprintf("[%s] %s", cx.Name, result.Summary())); err != nil {
		logx.Warnf("scheduler sync %q: %v", cx.Name, err)
		return err
	}
	return nil
}

func (s *Scheduler) removeOrphans(r *jobs.Reservation, cx *library.Gallery) error {
	ctx, err := s.startPhase(r, models.JobTypePruneThumbs, "orphans", cx.Name)
	if err != nil {
		return err
	}
	removed, processed, total, err := gallery.PruneOrphanThumbnails(ctx, cx.DB, cx.ThumbnailsPath, func(done, total int) {
		s.jobs.Update(done, total, fmt.Sprintf("[%s] pruning…", cx.Name))
	})
	s.jobs.Finish(err, ctx.Err() != nil,
		fmt.Sprintf("[%s] orphan sweep cancelled (%d/%d scanned, %d removed)", cx.Name, processed, total, removed),
		fmt.Sprintf("[%s] removed %d orphaned %s", cx.Name, removed, models.Plural(removed, "thumbnail", "thumbnails")))
	if err != nil {
		logx.Warnf("scheduler orphans %q: %v", cx.Name, err)
		return err
	}
	logx.Infof("scheduler: [%s] removed %d orphaned %s", cx.Name, removed, models.Plural(removed, "thumbnail", "thumbnails"))
	return nil
}

// autotagGroup is the images that lack a run of the same taggers.
type autotagGroup struct {
	taggers []string
	ids     []int64
}

// autotagBacklog is, for each tagger, the visible images it never read,
// lowest ids first and limit at most (0 for all), grouped by the taggers
// an image lacks so that one already read is not read again. When the
// limit cuts, the ids past after come first, then the lower ones, and last
// is the final one taken; it is 0 when nothing was cut.
func autotagBacklog(d *db.DB, ffmpeg bool, taggers []string, limit int, after int64) (_ []autotagGroup, last int64, _ error) {
	q := `SELECT id FROM images i WHERE is_missing = 0
		AND NOT EXISTS (SELECT 1 FROM image_tagger_runs r WHERE r.image_id = i.id AND r.tagger_name = ?)`
	// Without ffmpeg the tagger skips the types only it frames and records
	// no run, so they are left out rather than retried nightly.
	if !ffmpeg {
		var skip []string
		for _, ft := range models.FileTypes {
			if ft.Video || ft.FFmpegStill {
				skip = append(skip, "'"+ft.Name+"'")
			}
		}
		q += ` AND file_type NOT IN (` + strings.Join(skip, ", ") + `)`
	}
	lacks := map[int64][]string{}
	for _, name := range taggers {
		ids, err := db.QueryIDs(d.Read, q, name)
		if err != nil {
			return nil, 0, err
		}
		for _, id := range ids {
			lacks[id] = append(lacks[id], name)
		}
	}
	ids := slices.Sorted(maps.Keys(lacks))
	if limit > 0 && len(ids) > limit {
		i, _ := slices.BinarySearch(ids, after+1)
		ids = slices.Concat(ids[i:], ids[:i])[:limit]
		last = ids[limit-1]
	}
	var groups []autotagGroup
	at := map[string]int{}
	for _, id := range ids {
		key := strings.Join(lacks[id], "\x00")
		g, ok := at[key]
		if !ok {
			g = len(groups)
			at[key] = g
			groups = append(groups, autotagGroup{taggers: lacks[id]})
		}
		groups[g].ids = append(groups[g].ids, id)
	}
	return groups, last, nil
}

func (s *Scheduler) autotag(r *jobs.Reservation, cx *library.Gallery) error {
	cfg := s.host.Config()
	opts := cfg.Schedule.AutotagOptions()
	enabled := tagger.EnabledTaggersForGallery(cfg, cx.Name)
	if len(opts.Taggers) > 0 {
		enabled = slices.DeleteFunc(enabled, func(t tagger.TaggerStatus) bool { return !slices.Contains(opts.Taggers, t.Name) })
	}
	var only []string
	held := map[string]bool{}
	if len(opts.Workers) > 0 {
		up := tagger.CurrentPool().JobWorkers()
		only = workersUp(opts.Workers, up)
		for _, w := range up {
			if slices.Contains(only, w.Name) {
				for _, m := range w.Holds {
					held[m] = true
				}
			}
		}
	}
	var left, onDemand []string
	enabled = slices.DeleteFunc(enabled, func(t tagger.TaggerStatus) bool {
		switch {
		case len(opts.Workers) == 0:
			if t.OnDemand {
				onDemand = append(onDemand, t.Name)
			}
			return t.OnDemand
		case len(only) == 0 || held[t.Name]:
			return false
		}
		left = append(left, t.Name)
		return true
	})
	if len(onDemand) > 0 {
		s.recordAutotag(fmt.Sprintf("[%s] Auto-tag: %s left out, only an on-demand worker holds %s.", cx.Name, strings.Join(onDemand, ", "), models.Plural(len(onDemand), "it", "them")))
	}
	if len(left) > 0 {
		s.recordAutotag(fmt.Sprintf("[%s] Auto-tag: %s left out, no ticked worker holds %s.", cx.Name, strings.Join(left, ", "), models.Plural(len(left), "it", "them")))
	}
	if len(enabled) == 0 {
		return nil
	}
	names := make([]string, len(enabled))
	for i, t := range enabled {
		names[i] = t.Name
	}
	after := s.readState().AutotagAfter[cx.Name]
	groups, last, err := autotagBacklog(cx.DB, gallery.FFmpegAvailable(), names, opts.MaxImages, after)
	if err != nil {
		logx.Warnf("scheduler autotag %q: %v", cx.Name, err)
		return err
	}
	if len(groups) == 0 {
		return nil
	}
	if len(opts.Workers) > 0 && len(only) == 0 {
		s.recordAutotag(fmt.Sprintf("[%s] Auto-tag skipped: %s.", cx.Name, offline(opts.Workers)))
		return nil
	}
	started := time.Now()
	total := tagger.Result{Tagged: map[string]int{}}
	defer func() {
		n := total.Total()
		if n == 0 && total.Skipped == 0 {
			return
		}
		skipped := ""
		if total.Skipped > 0 {
			skipped = fmt.Sprintf(", %d skipped", total.Skipped)
		}
		s.recordAutotag(fmt.Sprintf("[%s] Auto-tag: %d %s%s%s, %s%s.", cx.Name, n, models.Plural(n, "image", "images"), total.Workers(), skipped, time.Since(started).Round(time.Second), total.KeptLine()))
	}()
	for _, g := range groups {
		if r.Cancelled() {
			return nil
		}
		run := slices.DeleteFunc(slices.Clone(enabled), func(t tagger.TaggerStatus) bool { return !slices.Contains(g.taggers, t.Name) })
		ctx, err := s.startPhase(r, models.JobTypeAutotag, "autotag", cx.Name)
		if err != nil {
			return err
		}
		peak := s.host.MemoryMark()
		res, err := tagger.RunOn(ctx, cx.Handle, cfg, g.ids, run, only, s.jobs)
		for name, n := range res.Tagged {
			total.Tagged[name] += n
		}
		total.Skipped += res.Skipped
		total.KeptSets = total.KeptSets || res.KeptSets
		finished, err := tagger.Settle(ctx, s.jobs, "["+cx.Name+"] ", "", len(g.ids), res, err)
		if finished {
			peak(fmt.Sprintf("scheduled %s %d %s", cx.Name, len(g.ids), models.Plural(len(g.ids), "image", "images")))
		}
		if err != nil {
			logx.Warnf("scheduler autotag %q: %v", cx.Name, err)
			return err
		}
	}
	if last != after {
		s.updateState(func(st *state) {
			if last == 0 {
				delete(st.AutotagAfter, cx.Name)
				return
			}
			if st.AutotagAfter == nil {
				st.AutotagAfter = map[string]int64{}
			}
			st.AutotagAfter[cx.Name] = last
		})
	}
	return nil
}

// workersUp keeps the named workers that can take a job now.
func workersUp(names []string, up []tagger.JobWorker) []string {
	var out []string
	for _, name := range names {
		if slices.ContainsFunc(up, func(w tagger.JobWorker) bool { return w.Name == name }) {
			out = append(out, name)
		}
	}
	return out
}

func offline(names []string) string {
	if len(names) == 1 {
		return names[0] + " is offline"
	}
	return "none of " + strings.Join(names, ", ") + " is up"
}

func (s *Scheduler) recordRun(started time.Time, dur time.Duration, info string, persist bool) {
	s.mu.Lock()
	s.lastRun, s.lastDur, s.lastInfo = started, dur, info
	s.mu.Unlock()
	// Persisted: the catch-up after a restart needs to know whether last
	// night ran.
	if persist {
		s.saveRun(started)
	}
}

func (s *Scheduler) stopping() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

type Status struct {
	LastRun     time.Time
	LastDur     time.Duration
	LastInfo    string
	NextRun     time.Time
	NextRunNote string
	LookupInfo  []string
	AutotagInfo []string
}

func (s *Scheduler) Status() Status {
	s.mu.Lock()
	st := Status{
		LastRun: s.lastRun, LastDur: s.lastDur, LastInfo: s.lastInfo,
		LookupInfo:  append([]string(nil), s.lookupInfo...),
		AutotagInfo: append([]string(nil), s.autotagInfo...),
	}
	s.mu.Unlock()
	// This process has not run a pass yet; the stored run is the last one.
	if st.LastRun.IsZero() {
		if last := s.LastRun(); !last.IsZero() {
			st.LastRun = last.Local()
		}
	}
	if next, ok := s.NextFire(time.Now()); ok {
		st.NextRun = next
		return st
	}
	sched, galleries := s.host.View()
	switch mode := sched.EffectiveMode(); {
	case mode == config.ScheduleOff:
		st.NextRunNote = "No next run scheduled (the schedule is off)."
	case mode == config.ScheduleOnStart:
		st.NextRunNote = "No next run scheduled (it runs at startup only)."
	case !slices.ContainsFunc(sched.Actions(), sched.Enabled):
		st.NextRunNote = "No next run scheduled (every action is off)."
	case !hasWork(sched, galleries):
		st.NextRunNote = "No next run scheduled (no gallery is ticked for the actions that are on)."
	default:
		st.NextRunNote = "No next run scheduled (the time of day is unreadable)."
	}
	return st
}

type state struct {
	LastRun time.Time `toml:"last_scheduled_run"`
	// AutotagAfter is, per gallery, the last image a capped auto-tag took.
	AutotagAfter map[string]int64 `toml:"autotag_after,omitempty"`
}

// LastRun is the last pass the state file records.
func (s *Scheduler) LastRun() time.Time { return s.readState().LastRun }

func (s *Scheduler) readState() state {
	var st state
	if _, err := toml.DecodeFile(s.statePath, &st); err != nil {
		if !os.IsNotExist(err) {
			logx.Warnf("schedule state: %v", err)
		}
		return state{}
	}
	return st
}

func (s *Scheduler) saveRun(at time.Time) {
	s.updateState(func(st *state) { st.LastRun = at.UTC() })
}

func (s *Scheduler) updateState(change func(*state)) {
	st := s.readState()
	change(&st)
	err := fsx.WriteAtomic(s.statePath, ".state.toml.*", func(f *os.File) error {
		return toml.NewEncoder(f).Encode(st)
	})
	if err != nil {
		logx.Warnf("schedule state: %v", err)
	}
}
