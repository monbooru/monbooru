package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
)

// refusedPlacement writes the refusal of a folder or a name monbooru
// cannot use, or of a call that names neither.
func refusedPlacement(w http.ResponseWriter, g *gallery.Gallery, p gallery.Placement, err error) bool {
	if err == nil {
		err = p.CheckFolder(g.Boundary())
	}
	if err == nil && p.Folder == nil && !p.Renames() {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "a folder or a name is required")
		return true
	}
	if err != nil {
		httpx.WriteError(w, http.StatusUnprocessableEntity, monwire.CodeInvalidRequest, err.Error())
		return true
	}
	return false
}

func (h *Handler) moveImage(w http.ResponseWriter, r *http.Request) {
	g, id, ok := h.galleryAndExistingID(w, r)
	if !ok {
		return
	}
	var body struct {
		Folder *string `json:"folder"`
		Name   string  `json:"name"`
	}
	if !httpx.DecodeJSON(w, r, &body, api.MaxJSONBody) {
		return
	}
	p, err := gallery.ParsePlacement(body.Folder, body.Name, false)
	if refusedPlacement(w, g, p, err) || !h.StartJob(w, g, jobs.JobTypeMove) {
		return
	}
	ctx := h.Jobs.Context()
	g.WaitIngests(ctx)
	path, err := h.placeOne(ctx, g, p, 0, 1, id)
	if err != nil {
		h.Jobs.Fail(err.Error())
		httpx.WriteError(w, http.StatusUnprocessableEntity, monwire.CodeInvalidRequest, err.Error())
		return
	}
	h.Jobs.Complete("Moved 1 image.")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"path": path})
}

func (h *Handler) placeOne(ctx context.Context, g *gallery.Gallery, p gallery.Placement, i, total int, id int64) (string, error) {
	folder, name, err := g.Destination(ctx, p, i, total, id)
	if err != nil {
		return "", err
	}
	res, err := g.PlaceImage(id, folder, name)
	if err != nil {
		return "", err
	}
	return res.NewCanonicalPath, nil
}

func (h *Handler) moveImages(w http.ResponseWriter, r *http.Request) {
	g, ok := h.ResolveGallery(w, r)
	if !ok {
		return
	}
	var body struct {
		IDs      []int64 `json:"ids"`
		Folder   *string `json:"folder"`
		Template string  `json:"template"`
	}
	if !httpx.DecodeJSON(w, r, &body, api.MaxJSONBody) || !api.CheckBatchIDs(w, body.IDs) {
		return
	}
	var ids []int64
	for _, id := range body.IDs {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	p, err := gallery.ParsePlacement(body.Folder, body.Template, true)
	if refusedPlacement(w, g, p, err) || !imagesExist(w, g, ids) || !h.StartJob(w, g, jobs.JobTypeMove) {
		return
	}
	h.GoJob(g, func(ctx context.Context) { h.runMove(ctx, g, p, ids) })
	api.WriteJob(w, "move started")
}

func (h *Handler) runMove(ctx context.Context, g *gallery.Gallery, p gallery.Placement, ids []int64) {
	total := len(ids)
	h.Jobs.Update(0, total, "moving…")
	done, failed := 0, 0
	for i, id := range ids {
		if ctx.Err() != nil {
			break
		}
		if _, err := h.placeOne(ctx, g, p, i, total, id); err != nil {
			logx.Warnf("api: move %d: %v", id, err)
			failed++
		} else {
			done++
		}
		h.Jobs.Update(i+1, total, "moving…")
	}
	summary := fmt.Sprintf("Moved %d %s.", done, webui.Plural(done, "image", "images"))
	if failed > 0 {
		summary = fmt.Sprintf("Moved %d %s, %d failed.", done, webui.Plural(done, "image", "images"), failed)
	}
	h.Jobs.Finish(nil, ctx.Err() != nil, fmt.Sprintf("move cancelled (%d/%d moved)", done, total), summary)
}
