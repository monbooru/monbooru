package api

import (
	"cmp"
	"errors"
	"net/http"
	"slices"

	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/tagname"
)

const maxResolveNames = 500

// resolveTags answers what the gallery would do with each name on arrival,
// without creating anything.
func (h *Library) resolveTags(w http.ResponseWriter, r *http.Request) {
	g, ok := h.ResolveGallery(w, r)
	if !ok {
		return
	}
	var body loader.ResolveRequest
	if !httpx.DecodeJSON(w, r, &body, MaxJSONBody) {
		return
	}
	if len(body.Names) == 0 || len(body.Names) > maxResolveNames {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "names takes 1 to 500 entries")
		return
	}
	results := make([]loader.ResolvedTag, 0, len(body.Names))
	implied := make([][]int64, len(body.Names))
	var impliedIDs []int64
	for i, raw := range body.Names {
		res := loader.ResolvedTag{Name: raw, Implies: []string{}}
		catID, bare, err := tags.ResolveCategoryTag(g.DB, raw)
		if err != nil && !errors.Is(err, tags.ErrEmptyFormName) {
			ServerError(w, err)
			return
		}
		name, verr := bare, err
		if verr == nil {
			name, verr = g.TagSvc.ValidateTagIn(bare, catID)
		}
		if verr != nil {
			res.Status, res.Reason = loader.ResolveRefused, verr.Error()
			results = append(results, res)
			continue
		}
		tag, err := g.TagSvc.FindTag(name, catID)
		switch {
		case errors.Is(err, tags.ErrTagNotFound):
			res.Status = loader.ResolveNew
		case err != nil:
			ServerError(w, err)
			return
		case tag.Rejected:
			res.Status = loader.ResolveRejected
		case tag.Name != name || tag.CategoryID != catID:
			canonical, err := g.TagSvc.GetTag(tag.ID)
			if ServerError(w, err) {
				return
			}
			res.Status, res.ResolvesTo = loader.ResolveAlias, tagname.Form(canonical.CategoryName, canonical.Name)
		default:
			res.Status = loader.ResolveExists
		}
		if err == nil && !tag.Rejected {
			closure, err := g.TagSvc.ImplicationClosure(tag.ID)
			if ServerError(w, err) {
				return
			}
			implied[i] = closure[1:]
			impliedIDs = append(impliedIDs, closure[1:]...)
		}
		results = append(results, res)
	}
	byID, err := g.TagSvc.GetTags(impliedIDs)
	if ServerError(w, err) {
		return
	}
	for i, ids := range implied {
		names := make([]*tags.Tag, 0, len(ids))
		for _, id := range ids {
			if t := byID[id]; t != nil {
				names = append(names, t)
			}
		}
		slices.SortFunc(names, func(a, b *tags.Tag) int { return cmp.Compare(a.Name, b.Name) })
		for _, t := range names {
			results[i].Implies = append(results[i].Implies, tagname.Form(t.CategoryName, t.Name))
		}
	}
	httpx.WriteJSON(w, http.StatusOK, loader.ResolveResponse{Results: results})
}
