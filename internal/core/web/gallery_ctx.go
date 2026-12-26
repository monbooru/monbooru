package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/session"
)

// Image ids are per gallery, so a write from a page rendered for another
// gallery would act on different images; the page says which one it shows.
func (s *Library[C]) PageGalleryStale(w http.ResponseWriter, r *http.Request, active string) bool {
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !shell.IsHTMXRequest(r) || strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	page := r.Header.Get(s.O.GalleryHeader)
	if page == "" && !session.IsMultipart(r) {
		page = r.FormValue("_gallery")
	}
	if page == "" || page == active {
		return false
	}
	w.Header().Set(s.O.GalleryHeader, active)
	http.Error(w, fmt.Sprintf("This page shows gallery %s, but %s is now active. Reload the page.", page, active), http.StatusConflict)
	return true
}

func (s *Library[C]) RequireActive(w http.ResponseWriter, r *http.Request) (*gallery.Gallery, bool) {
	cx := s.Active()
	if cx == nil || cx.DB == nil {
		shell.HXRefuse(w, r, http.StatusServiceUnavailable, "No gallery is open.")
		return nil, false
	}
	return cx, true
}

// Each accessor resolves the active gallery anew; only a read route's
// lock keeps them agreeing.

func (s *Library[C]) Db() *db.DB {
	if cx := s.Active(); cx != nil {
		return cx.DB
	}
	return nil
}

func (s *Library[C]) Source() search.Source {
	if cx := s.Active(); cx != nil {
		if s.O.Source != nil {
			return s.O.Source(cx)
		}
		return cx.Source()
	}
	return search.Source{}
}

func (s *Library[C]) TagSvc() *tags.Service {
	if cx := s.Active(); cx != nil {
		return cx.TagSvc
	}
	return nil
}

func (s *Library[C]) categoryExists(name string) bool {
	_, ok := s.categoryIDByName(name)
	return ok
}

func (s *Library[C]) categoryIDByName(name string) (int64, bool) {
	d := s.Db()
	if d == nil {
		return 0, false
	}
	id, ok, err := tags.CategoryIDByName(d, name)
	return id, ok && err == nil
}

func (s *Library[C]) Boundary() *files.Boundary {
	if cx := s.Active(); cx != nil {
		return cx.Boundary()
	}
	return files.NewBoundary("", nil, nil)
}

func (s *Library[C]) ThumbnailsPath() string {
	if cx := s.Active(); cx != nil {
		return cx.ThumbnailsPath
	}
	return ""
}

type Ceiling = gallery.Ceiling
