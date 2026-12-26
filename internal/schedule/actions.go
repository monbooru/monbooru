// Package schedule holds monbooru's own actions of the daily pass.
package schedule

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/db"
	coregallery "github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	corerelations "github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/relations"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

// Lookups runs the two lookup phases, which speak monloader's protocol,
// under the job the pass started and returns the lines to record.
type Lookups interface {
	Usable() bool
	PTRReady() bool
	LookupPTR(ctx context.Context, cx *coregallery.Gallery) ([]string, error)
	LookupOnline(ctx context.Context, cx *coregallery.Gallery) ([]string, error)
}

// Steps are monbooru's own steps of the pass, with the lines the last
// pass left.
type Steps struct {
	s       *schedule.Scheduler
	lookups Lookups
	config  func() *config.Config

	mu          sync.Mutex
	lookupInfo  []string
	autotagInfo []string
}

// AddSteps adds auto-tag, the relation pairs and the two lookups to the
// pass of s, in that order: an external limit can cut the lookups short
// without costing the rest, and their writes must not interleave with
// auto-tag's.
func AddSteps(s *schedule.Scheduler, lookups Lookups, conf func() *config.Config) *Steps {
	ps := &Steps{s: s, lookups: lookups, config: conf}
	s.AddActions(ps.clearLookup,
		schedule.Action{Key: config.ActionRunAutoTaggers, Phase: "autotag", On: func(*schedule.Scheduler) bool { return tagger.IsAvailable(ps.config()) }, Run: ps.autotag},
		schedule.Action{Key: schedule.ActionFindRelationPairs, Phase: "find-pairs", Run: ps.findRelationPairs},
		schedule.Action{Key: config.ActionLookupPTR, Phase: "ptr-lookup", Run: ps.lookupPTR},
		schedule.Action{Key: config.ActionLookupBooru, Phase: "online-lookup", Run: ps.lookupOnline},
	)
	return ps
}

type Status struct {
	schedule.PassStatus
	LookupInfo  []string
	AutotagInfo []string
}

func (ps *Steps) Status() Status {
	st := Status{PassStatus: ps.s.Status()}
	ps.mu.Lock()
	st.LookupInfo = append([]string(nil), ps.lookupInfo...)
	st.AutotagInfo = append([]string(nil), ps.autotagInfo...)
	ps.mu.Unlock()
	return st
}

func (ps *Steps) lookupPTR(s *schedule.Scheduler, r *jobs.Reservation, cx *coregallery.Gallery) error {
	switch {
	case !ps.lookups.Usable():
		ps.recordLookup("[" + cx.Name + "] Lookup skipped: monloader unreachable.")
	case !ps.lookups.PTRReady():
		ps.recordLookup("[" + cx.Name + "] PTR lookup skipped: monloader's index is not ready.")
	default:
		return ps.lookup(s, r, cx, "ptr lookup", ps.lookups.LookupPTR)
	}
	return nil
}

func (ps *Steps) lookupOnline(s *schedule.Scheduler, r *jobs.Reservation, cx *coregallery.Gallery) error {
	if !ps.lookups.Usable() {
		ps.recordLookup("[" + cx.Name + "] Online lookup skipped: monloader unreachable.")
		return nil
	}
	return ps.lookup(s, r, cx, "online lookup", ps.lookups.LookupOnline)
}

func (ps *Steps) recordLookup(lines ...string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.lookupInfo = append(ps.lookupInfo, lines...)
}

func (ps *Steps) clearLookup() {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.lookupInfo = nil
	ps.autotagInfo = nil
}

func (ps *Steps) recordAutotag(line string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.autotagInfo = append(ps.autotagInfo, line)
}

func (ps *Steps) lookup(s *schedule.Scheduler, r *jobs.Reservation, cx *coregallery.Gallery, phase string, run func(context.Context, *coregallery.Gallery) ([]string, error)) error {
	ctx, err := s.StartPhase(r, models.JobTypeLookup, phase, cx.Name)
	if err != nil {
		return err
	}
	lines, err := run(ctx, cx)
	ps.recordLookup(lines...)
	return err
}

func (ps *Steps) findRelationPairs(s *schedule.Scheduler, r *jobs.Reservation, cx *coregallery.Gallery) error {
	ctx, err := s.StartPhase(r, jobs.JobTypeRelations, "find-pairs", cx.Name)
	if err != nil {
		return err
	}
	rc := ps.config().Relations
	opts := corerelations.FindPairsOptions{
		Distance:         int(relations.IncrementalProbeDistance.Load()),
		Replace:          false,
		TagPairs:         rc.TagPairs,
		TagPairThreshold: config.ClampTagPairThreshold(rc.TagPairThreshold),
	}
	added, err := library.FindPairs(ctx, cx, opts, s.Jobs.Update)
	return s.Jobs.Settle(ctx, err,
		fmt.Sprintf("[%s] find-pairs cancelled (%d added)", cx.Name, added),
		fmt.Sprintf("[%s] find-pairs added %d %s.", cx.Name, added, webui.Plural(added, "candidate", "candidates")))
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
			if pt := models.PictureTypeOf(ft); pt.Video || pt.FFmpegStill {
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

func (ps *Steps) autotag(s *schedule.Scheduler, r *jobs.Reservation, cx *coregallery.Gallery) error {
	cfg := ps.config()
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
		ps.recordAutotag(fmt.Sprintf("[%s] Auto-tag: %s left out, only an on-demand worker holds %s.", cx.Name, strings.Join(onDemand, ", "), webui.Plural(len(onDemand), "it", "them")))
	}
	if len(left) > 0 {
		ps.recordAutotag(fmt.Sprintf("[%s] Auto-tag: %s left out, no ticked worker holds %s.", cx.Name, strings.Join(left, ", "), webui.Plural(len(left), "it", "them")))
	}
	if len(enabled) == 0 {
		return nil
	}
	names := make([]string, len(enabled))
	for i, t := range enabled {
		names[i] = t.Name
	}
	after := autotagAfter(s.Kept(autotagAfterKey))[cx.Name]
	groups, last, err := autotagBacklog(cx.DB, gallery.FFmpegAvailable(), names, opts.MaxImages, after)
	if err != nil {
		logx.Warnf("scheduler autotag %q: %v", cx.Name, err)
		return err
	}
	if len(groups) == 0 {
		return nil
	}
	if len(opts.Workers) > 0 && len(only) == 0 {
		ps.recordAutotag(fmt.Sprintf("[%s] Auto-tag skipped: %s.", cx.Name, offline(opts.Workers)))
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
		ps.recordAutotag(fmt.Sprintf("[%s] Auto-tag: %d %s%s%s, %s%s.", cx.Name, n, webui.Plural(n, "image", "images"), total.Workers(), skipped, time.Since(started).Round(time.Second), total.KeptLine()))
	}()
	for _, g := range groups {
		if r.Cancelled() {
			return nil
		}
		run := slices.DeleteFunc(slices.Clone(enabled), func(t tagger.TaggerStatus) bool { return !slices.Contains(g.taggers, t.Name) })
		ctx, err := s.StartPhase(r, models.JobTypeAutotag, "autotag", cx.Name)
		if err != nil {
			return err
		}
		peak := s.Host.MemoryMark()
		res, err := tagger.RunOn(ctx, cx.Handle, cfg, g.ids, run, only, s.Jobs)
		for name, n := range res.Tagged {
			total.Tagged[name] += n
		}
		total.Skipped += res.Skipped
		total.KeptSets = total.KeptSets || res.KeptSets
		finished, err := tagger.Settle(ctx, s.Jobs, "["+cx.Name+"] ", "", len(g.ids), res, err)
		if finished {
			peak(fmt.Sprintf("scheduled %s %d %s", cx.Name, len(g.ids), webui.Plural(len(g.ids), "image", "images")))
		}
		if err != nil {
			logx.Warnf("scheduler autotag %q: %v", cx.Name, err)
			return err
		}
	}
	if last != after {
		s.Keep(autotagAfterKey, func(kept any) any {
			places := autotagAfter(kept)
			if last == 0 {
				delete(places, cx.Name)
			} else {
				places[cx.Name] = last
			}
			if len(places) == 0 {
				return nil
			}
			return places
		})
	}
	return nil
}

// autotagAfterKey keeps, per gallery, the last image a capped auto-tag
// took.
const autotagAfterKey = "autotag_after"

func autotagAfter(kept any) map[string]int64 {
	places := map[string]int64{}
	if m, ok := kept.(map[string]any); ok {
		for name, v := range m {
			if id, ok := v.(int64); ok {
				places[name] = id
			}
		}
	}
	return places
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
