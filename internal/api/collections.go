package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/shared/contract"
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

	total, err := gallery.CountCollections(g.DB, filter, gallery.RankCeiling{})
	if serverError(w, err) {
		return
	}
	list, err := gallery.ListCollections(g.DB, filter, q.Get("sort"), limit, offset, gallery.RankCeiling{})
	if serverError(w, err) {
		return
	}
	results := make([]collectionResponse, 0, len(list))
	for _, c := range list {
		results = append(results, collectionResponse{ID: c.ID, Name: c.Name, Count: c.Count})
	}
	writePage(w, offset/limit+1, limit, total, results)
}

func (h *Handler) galleryAndCollection(w http.ResponseWriter, r *http.Request) (*library.Gallery, gallery.CollectionSummary, bool) {
	g, id, ok := h.galleryAndID(w, r)
	if !ok {
		return nil, gallery.CollectionSummary{}, false
	}
	c, err := gallery.CollectionByID(g.DB, id)
	if errors.Is(err, gallery.ErrNoCollection) {
		contract.WriteError(w, http.StatusNotFound, "not_found", err.Error())
		return nil, c, false
	}
	if serverError(w, err) {
		return nil, c, false
	}
	return g, c, true
}

func (h *Handler) getCollection(w http.ResponseWriter, r *http.Request) {
	if _, c, ok := h.galleryAndCollection(w, r); ok {
		contract.WriteJSON(w, http.StatusOK, collectionResponse{ID: c.ID, Name: c.Name, Count: c.Count})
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
	if !contract.DecodeJSON(w, r, &body, maxJSONBody) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		contract.WriteError(w, http.StatusBadRequest, "invalid_request", "name is required")
		return
	}
	if badRequest(w, validateImageCollection(name)) {
		return
	}
	if name == c.Name {
		contract.WriteJSON(w, http.StatusOK, collectionResponse{ID: c.ID, Name: c.Name, Count: c.Count})
		return
	}
	h.collectionJob(w, g, c.Name, "collection rename started", func(ctx context.Context, ids []int64) {
		n, cancelled, err := g.RenameCollection(ctx, h.jobs, ids, c.Name, name)
		h.jobs.Finish(err, cancelled, fmt.Sprintf("rename cancelled (%d/%d processed)", n, len(ids)),
			fmt.Sprintf("Renamed collection across %d %s.", n, models.Plural(n, "image", "images")))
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
			fmt.Sprintf("Removed %d %s from collection.", n, models.Plural(n, "image", "images")))
	})
}

func (h *Handler) collectionJob(w http.ResponseWriter, g *library.Gallery, name, started string, run func(ctx context.Context, ids []int64)) {
	if !h.startJob(w, g, models.JobTypeTag) {
		return
	}
	ids, err := gallery.CollectionMemberIDs(g.DB, name)
	if err != nil {
		h.jobs.Fail(err.Error())
		serverError(w, err)
		return
	}
	h.goJob(g, func(ctx context.Context) { run(ctx, ids) })
	writeJob(w, started)
}

// maxBatchIDs bounds the ids one call writes without a job.
const maxBatchIDs = 1000

// maxPosition leaves room for a batch after it.
const maxPosition = 1_000_000_000

func checkBatchIDs(w http.ResponseWriter, ids []int64) bool {
	if len(ids) == 0 || len(ids) > maxBatchIDs {
		contract.WriteError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("ids: want 1 to %d image ids", maxBatchIDs))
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
	if !contract.DecodeJSON(w, r, &body, maxJSONBody) || !checkBatchIDs(w, body.IDs) {
		return
	}
	if body.Position != nil && (*body.Position < 1 || *body.Position > maxPosition) {
		contract.WriteError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("position must be 1 to %d", maxPosition))
		return
	}
	if serverError(w, g.Edit(func(d *db.DB) error {
		if body.Position != nil {
			return gallery.PlaceInCollection(d, body.IDs, c.Name, *body.Position)
		}
		return gallery.AddCollectionToImages(d, body.IDs, c.Name)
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
	if !contract.DecodeJSON(w, r, &body, maxJSONBody) || !checkBatchIDs(w, body.IDs) {
		return
	}
	if serverError(w, g.Edit(func(d *db.DB) error { return gallery.RemoveCollectionFromImages(d, body.IDs, c.Name) })) {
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
	if !contract.DecodeJSON(w, r, &body, maxJSONBody) {
		return
	}
	if len(body.IDs) == 0 {
		contract.WriteError(w, http.StatusBadRequest, "invalid_request", "ids is required")
		return
	}
	if serverError(w, g.Edit(func(d *db.DB) error { return gallery.ReorderCollection(d, c.Name, body.IDs) })) {
		return
	}
	writeCollectionCount(w, g, c)
}

// A collection whose last member just left answers count 0 under its old id.
func writeCollectionCount(w http.ResponseWriter, g *library.Gallery, c gallery.CollectionSummary) {
	now, err := gallery.CollectionByID(g.DB, c.ID)
	if err != nil && !errors.Is(err, gallery.ErrNoCollection) {
		serverError(w, err)
		return
	}
	contract.WriteJSON(w, http.StatusOK, collectionResponse{ID: c.ID, Name: c.Name, Count: now.Count})
}
