package web

import (
	"net/http"
	"strconv"

	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/galleryext"
	"github.com/monbooru/monbooru/internal/phash"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
)

func (s *Server) recomputePhashPost(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	cx, ok := s.RequireActive(w, r)
	if !ok {
		return
	}
	if _, err := galleryext.RecomputePhash(r.Context(), cx, id); err != nil {
		logx.Warnf("recompute phash %d: %v", id, err)
		shell.SetFlashHeader(w, "phash recompute failed (is the thumbnail present?)", "err", nil)
		return
	}
	shell.HXDone(w, r, "phash recomputed.", "", "/images/"+strconv.FormatInt(id, 10))
}

func (s *Server) copySourcesToOriginalPost(w http.ResponseWriter, r *http.Request) {
	s.CopyToOriginal(w, r, "source", phash.CopySourcesFromDuplicatesToOriginal)
}

func (s *Server) copySourcesToOriginalPreview(w http.ResponseWriter, r *http.Request) {
	cx, ok := s.RequireActive(w, r)
	if !ok {
		return
	}
	gid, ok := shell.PathInt64(w, r, "id")
	if !ok {
		return
	}
	original, err := relations.GroupOriginal(cx.DB.Read, gid)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	sources, err := phash.SourcesToCopy(cx.RelationsSvc, gid)
	if err != nil {
		http.Error(w, "load preview", http.StatusInternalServerError)
		return
	}
	s.RenderTemplate(w, "partials/copy_sources_preview.html", map[string]any{
		"GroupID":    gid,
		"OriginalID": original,
		"Sources":    sources,
	})
}
