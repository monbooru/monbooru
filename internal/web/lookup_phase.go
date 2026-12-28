package web

import (
	"context"
	"fmt"
	"net/http"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/moncore/app/shell"
)

// Honours the ladder and the budget, so it cannot be leaned on to burn a
// day's quota.
func (s *Server) lookupDuePost(w http.ResponseWriter, r *http.Request) {
	cx := s.Active()
	if cx == nil {
		shell.WriteInlineFlash(w, "err", "no active gallery")
		return
	}
	if !s.ml.Usable() {
		shell.WriteInlineFlash(w, "err", "monloader is unreachable")
		return
	}
	s.cfgMu.RLock()
	sched := s.cfg.Schedule
	s.cfgMu.RUnlock()
	if !sched.LookupPTR && !sched.LookupBooru {
		shell.WriteInlineFlash(w, "err", "no lookup is enabled in Settings > Schedule")
		return
	}
	ptrOn := sched.RunsOn(config.ActionLookupPTR, cx.Name)
	booruOn := sched.RunsOn(config.ActionLookupBooru, cx.Name)
	if !ptrOn && !booruOn {
		shell.WriteInlineFlash(w, "err", fmt.Sprintf("lookups are off for gallery %q in Settings > Schedule", cx.Name))
		return
	}
	s.GoJob(w, models.JobTypeLookup, "Lookup started.", func(ctx context.Context) {
		s.ml.LookupDue(ctx, cx, ptrOn, booruOn)
	})
}
