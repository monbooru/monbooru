package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/galleryext"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/webui"
)

func (s *Server) findRelationPairsPost(w http.ResponseWriter, r *http.Request) {
	cx, ok := s.RelationsForm(w, r)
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
	s.GoJob(w, jobs.JobTypeRelations, "Find-pairs started.", func(ctx context.Context) {
		added, err := galleryext.FindPairs(ctx, cx, opts, func(processed, total int, phase string) {
			s.Jobs.Update(processed, total, fmt.Sprintf("find-pairs: %s", phase))
		})
		_ = s.Jobs.Settle(ctx, err,
			fmt.Sprintf("find-pairs cancelled (%d added)", added),
			fmt.Sprintf("find-pairs added %d candidate%s.", added, webui.Plural(added, "", "s")))
	})
}
