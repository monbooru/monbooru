package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	coresearch "github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/monbooru/internal/search"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/session"
)

// Image ids are per gallery, so a write from a page rendered for another
// gallery would act on different images; the page says which one it shows.
func pageGalleryStale(w http.ResponseWriter, r *http.Request, active string) bool {
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !shell.IsHTMXRequest(r) || strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	page := r.Header.Get("X-Monbooru-Gallery")
	if page == "" && !session.IsMultipart(r) {
		page = r.FormValue("_gallery")
	}
	if page == "" || page == active {
		return false
	}
	w.Header().Set("X-Monbooru-Gallery", active)
	http.Error(w, fmt.Sprintf("This page shows gallery %s, but %s is now active. Reload the page.", page, active), http.StatusConflict)
	return true
}

func (s *Server) requireActive(w http.ResponseWriter, r *http.Request) (*gallery.Gallery, bool) {
	cx := s.active()
	if cx == nil || cx.DB == nil {
		shell.HXRefuse(w, r, http.StatusServiceUnavailable, "No gallery is open.")
		return nil, false
	}
	return cx, true
}

// Each accessor resolves the active gallery anew; only a read route's
// lock keeps them agreeing.

func (s *Server) db() *db.DB {
	if cx := s.active(); cx != nil {
		return cx.DB
	}
	return nil
}

func (s *Server) source() coresearch.Source {
	if cx := s.active(); cx != nil {
		s.cfgMu.RLock()
		backends := s.cfg.LookupBackends(cx.Name)
		s.cfgMu.RUnlock()
		return search.WithLookups(cx.Source(), backends)
	}
	return coresearch.Source{}
}

func (s *Server) tagSvc() *tags.Service {
	if cx := s.active(); cx != nil {
		return cx.TagSvc
	}
	return nil
}

func (s *Server) categoryExists(name string) bool {
	_, ok := s.categoryIDByName(name)
	return ok
}

func (s *Server) categoryIDByName(name string) (int64, bool) {
	d := s.db()
	if d == nil {
		return 0, false
	}
	id, ok, err := tags.CategoryIDByName(d, name)
	return id, ok && err == nil
}

func (s *Server) boundary() *files.Boundary {
	if cx := s.active(); cx != nil {
		return cx.Boundary()
	}
	return files.NewBoundary("", nil, nil)
}

func (s *Server) thumbnailsPath() string {
	if cx := s.active(); cx != nil {
		return cx.ThumbnailsPath
	}
	return ""
}

type Ceiling = gallery.Ceiling
