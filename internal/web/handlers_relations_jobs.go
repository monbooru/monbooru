package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

func (s *Server) findRelationPairsPost(w http.ResponseWriter, r *http.Request) {
	cx, ok := s.relationsForm(w, r)
	if !ok {
		return
	}
	s.cfgMu.RLock()
	distance := s.cfg.Relations.DefaultDistance
	tagPairs := s.cfg.Relations.TagPairs
	tagPairThreshold := s.cfg.Relations.TagPairThreshold
	s.cfgMu.RUnlock()
	if n, err := strconv.Atoi(r.FormValue("distance")); err == nil && n >= 0 && n <= config.MaxPhashDistance {
		distance = n
	}
	replace := r.FormValue("replace") == "true"
	// A typed confirm, so a bare replace=true from curl or a bookmark
	// cannot wipe the queue.
	if replace && r.FormValue("confirm") != "REBUILD" {
		shell.ExternalErr(w, r, "replace=true requires confirm=REBUILD.", http.StatusBadRequest)
		return
	}

	opts := relations.FindPairsOptions{
		Distance:         distance,
		Replace:          replace,
		TagPairs:         tagPairs,
		TagPairThreshold: config.ClampTagPairThreshold(tagPairThreshold),
	}
	s.goJob(w, jobs.JobTypeRelations, "Find-pairs started.", func(ctx context.Context) {
		added, err := library.FindPairs(ctx, cx, opts, func(processed, total int, phase string) {
			s.jobs.Update(processed, total, fmt.Sprintf("find-pairs: %s", phase))
		})
		_ = s.jobs.Settle(ctx, err,
			fmt.Sprintf("find-pairs cancelled (%d added)", added),
			fmt.Sprintf("find-pairs added %d candidate%s.", added, webui.Plural(added, "", "s")))
	})
}

func (s *Library[C]) resetSkippedPost(w http.ResponseWriter, r *http.Request) {
	cx, ok := s.relationsForm(w, r)
	if !ok {
		return
	}
	n, err := cx.RelationsSvc.ResetSkipped(r.Context())
	if err != nil {
		logx.Warnf("reset skipped: %v", err)
		shell.ExternalErr(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	shell.WriteInlineFlash(w, "ok", fmt.Sprintf("Reset %d skipped pair%s.", n, webui.Plural(int(n), "", "s")))
}
