package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/plugins"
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
	g, ok := h.resolveGallery(w, r)
	if !ok || !h.startJob(w, g, jobs.JobTypeTag) {
		return
	}
	h.goJob(g, func(ctx context.Context) {
		removed := 0
		err := g.Edit(func(*db.DB) error {
			var err error
			removed, err = gallery.DropSource(ctx, g.Handle, source, func(n, total int, _ string) { h.jobs.Update(n, total, "removing "+source+"…") })
			return err
		})
		_ = h.jobs.Settle(ctx, err, "removal of "+source+" cancelled",
			fmt.Sprintf("Removed %d %s of %s.", removed, webui.Plural(removed, "tag", "tags"), source))
	})
	writeJob(w, "source removal started")
}
