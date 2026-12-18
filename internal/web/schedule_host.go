package web

import (
	"context"
	"slices"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

type schedHost struct{ s *Server }

// Unpaired, the lookup phases are off in this copy only, and so are the steps
// of a plugin that is off; the saved switches wait for the next pairing and
// the next Enable.
func (h schedHost) View() (config.ScheduleConfig, []string) {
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
	return sched, galleryNames(h.s.cfg.Galleries)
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
	return h.s.peers.RunPhase(ctx, h.s.cfgSnapshot(), action, gallery, run, func(t plugins.Task) { progress(t.Done, t.Total, t.Message) })
}

func (h schedHost) Config() *config.Config { return h.s.cfgSnapshot() }

func (h schedHost) Naming(name string) gallery.Naming { return h.s.ingestNaming(name) }

func (h schedHost) MemoryMark() func(scope string) { return autotagMemoryMark() }
