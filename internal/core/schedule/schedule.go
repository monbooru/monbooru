// Package schedule runs the daily pass over a set's galleries: the clock
// trigger, the catch-up after a missed slot, and the actions each gallery
// is ticked for.
package schedule

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/moncore/fsx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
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
	View() (SchedulePlan, []string)
	MaxFileSizeMB() int
	Naming(name string) files.Naming
	// MemoryMark notes the memory in use; the func it returns logs the
	// peak over it for scope.
	MemoryMark() func(scope string)
	// RunPhase has a plugin do its step on one gallery and waits for it; run
	// names the pass, progress hears how far it is.
	RunPhase(ctx context.Context, action, gallery, run string, progress func(done, total int, message string)) error
	PhaseLabel(action string) string
}

type Scheduler struct {
	set       *gallery.Set
	Jobs      *jobs.Manager
	Host      Host
	statePath string
	done      <-chan struct{}
	// Buffered to 1 with non-blocking sends, so concurrent saves coalesce
	// into one wake-up.
	reload  chan struct{}
	actions []Action
	resets  []func()

	mu            sync.Mutex
	lastRun       time.Time
	lastDur       time.Duration
	lastInfo      string
	galleryOffset int
	catchUpDay    time.Time
}

// statePath keeps the last run out of the config: a timestamp rewritten
// nightly would show in every diff of the operator's file.
func New(set *gallery.Set, jm *jobs.Manager, host Host, statePath string, done <-chan struct{}) *Scheduler {
	return &Scheduler{set: set, Jobs: jm, Host: host, statePath: statePath, done: done, reload: make(chan struct{}, 1)}
}

// An Action is a step an app adds to the pass. It runs on each gallery
// ticked for Key, after the orphan sweep and in the order added, when On
// is nil or says yes; Phase names it in the pass's failures.
type Action struct {
	Key, Phase string
	On         func(*Scheduler) bool
	Run        func(*Scheduler, *jobs.Reservation, *gallery.Gallery) error
}

// AddActions adds an app's steps to the pass, before any pass runs; reset
// runs as each pass starts.
func (s *Scheduler) AddActions(reset func(), actions ...Action) {
	s.actions = append(s.actions, actions...)
	s.resets = append(s.resets, reset)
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

func (s *Scheduler) resetActions() {
	for _, reset := range s.resets {
		reset()
	}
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
					if sched, _ := s.Host.View(); !s.RunNow() && sched.EffectiveMode() == ScheduleAtTimeCatchup {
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
		if s.Jobs.IsRunning() {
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
	sched, galleries := s.Host.View()
	return shouldCatchUp(sched, galleries, s.LastRun(), time.Now())
}

// The clock skips only a day the startup catch-up covered, or a boot
// before schedule.time would run twice; a manual run does not spend the
// night's pass.
func (s *Scheduler) clockFireOwed(now time.Time) bool {
	sched, _ := s.Host.View()
	if sched.EffectiveMode() != ScheduleAtTimeCatchup || !s.catchUpFiredToday(now) {
		return true
	}
	// A catch-up the job lane refused recorded no run, so the clock still
	// owes the day.
	return dayPassOwed(s.LastRun(), now)
}

// on_start has no clock trigger, so this check is its only once-per-day
// bound. at_time_catchup owes the most recent slot, so a morning boot
// after an evening slot that ran owes nothing.
func shouldCatchUp(sched SchedulePlan, galleries []string, last, now time.Time) bool {
	switch sched.EffectiveMode() {
	case ScheduleAtTimeCatchup, ScheduleOnStart:
	default:
		return false
	}
	if !hasWork(sched, galleries) {
		return false
	}
	if t, err := parseTime(sched.Time); err == nil && sched.EffectiveMode() == ScheduleAtTimeCatchup {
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

func firesAtTime(sched SchedulePlan, galleries []string) bool {
	if !hasWork(sched, galleries) {
		return false
	}
	mode := sched.EffectiveMode()
	return mode == ScheduleAtTime || mode == ScheduleAtTimeCatchup
}

func (s *Scheduler) NextFire(now time.Time) (time.Time, bool) {
	sched, galleries := s.Host.View()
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

func hasWork(sc SchedulePlan, galleries []string) bool {
	for _, action := range sc.Actions {
		for _, g := range galleries {
			if sc.RunsOn(action, g) {
				return true
			}
		}
	}
	return false
}

// RunNow runs a pass unless a job holds the lane.
func (s *Scheduler) RunNow() bool {
	r, err := s.Jobs.Reserve()
	if err != nil {
		logx.Warnf("scheduler: skipping run (a job is already running)")
		return false
	}
	defer r.Release()

	started := time.Now()
	s.resetActions()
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

	sched, _ := s.Host.View()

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
		if cx == nil || cx.Closed() || !slices.ContainsFunc(sched.Actions, runs) {
			continue
		}
		logx.Infof("scheduler: running actions on gallery %q", name)

		if phase(runs(ActionSyncGallery) && !cx.Degraded, "sync "+name, func() error { return s.sync(r, cx) }) {
			return true
		}
		if phase(runs(ActionRemoveOrphans), "remove-orphans "+name, func() error { return s.removeOrphans(r, cx) }) {
			return true
		}
		for _, a := range s.actions {
			if phase(runs(a.Key) && (a.On == nil || a.On(s)), a.Phase+" "+name, func() error { return a.Run(s, r, cx) }) {
				return true
			}
		}
		for _, action := range sched.Plugins {
			if phase(runs(action), action+" "+name, func() error { return s.plugin(r, cx, action, started) }) {
				return true
			}
		}
	}
	return true
}

func (s *Scheduler) StartPhase(r *jobs.Reservation, jobType, phase, gallery string) (context.Context, error) {
	if err := r.Start(jobType, gallery); err != nil {
		logx.Warnf("scheduler %s %q: %v", phase, gallery, err)
		return nil, err
	}
	return s.Jobs.Context(), nil
}

func rotate(names []string, offset int) []string {
	if offset <= 0 || offset >= len(names) {
		return names
	}
	return append(append([]string(nil), names[offset:]...), names[:offset]...)
}

func (s *Scheduler) plugin(r *jobs.Reservation, cx *gallery.Gallery, action string, pass time.Time) error {
	ctx, err := s.StartPhase(r, jobs.JobTypePlugin, action, cx.Name)
	if err != nil {
		return err
	}
	label := s.Host.PhaseLabel(action)
	progress := func(done, total int, message string) {
		if message != "" {
			message = " - " + message
		}
		s.Jobs.Update(done, total, fmt.Sprintf("[%s] %s%s", cx.Name, label, message))
	}
	progress(0, 0, "")
	started := time.Now()
	err = s.Host.RunPhase(ctx, action, cx.Name, pass.UTC().Format(time.RFC3339), progress)
	said := err
	if err != nil && ctx.Err() == nil {
		logx.Warnf("scheduler %s %q: %v", action, cx.Name, err)
		said = fmt.Errorf("[%s] %s: %w", cx.Name, label, err)
	}
	if s.Jobs.Settle(ctx, said,
		fmt.Sprintf("[%s] %s cancelled", cx.Name, label),
		fmt.Sprintf("[%s] %s done, %s.", cx.Name, label, time.Since(started).Round(time.Second))) == nil {
		return nil
	}
	return err
}

func (s *Scheduler) sync(r *jobs.Reservation, cx *gallery.Gallery) error {
	ctx, err := s.StartPhase(r, jobs.JobTypeSync, "sync", cx.Name)
	if err != nil {
		return err
	}
	result, err := cx.Sync(ctx, s.Host.MaxFileSizeMB(), s.Host.Naming(cx.Name), s.Jobs.Update, s.Jobs.NoteChange)
	if err := s.Jobs.Settle(ctx, err,
		fmt.Sprintf("[%s] sync cancelled (%s)", cx.Name, result.Summary()),
		fmt.Sprintf("[%s] %s", cx.Name, result.Summary())); err != nil {
		logx.Warnf("scheduler sync %q: %v", cx.Name, err)
		return err
	}
	return nil
}

func (s *Scheduler) removeOrphans(r *jobs.Reservation, cx *gallery.Gallery) error {
	ctx, err := s.StartPhase(r, jobs.JobTypePruneThumbs, "orphans", cx.Name)
	if err != nil {
		return err
	}
	removed, processed, total, err := files.PruneOrphanThumbnails(ctx, cx.DB, cx.ThumbnailsPath, func(done, total int) {
		s.Jobs.Update(done, total, fmt.Sprintf("[%s] pruning…", cx.Name))
	})
	s.Jobs.Finish(err, ctx.Err() != nil,
		fmt.Sprintf("[%s] orphan sweep cancelled (%d/%d scanned, %d removed)", cx.Name, processed, total, removed),
		fmt.Sprintf("[%s] removed %d orphaned %s", cx.Name, removed, webui.Plural(removed, "thumbnail", "thumbnails")))
	if err != nil {
		logx.Warnf("scheduler orphans %q: %v", cx.Name, err)
		return err
	}
	logx.Infof("scheduler: [%s] removed %d orphaned %s", cx.Name, removed, webui.Plural(removed, "thumbnail", "thumbnails"))
	return nil
}

func (s *Scheduler) recordRun(started time.Time, dur time.Duration, info string, persist bool) {
	s.mu.Lock()
	s.lastRun, s.lastDur, s.lastInfo = started, dur, info
	s.mu.Unlock()
	// Persisted: the catch-up after a restart needs to know whether last
	// night ran.
	if persist {
		s.SaveRun(started)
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

type PassStatus struct {
	LastRun     time.Time
	LastDur     time.Duration
	LastInfo    string
	NextRun     time.Time
	NextRunNote string
}

func (s *Scheduler) Status() PassStatus {
	s.mu.Lock()
	st := PassStatus{LastRun: s.lastRun, LastDur: s.lastDur, LastInfo: s.lastInfo}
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
	sched, galleries := s.Host.View()
	switch mode := sched.EffectiveMode(); {
	case mode == ScheduleOff:
		st.NextRunNote = "No next run scheduled (the schedule is off)."
	case mode == ScheduleOnStart:
		st.NextRunNote = "No next run scheduled (it runs at startup only)."
	case !slices.ContainsFunc(sched.Actions, sched.Enabled):
		st.NextRunNote = "No next run scheduled (every action is off)."
	case !hasWork(sched, galleries):
		st.NextRunNote = "No next run scheduled (no gallery is ticked for the actions that are on)."
	default:
		st.NextRunNote = "No next run scheduled (the time of day is unreadable)."
	}
	return st
}

// state is the state file: the last pass, and what an action keeps there
// between passes under its own key.
type state map[string]any

const lastRunKey = "last_scheduled_run"

// LastRun is the last pass the state file records.
func (s *Scheduler) LastRun() time.Time {
	t, _ := s.ReadState()[lastRunKey].(time.Time)
	return t
}

func (s *Scheduler) ReadState() state {
	st := state{}
	_, err := toml.DecodeFile(s.statePath, &st)
	if _, isTime := st[lastRunKey].(time.Time); err == nil && st[lastRunKey] != nil && !isTime {
		err = fmt.Errorf("%s is not a time", lastRunKey)
	}
	if err != nil {
		if !os.IsNotExist(err) {
			logx.Warnf("schedule state: %v", err)
		}
		return state{}
	}
	return st
}

// Kept is what an action keeps between passes under key of the state file.
func (s *Scheduler) Kept(key string) any { return s.ReadState()[key] }

// Keep replaces what is kept under key with what change makes of it; nil
// drops it.
func (s *Scheduler) Keep(key string, change func(kept any) any) {
	s.updateState(func(st state) {
		if v := change(st[key]); v != nil {
			st[key] = v
		} else {
			delete(st, key)
		}
	})
}

func (s *Scheduler) SaveRun(at time.Time) {
	s.updateState(func(st state) { st[lastRunKey] = at.UTC() })
}

func (s *Scheduler) updateState(change func(state)) {
	st := s.ReadState()
	change(st)
	if _, ok := st[lastRunKey]; !ok {
		st[lastRunKey] = time.Time{}
	}
	err := fsx.WriteAtomic(s.statePath, ".state.toml.*", func(f *os.File) error {
		return toml.NewEncoder(f).Encode(st)
	})
	if err != nil {
		logx.Warnf("schedule state: %v", err)
	}
}
