package web

import (
	"context"
	"slices"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/monwire/plugin"
)

type schedHost struct{ s *Server }

// Unpaired, the lookup phases are off in this copy only, and so are the steps
// of a plugin that is off; the saved switches wait for the next pairing and
// the next Enable.
func (h schedHost) View() (schedule.SchedulePlan, []string) {
	h.s.cfgMu.RLock()
	defer h.s.cfgMu.RUnlock()
	sched := h.s.cfg.Schedule
	if !h.s.cfg.MonloaderPaired() {
		sched.LookupPTR, sched.LookupBooru = false, false
	}
	if len(sched.Plugins) > 0 {
		on := h.s.peers.Declared(h.s.cfg, plugin.SlotSchedule)
		sched.Plugins = slices.DeleteFunc(slices.Sorted(slices.Values(sched.Plugins)), func(action string) bool {
			return !slices.ContainsFunc(on, func(d plugins.Declared) bool { return d.Action() == action })
		})
	}
	return sched.Plan(), galleryNames(h.s.cfg.Entries())
}

func (h schedHost) PhaseLabel(action string) string {
	for _, d := range h.s.peers.Declared(h.s.cfgSnapshot(), plugin.SlotSchedule) {
		if d.Action() == action {
			return d.Slot.Label + " (" + d.Plugin.Name + ")"
		}
	}
	return action
}

func (h schedHost) RunPhase(ctx context.Context, action, gallery, run string, progress func(done, total int, message string)) error {
	return h.s.peers.RunPhase(ctx, func() plugins.Conf { return h.s.cfgSnapshot() }, action, gallery, run, func(t plugins.Task) { progress(t.Done, t.Total, t.Message) })
}

func (h schedHost) MaxFileSizeMB() int { return h.s.cfgSnapshot().Gallery.MaxFileSizeMB }

func (h schedHost) Naming(name string) files.Naming { return h.s.ingestNaming(name) }

func (h schedHost) MemoryMark() func(scope string) { return autotagMemoryMark() }
