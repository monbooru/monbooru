// Package api implements the /api/v1/ REST handlers for monbooru.
package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire"
)

type Handler struct {
	*api.Library
	// Must return a snapshot: settings rewrites the live config under a
	// lock this package does not hold.
	cfg         func() *config.Config
	version     string
	lock        func() (unlock func())
	fetchStatus func(galleryName string, imageID int64, state, message string)
	memoryMark  func() func(scope string)
	done        <-chan struct{}
	eventsRead  func(plugin, gallery string, next int64)
	clientReads func()
	favicon     func() string

	autotagMu       sync.Mutex
	autotagQueue    []queuedAutotag
	autotagDraining bool

	eventWaitsMu sync.Mutex
	eventWaits   map[string]int
}

// GalleryHeader names the gallery a call is for, beside ?gallery=.
const GalleryHeader = "X-Monbooru-Gallery"

func New(cfg func() *config.Config, jobManager *jobs.Manager, resolver api.ResolverFunc, version string) *Handler {
	h := &Handler{cfg: cfg, version: version}
	h.Library = api.NewLibrary(jobManager, resolver, GalleryHeader).WithQueued(h.queuedAutotags)
	return h
}

func (h *Handler) queuedAutotags() int {
	h.autotagMu.Lock()
	defer h.autotagMu.Unlock()
	return len(h.autotagQueue)
}

func (h *Handler) WithFetchStatus(record func(galleryName string, imageID int64, state, message string)) *Handler {
	h.fetchStatus = record
	return h
}

func (h *Handler) recordFetch(g *gallery.Gallery, imageID int64, state, message string) {
	if h.fetchStatus != nil {
		h.fetchStatus(g.Name, imageID, state, message)
	}
}

func (h *Handler) refuse(w http.ResponseWriter, g *gallery.Gallery, imageID int64, fetchMsg string, status int, code, msg string) {
	h.recordFetch(g, imageID, "error", fetchMsg)
	httpx.WriteError(w, status, code, msg)
}

// WithMemoryMark: mark runs at an auto-tag job's start, and the func it
// returns logs the peak.
func (h *Handler) WithMemoryMark(mark func() func(scope string)) *Handler {
	h.memoryMark = mark
	return h
}

// WithDone stops the queued auto-tag uploads from starting a job once done
// closes.
func (h *Handler) WithDone(done <-chan struct{}) *Handler {
	h.done = done
	return h
}

// WithEventsRead tells read which cursor a plugin was given on a gallery's
// event log.
func (h *Handler) WithEventsRead(read func(plugin, gallery string, next int64)) *Handler {
	h.eventsRead = read
	return h
}

// WithClientReads tells read that a client that is no plugin reads the event
// log, before it does.
func (h *Handler) WithClientReads(read func()) *Handler {
	h.clientReads = read
	return h
}

// WithFavicon gives the booru layer the web UI's icon URL, which the theme
// in use decides.
func (h *Handler) WithFavicon(url func() string) *Handler {
	h.favicon = url
	return h
}

// WithGalleryLock hands the routes the gallery lock, which none of their
// callers holds: a route takes it once its body is read, and lets go of it
// before a file's bytes.
func (h *Handler) WithGalleryLock(lock func() (unlock func())) *Handler {
	h.lock = lock
	return h
}

// The file cap is checked by each upload route; the slack only bounds a push's metadata fields.
const multipartMetaSlack = 8 << 20

// A slow push holding the gallery lock while its body arrives would stall
// every request queued behind a gallery switch.
func (h *Handler) bodyThenLock(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if isMultipart(r.Header.Get("Content-Type")) {
			if maxBytes := int64(h.cfg().Gallery.MaxFileSizeMB) * 1024 * 1024; maxBytes > 0 {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes+multipartMetaSlack)
			}
			defer func() {
				if r.MultipartForm != nil {
					_ = r.MultipartForm.RemoveAll()
				}
			}()
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
					httpx.WriteError(w, http.StatusRequestEntityTooLarge, monwire.CodeFileTooLarge, "file exceeds max size")
				} else {
					httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "invalid multipart body")
				}
				return
			}
		} else {
			readAhead(r)
		}
		if h.lock != nil {
			defer h.lock()()
		}
		next(w, r)
	}
}

// readAhead takes a JSON body in, with the byte past the cap that a handler
// refuses it by. A read that fails here fails again in the handler.
func readAhead(r *http.Request) {
	read, _ := io.ReadAll(io.LimitReader(r.Body, api.MaxJSONBody+1))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(read), r.Body), r.Body}
}

// lockedRoutes registers routes that run under the gallery lock.
type lockedRoutes struct {
	free *shell.Routes
	h    *Handler
}

func (rt lockedRoutes) API(pattern, scope string, next http.HandlerFunc) {
	rt.free.API(pattern, scope, func(w http.ResponseWriter, r *http.Request) {
		readAhead(r)
		if rt.h.lock != nil {
			defer rt.h.lock()()
		}
		next(w, r)
	})
}

// afterLock serves the file plan resolves once the gallery lock is let go: a
// switch queued behind a slow download would stall every request after it.
func (h *Handler) afterLock(plan func(http.ResponseWriter, *http.Request) (string, bool)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		path, ok := func() (string, bool) {
			if h.lock != nil {
				defer h.lock()()
			}
			return plan(w, r)
		}()
		if ok {
			http.ServeFile(w, r, path)
		}
	}
}

func (h *Handler) uploadDestination() (folder, name string) {
	cfg := h.cfg()
	return cfg.Gallery.DefaultUploadFolder, cfg.Gallery.DefaultUploadName
}

// imagesExist answers 404 for the first of ids that names no image.
func imagesExist(w http.ResponseWriter, g *gallery.Gallery, ids []int64) bool {
	placeholders, args := db.InPlaceholders(ids)
	found, err := db.QueryIDs(g.DB.Read, `SELECT id FROM images WHERE id IN (`+placeholders+`)`, args...)
	if api.ServerError(w, err) {
		return false
	}
	for _, id := range ids {
		if !slices.Contains(found, id) {
			httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, fmt.Sprintf("image %d not found", id))
			return false
		}
	}
	return true
}

// Without the probe, a tag add on a missing id still creates its tags
// before failing.
func (h *Handler) galleryAndExistingID(w http.ResponseWriter, r *http.Request) (*gallery.Gallery, int64, bool) {
	g, id, ok := h.GalleryAndID(w, r)
	if !ok {
		return nil, 0, false
	}
	exists, err := imageExists(g, id)
	if api.ServerError(w, err) {
		return nil, 0, false
	}
	if !exists {
		httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, "image not found")
		return nil, 0, false
	}
	return g, id, true
}

func (h *Handler) Mount(free *shell.Routes) {
	rt := lockedRoutes{free, h}
	free.API("POST /api/v1/images", "", h.bodyThenLock(h.createImage))
	rt.API("GET /api/v1/images/search", "", h.searchImages)
	rt.API("GET /api/v1/images/{id}", "", h.getImage)
	rt.API("PATCH /api/v1/images/{id}", "", h.patchImage)
	rt.API("DELETE /api/v1/images/{id}", "", h.deleteImage)
	rt.API("GET /api/v1/images/{id}/tags", "", h.listImageTags)
	rt.API("POST /api/v1/images/{id}/tags", "", h.addImageTags)
	rt.API("DELETE /api/v1/images/{id}/tags", "", h.removeImageTags)
	rt.API("POST /api/v1/images/{id}/enrich", "", h.enrichImage)
	rt.API("POST /api/v1/images/{id}/fetch-status", "", h.fetchStatusReport)
	rt.API("POST /api/v1/images/move", "", h.moveImages)
	rt.API("POST /api/v1/images/{id}/move", "", h.moveImage)
	rt.API("POST /api/v1/images/autotag", "", h.autotagImages)
	rt.API("POST /api/v1/images/{id}/autotag", "", h.autotagImage)

	rt.API("PUT /api/v1/images/data/{key}", "", h.putPluginData)
	rt.API("PUT /api/v1/images/{id}/data/{key}", "", h.putImageData)
	rt.API("DELETE /api/v1/images/{id}/data/{key}", monwire.ScopeWrite, h.deleteImageData)

	free.API("GET /api/v1/images/{id}/file", "", h.afterLock(h.imageFile))
	free.API("POST /api/v1/images/{id}/file", "", h.bodyThenLock(h.replaceImageFile))
	free.API("GET /api/v1/images/{id}/still", "", h.serveImageStill)
	free.API("GET /api/v1/images/{id}/thumbnail", "", h.afterLock(h.thumbnail))
	free.API("GET /api/v1/images/{id}/page/{n}", "", h.afterLock(h.mangaPage(picture.EnsureMangaPage)))
	free.API("GET /api/v1/images/{id}/page/{n}/thumb", "", h.afterLock(h.mangaPage(picture.EnsureMangaPageThumb)))

	h.Library.Mount(rt)

	free.API("DELETE /api/v1/sources/{source}", "", h.deleteSource)
	// It waits for an event up to half a minute, and takes the lock at each
	// look.
	free.API("GET /api/v1/events", "", h.listEvents)
	rt.API("GET /api/v1/galleries", "", h.listGalleries)
	rt.API("GET /api/v1/folders", "", h.listFolders)
	rt.API("GET /api/v1/folders/search", "", h.searchFolders)
	rt.API("GET /api/v1/taggers", "", h.listTaggers)
	rt.API("GET /api/v1/tagger/rules", "", h.listTaggerRules)

	rt.API("GET /api/v1/images/{id}/relations", "", h.relationsForImage)
	rt.API("POST /api/v1/relations", "", h.addRelation)
	rt.API("DELETE /api/v1/relations", "", h.removeRelation)

	h.mountBooru(free)

	free.Unguarded("GET /api/v1/openapi.json", h.openAPIJSON)
	free.Unguarded("GET /api/v1/docs", h.openAPIDocs)

	free.Unguarded("OPTIONS /api/v1/", h.preflight)

	free.API("GET /api/v1/", "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/" {
			httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, "endpoint not found: "+r.Method+" "+r.URL.Path)
			return
		}
		server := h.cfg().Server
		httpx.WriteJSON(w, http.StatusOK, monwire.Info{
			API:          monwire.AppMonbooru,
			Version:      h.version,
			Docs:         "/api/v1/docs",
			OpenAPI:      "/api/v1/openapi.json",
			MonbooruURL:  session.SelfURL(server.BaseURL, r),
			MonloaderURL: session.ReachableURL(server.MonloaderURL, r),
		})
	})
	free.API("/api/v1/", "", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, "endpoint not found: "+r.Method+" "+r.URL.Path)
	})
}

func requireID(w http.ResponseWriter, v int64, name string) bool {
	if v == 0 {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, name+" required")
		return false
	}
	return true
}

func SetCORS(w http.ResponseWriter, r *http.Request, cfg *config.Config) bool {
	w.Header().Set("Vary", "Origin")
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if !corsAllowed(cfg, r, origin) {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	// Content-Disposition is not CORS-safelisted; without this a browser
	// client loses the download's filename.
	w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition")
	return true
}

// CORSOK writes the 403 itself when SetCORS refuses the origin.
func CORSOK(w http.ResponseWriter, r *http.Request, cfg *config.Config) bool {
	if SetCORS(w, r, cfg) {
		return true
	}
	httpx.WriteError(w, http.StatusForbidden, "forbidden", "CORS: origin not allowed")
	return false
}

// The arrival address counts alongside base_url: a base_url left at
// "localhost" would otherwise refuse the page monbooru itself just served.
func corsAllowed(cfg *config.Config, r *http.Request, origin string) bool {
	if self := requestOrigin(cfg, r); self != "" && origin == self {
		return true
	}
	// Origin never ends in a slash; base_url may.
	if origin == strings.TrimRight(cfg.Server.BaseURL, "/") {
		return true
	}
	return slices.ContainsFunc(cfg.Server.CORSOrigins, func(allowed string) bool {
		return allowed == "*" || allowed == origin
	})
}

// Empty unless Host is a literal address: Host is client-supplied, so a
// rebound or forged name would vouch for itself.
func requestOrigin(cfg *config.Config, r *http.Request) string {
	name := r.Host
	if h, _, err := net.SplitHostPort(name); err == nil {
		name = h
	}
	name = strings.Trim(name, "[]")
	if name != "localhost" && net.ParseIP(name) == nil {
		return ""
	}
	return api.ReachedOrigin(cfg.Server.BaseURL, r)
}

// Outside auth: a preflight never carries credentials.
func (h *Handler) preflight(w http.ResponseWriter, r *http.Request) {
	cfg := h.cfg()
	if !CORSOK(w, r, cfg) {
		return
	}
	if r.Header.Get("Origin") != "" {
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, "+GalleryHeader)
		w.Header().Set("Access-Control-Max-Age", "600")
	}
	w.WriteHeader(http.StatusNoContent)
}

// Guard is the frame's guard of this API: cfg's CORS, then a token with the
// scope of the method.
func Guard(cfg func() *config.Config) shell.Guard {
	return shell.Guard{
		CORS:  func(w http.ResponseWriter, r *http.Request) bool { return CORSOK(w, r, cfg()) },
		Scope: scopeForMethod,
	}
}

func scopeForMethod(method string) string {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodPut:
		return monwire.ScopeWrite
	case http.MethodDelete:
		return monwire.ScopeDelete
	default:
		return monwire.ScopeRead
	}
}

func withWarnings(m map[string]any, warnings []string) map[string]any {
	if len(warnings) > 0 {
		m["tag_warnings"] = warnings
	}
	return m
}

func withRejected(m map[string]any, rejected []string) map[string]any {
	if len(rejected) > 0 {
		m["rejected_tags"] = rejected
	}
	return m
}
