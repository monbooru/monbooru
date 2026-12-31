package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/webui"
)

func (h *Handler) deleteSource(w http.ResponseWriter, r *http.Request) {
	source := r.PathValue("source")
	if tok := apitoken.Of(r); !plugins.Contract2(tok) || source != plugins.Source(tok.Paired) {
		httpx.WriteError(w, http.StatusForbidden, "not_yours", "a plugin takes off its own source's tags alone")
		return
	}
	if h.lock != nil {
		defer h.lock()()
	}
	g, ok := h.ResolveGallery(w, r)
	if !ok || !h.StartJob(w, g, jobs.JobTypeTag) {
		return
	}
	h.GoJob(g, func(ctx context.Context) {
		removed := 0
		err := g.Edit(func(*db.DB) error {
			var err error
			removed, err = files.DropSource(ctx, g.Handle, source, func(n, total int, _ string) { h.Jobs.Update(n, total, "removing "+source+"…") })
			return err
		})
		_ = h.Jobs.Settle(ctx, err, "removal of "+source+" cancelled",
			fmt.Sprintf("Removed %d %s of %s.", removed, webui.Plural(removed, "tag", "tags"), source))
	})
	api.WriteJob(w, "source removal started")
}
