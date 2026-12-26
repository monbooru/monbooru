package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
)

type collectionResponse struct {
	// Absent while a rename is moving the members left under this name.
	ID    int64  `json:"id,omitempty"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func (h *Handler) listCollections(w http.ResponseWriter, r *http.Request) {
	g, ok := h.resolveGallery(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	filter := q.Get("q")
	offset, limit := parsePage(r, 100, 500)

	total, err := collections.CountCollections(g.DB, filter, item.RankCeiling{})
	if serverError(w, err) {
		return
	}
	list, err := collections.ListCollections(g.DB, filter, q.Get("sort"), limit, offset, item.RankCeiling{})
	if serverError(w, err) {
		return
	}
	results := make([]collectionResponse, 0, len(list))
	for _, c := range list {
		results = append(results, collectionResponse{ID: c.ID, Name: c.Name, Count: c.Count})
	}
	writePage(w, offset/limit+1, limit, total, results)
}

func (h *Handler) galleryAndCollection(w http.ResponseWriter, r *http.Request) (*gallery.Gallery, collections.CollectionSummary, bool) {
	g, id, ok := h.galleryAndID(w, r)
	if !ok {
		return nil, collections.CollectionSummary{}, false
	}
	c, err := collections.CollectionByID(g.DB, id)
	if errors.Is(err, collections.ErrNoCollection) {
		httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, err.Error())
		return nil, c, false
	}
	if serverError(w, err) {
		return nil, c, false
	}
	return g, c, true
}

func (h *Handler) getCollection(w http.ResponseWriter, r *http.Request) {
	if _, c, ok := h.galleryAndCollection(w, r); ok {
		httpx.WriteJSON(w, http.StatusOK, collectionResponse{ID: c.ID, Name: c.Name, Count: c.Count})
	}
}

func (h *Handler) patchCollection(w http.ResponseWriter, r *http.Request) {
	g, c, ok := h.galleryAndCollection(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxJSONBody) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "name is required")
		return
	}
	if badRequest(w, validateCollectionName(name)) {
		return
	}
	if name == c.Name {
		httpx.WriteJSON(w, http.StatusOK, collectionResponse{ID: c.ID, Name: c.Name, Count: c.Count})
		return
	}
	h.collectionJob(w, g, c.Name, "collection rename started", func(ctx context.Context, ids []int64) {
		n, cancelled, err := g.RenameCollection(ctx, h.jobs, ids, c.Name, name)
		h.jobs.Finish(err, cancelled, fmt.Sprintf("rename cancelled (%d/%d processed)", n, len(ids)),
			fmt.Sprintf("Renamed collection across %d %s.", n, webui.Plural(n, "image", "images")))
	})
}

func (h *Handler) deleteCollection(w http.ResponseWriter, r *http.Request) {
	g, c, ok := h.galleryAndCollection(w, r)
	if !ok {
		return
	}
	h.collectionJob(w, g, c.Name, "collection dissolve started", func(ctx context.Context, ids []int64) {
		n, cancelled, err := g.DissolveCollection(ctx, h.jobs, ids, c.Name)
		h.jobs.Finish(err, cancelled, fmt.Sprintf("collection cancelled (%d/%d processed)", n, len(ids)),
			fmt.Sprintf("Removed %d %s from collection.", n, webui.Plural(n, "image", "images")))
	})
}

func (h *Handler) collectionJob(w http.ResponseWriter, g *gallery.Gallery, name, started string, run func(ctx context.Context, ids []int64)) {
	if !h.startJob(w, g, jobs.JobTypeTag) {
		return
	}
	ids, err := collections.CollectionMemberIDs(g.DB, name)
	if err != nil {
		h.jobs.Fail(err.Error())
		serverError(w, err)
		return
	}
	h.goJob(g, func(ctx context.Context) { run(ctx, ids) })
	writeJob(w, started)
}

const maxBatchIDs = 1000

// maxPosition leaves room for a batch after it.
const maxPosition = 1_000_000_000

func checkBatchIDs(w http.ResponseWriter, ids []int64) bool {
	if len(ids) == 0 || len(ids) > maxBatchIDs {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, fmt.Sprintf("ids: want 1 to %d image ids", maxBatchIDs))
		return false
	}
	return true
}

func (h *Handler) addCollectionImages(w http.ResponseWriter, r *http.Request) {
	g, c, ok := h.galleryAndCollection(w, r)
	if !ok {
		return
	}
	var body struct {
		IDs      []int64 `json:"ids"`
		Position *int    `json:"position"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxJSONBody) || !checkBatchIDs(w, body.IDs) {
		return
	}
	if body.Position != nil && (*body.Position < 1 || *body.Position > maxPosition) {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, fmt.Sprintf("position must be 1 to %d", maxPosition))
		return
	}
	if serverError(w, g.Edit(func(d *db.DB) error {
		if body.Position != nil {
			return collections.PlaceInCollection(d, body.IDs, c.Name, *body.Position)
		}
		return collections.AddCollectionToImages(d, body.IDs, c.Name)
	})) {
		return
	}
	writeCollectionCount(w, g, c)
}

func (h *Handler) removeCollectionImages(w http.ResponseWriter, r *http.Request) {
	g, c, ok := h.galleryAndCollection(w, r)
	if !ok {
		return
	}
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxJSONBody) || !checkBatchIDs(w, body.IDs) {
		return
	}
	if serverError(w, g.Edit(func(d *db.DB) error { return collections.RemoveCollectionFromImages(d, body.IDs, c.Name) })) {
		return
	}
	writeCollectionCount(w, g, c)
}

func (h *Handler) orderCollection(w http.ResponseWriter, r *http.Request) {
	g, c, ok := h.galleryAndCollection(w, r)
	if !ok {
		return
	}
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxJSONBody) {
		return
	}
	if len(body.IDs) == 0 {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "ids is required")
		return
	}
	if serverError(w, g.Edit(func(d *db.DB) error { return collections.ReorderCollection(d, c.Name, body.IDs) })) {
		return
	}
	writeCollectionCount(w, g, c)
}

// A collection whose last member just left answers count 0 under its old id.
func writeCollectionCount(w http.ResponseWriter, g *gallery.Gallery, c collections.CollectionSummary) {
	now, err := collections.CollectionByID(g.DB, c.ID)
	if err != nil && !errors.Is(err, collections.ErrNoCollection) {
		serverError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, collectionResponse{ID: c.ID, Name: c.Name, Count: now.Count})
}
