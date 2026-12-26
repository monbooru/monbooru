package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/monwire"
)

type categoryResponse struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	IsBuiltin bool   `json:"is_builtin"`
	Position  int    `json:"position"`
}

func toCategoryResponse(c tags.TagCategory) categoryResponse {
	return categoryResponse{ID: c.ID, Name: c.Name, Color: c.Color, IsBuiltin: c.IsBuiltin, Position: c.Position}
}

// ErrCategoryNotFound is a 404 here but a 400 for a tag op, where the
// category is only referenced.
func writeCategoryError(w http.ResponseWriter, err error) {
	if writeSentinelError(w, err, []sentinelStatus{
		{tags.ErrCategoryNotFound, http.StatusNotFound, monwire.CodeNotFound},
		{tags.ErrCategoryExists, http.StatusConflict, monwire.CodeConflict},
		{tags.ErrTagGlobal, http.StatusConflict, monwire.CodeConflict},
		{tags.ErrBuiltinCategory, http.StatusBadRequest, monwire.CodeInvalidRequest},
		{tags.ErrBuiltinCategoryName, http.StatusBadRequest, monwire.CodeInvalidRequest},
		{tags.ErrInvalidCategoryName, http.StatusBadRequest, monwire.CodeInvalidRequest},
		{tags.ErrInvalidCategoryColor, http.StatusBadRequest, monwire.CodeInvalidRequest},
		{tags.ErrReservedCategoryName, http.StatusBadRequest, monwire.CodeInvalidRequest},
		{tags.ErrInvalidMoveTarget, http.StatusBadRequest, monwire.CodeInvalidRequest},
		{tags.ErrRatingTagImmutable, http.StatusBadRequest, monwire.CodeInvalidRequest},
		{tags.ErrRatingCategoryClosed, http.StatusBadRequest, monwire.CodeInvalidRequest},
	}) {
		return
	}
	var collision *tags.ErrCategoryMoveCollision
	if errors.As(err, &collision) {
		httpx.WriteError(w, http.StatusConflict, monwire.CodeConflict, err.Error())
		return
	}
	ServerError(w, err)
}

func (h *Library) listCategories(w http.ResponseWriter, r *http.Request) {
	g, ok := h.ResolveGallery(w, r)
	if !ok {
		return
	}
	cats, err := g.TagSvc.ListCategories()
	if ServerError(w, err) {
		return
	}
	out := make([]categoryResponse, 0, len(cats))
	for _, c := range cats {
		out = append(out, toCategoryResponse(c))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (h *Library) createCategory(w http.ResponseWriter, r *http.Request) {
	g, ok := h.ResolveGallery(w, r)
	if !ok {
		return
	}
	var body struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	if !httpx.DecodeJSON(w, r, &body, MaxJSONBody) {
		return
	}
	color := cmp.Or(strings.TrimSpace(body.Color), "#888888")
	cat, err := g.TagSvc.CreateCategory(body.Name, color)
	if err != nil {
		writeCategoryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, toCategoryResponse(*cat))
}

// The color is checked before the rename so a bad one can't leave a
// half-applied edit.
func (h *Library) patchCategory(w http.ResponseWriter, r *http.Request) {
	g, id, ok := h.GalleryAndID(w, r)
	if !ok {
		return
	}
	var body struct {
		Name  *string `json:"name"`
		Color *string `json:"color"`
	}
	if !httpx.DecodeJSON(w, r, &body, MaxJSONBody) {
		return
	}
	if body.Name == nil && body.Color == nil {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "name or color is required")
		return
	}
	if body.Color != nil && !tags.IsValidCategoryColor(strings.TrimSpace(*body.Color)) {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, tags.ErrInvalidCategoryColor.Error())
		return
	}
	if body.Name != nil {
		if err := g.TagSvc.RenameCategory(id, *body.Name); err != nil {
			writeCategoryError(w, err)
			return
		}
	}
	if body.Color != nil {
		if err := g.TagSvc.UpdateCategoryColor(id, strings.TrimSpace(*body.Color)); err != nil {
			writeCategoryError(w, err)
			return
		}
	}
	cat, err := g.TagSvc.GetCategory(id)
	if err != nil {
		writeCategoryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toCategoryResponse(cat))
}

func (h *Library) deleteCategory(w http.ResponseWriter, r *http.Request) {
	g, id, ok := h.GalleryAndID(w, r)
	if !ok {
		return
	}
	var body struct {
		Action   string `json:"action"`
		TargetID int64  `json:"target_id"`
	}
	// An empty body is the default move to general.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxJSONBody)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		httpx.RefuseJSONBody(w, err, MaxJSONBody)
		return
	}
	action := cmp.Or(body.Action, "move")
	if action != "move" && action != "delete_all" {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "action must be 'move' or 'delete_all'")
		return
	}
	if err := g.TagSvc.DeleteCategoryMoveOrDelete(id, action, body.TargetID); err != nil {
		writeCategoryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
