package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire"
)

// ResolverFunc resolves an empty name to the active gallery.
type ResolverFunc func(name string) (*gallery.Gallery, bool)

// Library is the API any app over a folder of files has: the gallery
// selector, the job slot, and the routes of tags, categories, collections
// and the current job. An app holds it and mounts its own routes beside.
type Library struct {
	Jobs     *jobs.Manager
	Resolver ResolverFunc
	header   string
	queued   func() int
}

// NewLibrary selects a request's gallery by its gallery query parameter,
// else by the header of that name.
func NewLibrary(jobManager *jobs.Manager, resolver ResolverFunc, header string) *Library {
	return &Library{Jobs: jobManager, Resolver: resolver, header: header}
}

// WithQueued gives the current job's answer the count of jobs the app
// holds waiting outside the job slot.
func (h *Library) WithQueued(queued func() int) *Library {
	h.queued = queued
	return h
}

// Routes is the table the library's routes go in: moncore's shell.Routes
// in an app.
type Routes interface {
	API(pattern, scope string, h http.HandlerFunc)
}

func (h *Library) Mount(rt Routes) {
	rt.API("GET /api/v1/tags", "", h.listTags)
	rt.API("POST /api/v1/tags", "", h.createTag)
	rt.API("POST /api/v1/tags/aliases", "", h.createAlias)
	rt.API("POST /api/v1/tags/merge", "", h.mergeTags)
	rt.API("POST /api/v1/tags/resolve", "", h.resolveTags)
	rt.API("GET /api/v1/tags/suggest", "", h.suggestTags)
	rt.API("GET /api/v1/tags/{id}", "", h.getTag)
	rt.API("PATCH /api/v1/tags/{id}", "", h.patchTag)
	rt.API("DELETE /api/v1/tags/{id}", "", h.deleteTag)
	rt.API("GET /api/v1/tags/{id}/implications", "", h.listImplications)
	rt.API("POST /api/v1/tags/{id}/implications", "", h.addImplication)
	rt.API("DELETE /api/v1/tags/{id}/implications/{impliedID}", "", h.removeImplication)

	rt.API("GET /api/v1/categories", "", h.listCategories)
	rt.API("POST /api/v1/categories", "", h.createCategory)
	rt.API("PATCH /api/v1/categories/{id}", "", h.patchCategory)
	rt.API("DELETE /api/v1/categories/{id}", "", h.deleteCategory)

	rt.API("GET /api/v1/collections", "", h.listCollections)
	rt.API("GET /api/v1/collections/{id}", "", h.getCollection)
	rt.API("PATCH /api/v1/collections/{id}", "", h.patchCollection)
	rt.API("DELETE /api/v1/collections/{id}", "", h.deleteCollection)
	rt.API("POST /api/v1/collections/{id}/images", "", h.addCollectionImages)
	rt.API("DELETE /api/v1/collections/{id}/images", "", h.removeCollectionImages)
	rt.API("PUT /api/v1/collections/{id}/order", "", h.orderCollection)

	rt.API("GET /api/v1/jobs/current", "", h.currentJob)
}

const MaxJSONBody = 16 << 20

func (h *Library) ResolveGallery(w http.ResponseWriter, r *http.Request) (*gallery.Gallery, bool) {
	name := cmp.Or(strings.TrimSpace(r.URL.Query().Get("gallery")), strings.TrimSpace(r.Header.Get(h.header)))
	g, ok := h.Resolver(name)
	if !ok {
		if name == "" {
			httpx.WriteError(w, http.StatusServiceUnavailable, monwire.CodeAPIDisabled, "no active gallery")
		} else {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_gallery", "unknown gallery: "+name)
		}
		return nil, false
	}
	return g.As(plugins.EventSource(apitoken.Of(r))), true
}

func (h *Library) GalleryAndID(w http.ResponseWriter, r *http.Request) (*gallery.Gallery, int64, bool) {
	g, ok := h.ResolveGallery(w, r)
	if !ok {
		return nil, 0, false
	}
	id, ok := httpx.PathInt64(w, r, "id")
	if !ok {
		return nil, 0, false
	}
	return g, id, true
}

func ServerError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if !errors.Is(err, context.Canceled) {
		logx.Warnf("api: %v", err)
	}
	httpx.WriteError(w, http.StatusInternalServerError, monwire.CodeInternal, err.Error())
	return true
}

func BadRequest(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, err.Error())
	return true
}

func WritePage(w http.ResponseWriter, page, limit, total int, results any) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"page":    page,
		"limit":   limit,
		"total":   total,
		"results": results,
	})
}

func ParsePage(r *http.Request, defaultLimit, maxLimit int) (offset, limit int) {
	q := r.URL.Query()
	page, limit := httpx.PageParams(q.Get("page"), cmp.Or(q.Get("limit"), q.Get("page_size")), min(defaultLimit, maxLimit), maxLimit)
	return (page - 1) * limit, limit
}

// ReachedOrigin is the origin on the host the request reached. The scheme
// comes from base_url, which a TLS-terminating proxy hides from the
// listener.
func ReachedOrigin(baseURL string, r *http.Request) string {
	scheme := "http"
	if strings.HasPrefix(baseURL, "https://") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
