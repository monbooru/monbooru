package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/monbooru/internal/upgrade"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/monwire/loader"
)

const (
	maxAnnotationBodyLen = picture.MaxAnnotationBodyLen
)

func (s *Server) setSource(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	site := strings.TrimSpace(r.FormValue("site"))
	url := strings.TrimSpace(r.FormValue("url"))
	if site == "" && url == "" {
		shell.ExternalErr(w, r, "source label or url required", http.StatusBadRequest)
		return
	}
	if utf8.RuneCountInString(site) > loader.MaxSourceLabel {
		shell.ExternalErr(w, r, fmt.Sprintf("source too long (max %d chars)", loader.MaxSourceLabel), http.StatusBadRequest)
		return
	}
	if url != "" {
		if utf8.RuneCountInString(url) > loader.MaxURL {
			shell.ExternalErr(w, r, fmt.Sprintf("url too long (max %d chars)", loader.MaxURL), http.StatusBadRequest)
			return
		}
		if !picture.ValidExternalURL(url) {
			shell.ExternalErr(w, r, "url must start with http:// or https://", http.StatusBadRequest)
			return
		}
	}
	postID := strings.TrimSpace(r.FormValue("post_id"))
	if utf8.RuneCountInString(postID) > loader.MaxPostID {
		shell.ExternalErr(w, r, fmt.Sprintf("post id too long (max %d chars)", loader.MaxPostID), http.StatusBadRequest)
		return
	}
	prevSite := strings.TrimSpace(r.FormValue("prev_site"))
	prevPost := strings.TrimSpace(r.FormValue("prev_post"))
	// A url-only origin is keyed ("", ""); has_prev tells relabel from add.
	hasPrev := r.FormValue("has_prev") == "1" || prevSite != "" || prevPost != ""
	if !s.ImageExists(id) {
		shell.ExternalErr(w, r, "image not found", http.StatusNotFound)
		return
	}
	if err := s.Active().Edit(func(d *db.DB) error {
		if hasPrev && (!strings.EqualFold(prevSite, site) || prevPost != postID) {
			return picture.RenameSourceMembership(d, id, prevSite, prevPost, site, postID, url)
		}
		return picture.AddSourceMembership(d, id, site, postID, url)
	}); err != nil {
		shell.ExternalErr(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	s.ImageEditDone(w, r, id, "Source updated.")
}

func (s *Server) removeSource(w http.ResponseWriter, r *http.Request) {
	s.SourceMembershipAction(w, r, "Source removed.", picture.RemoveSourceMembership)
}

func (s *Server) makeSourcePrimary(w http.ResponseWriter, r *http.Request) {
	s.SourceMembershipAction(w, r, "Primary source updated.", picture.MakeSourcePrimary)
}

func (s *Server) keepLocalFile(w http.ResponseWriter, r *http.Request) {
	kept := r.FormValue("keep") == "1"
	msg := "Upgrade offered again."
	if kept {
		msg = "Keeping the local file."
	}
	s.SourceMembershipAction(w, r, msg, func(d *db.DB, id int64, site, postID string) error {
		return picture.SetSourceUpgradeKept(d, id, site, postID, kept)
	})
}

func (s *Server) fetchSource(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	url, ok := shell.RequiredFormExternal(w, r, "url", "this source has no url to fetch")
	if !ok {
		return
	}
	galleryName := s.ActiveGallery()
	if s.PageGalleryStale(w, r, galleryName) {
		return
	}
	s.ml.Fetches.Record(galleryName, id, monloader.StatePending, "")
	if err := s.ml.EnqueueMetadataFetch(r.Context(), id, galleryName, url); err != nil {
		s.ml.Fetches.Clear(galleryName, id)
		shell.ExternalErr(w, r, "could not reach monloader: "+err.Error(), http.StatusBadGateway)
		return
	}
	respondFetchPending(w, r, id)
}

func (s *Server) lookupImage(w http.ResponseWriter, r *http.Request) {
	id, cx, galleryName, ok := s.ImageAndGallery(w, r)
	if !ok {
		return
	}
	backend := r.FormValue("backend")
	if backend != loader.LookupAll && backend != loader.LookupPTR && backend != loader.LookupBooru {
		shell.ExternalErr(w, r, "unknown lookup backend", http.StatusBadRequest)
		return
	}
	var sha, storedMD5 string
	if err := cx.DB.Read.QueryRow(
		`SELECT sha256, md5 FROM images WHERE id = ?`, id,
	).Scan(&sha, &storedMD5); err != nil {
		shell.ExternalErr(w, r, "image not found", http.StatusNotFound)
		return
	}
	var md5 string
	if backend != loader.LookupPTR {
		var err error
		if md5, err = monloader.LookupMD5(r.Context(), cx, id, storedMD5); err != nil {
			shell.ExternalErr(w, r, "cannot hash the file: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	hashes := "md5 " + md5 + ", sha256 " + sha
	switch backend {
	case loader.LookupPTR:
		hashes = "sha256 " + sha
	case loader.LookupBooru:
		hashes = "md5 " + md5
	}
	s.ml.Fetches.RecordLookup(galleryName, id, hashes)
	if err := s.ml.EnqueueLookup(r.Context(), cx, id, backend, md5, sha, false, false); err != nil {
		s.ml.Fetches.Clear(galleryName, id)
		if errors.Is(err, monloader.ErrPTRUnavailable) {
			shell.ExternalErr(w, r, err.Error(), http.StatusConflict)
			return
		}
		shell.ExternalErr(w, r, "could not reach monloader: "+err.Error(), http.StatusBadGateway)
		return
	}
	respondFetchPending(w, r, id)
}

// Replacing bytes is the strongest fetch, so it never stacks on a pending one.
func (s *Server) replaceImage(w http.ResponseWriter, r *http.Request) {
	id, cx, galleryName, ok := s.ImageAndGallery(w, r)
	if !ok {
		return
	}
	site := strings.TrimSpace(r.FormValue("site"))
	postID := strings.TrimSpace(r.FormValue("post_id"))
	src := models.ImageSource{Site: site, PostID: postID}
	if err := cx.DB.Read.QueryRow(
		`SELECT url, similarity, md5_match, upgrade_kept FROM image_sources WHERE image_id = ? AND site = ? AND post_id = ?`,
		id, site, postID,
	).Scan(&src.URL, &src.Similarity, &src.MD5Match, &src.UpgradeKept); err != nil {
		shell.ExternalErr(w, r, "source not found", http.StatusNotFound)
		return
	}
	if !upgrade.Eligible(src) {
		shell.ExternalErr(w, r, "this source's file is not known to differ from the local one", http.StatusConflict)
		return
	}
	if e, ok := s.ml.Fetches.Load(galleryName, id); ok && e.State == monloader.StatePending {
		shell.ExternalErr(w, r, "a fetch is already running for this image; wait for it to finish", http.StatusConflict)
		return
	}
	s.ml.Fetches.Record(galleryName, id, monloader.StatePending, "")
	if err := s.ml.EnqueueReplace(r.Context(), id, galleryName, src.URL); err != nil {
		s.ml.Fetches.Clear(galleryName, id)
		shell.ExternalErr(w, r, "could not reach monloader: "+err.Error(), http.StatusBadGateway)
		return
	}
	respondFetchPending(w, r, id)
}

func (s *Server) setSourceText(w http.ResponseWriter, r *http.Request, field, label string, maxLen int, successMsg string, setter func(d *db.DB, id int64, site, postID, val string) error) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	site, ok := shell.RequiredFormExternal(w, r, "site", "source label required")
	if !ok {
		return
	}
	val := strings.TrimSpace(r.FormValue(field))
	if utf8.RuneCountInString(val) > maxLen {
		shell.ExternalErr(w, r, fmt.Sprintf("%s too long (max %d chars)", label, maxLen), http.StatusBadRequest)
		return
	}
	postID := strings.TrimSpace(r.FormValue("post_id"))
	s.ApplyImageEdit(w, r, id, successMsg, func(d *db.DB) error { return setter(d, id, site, postID, val) })
}

func (s *Server) setSourceCommentary(w http.ResponseWriter, r *http.Request) {
	s.setSourceText(w, r, "commentary", "commentary", loader.MaxCommentary, "Commentary updated.", picture.SetSourceCommentary)
}

func (s *Server) removeSourceCommentary(w http.ResponseWriter, r *http.Request) {
	s.SourceMembershipAction(w, r, "Commentary removed.", func(d *db.DB, id int64, site, postID string) error {
		return picture.SetSourceCommentary(d, id, site, postID, "")
	})
}

func (s *Server) setSourceTranslation(w http.ResponseWriter, r *http.Request) {
	s.setSourceText(w, r, "commentary_translated", "translation", loader.MaxCommentary, "Translation updated.", picture.SetSourceCommentaryTranslated)
}

func (s *Server) removeSourceTranslation(w http.ResponseWriter, r *http.Request) {
	s.SourceMembershipAction(w, r, "Translation removed.", func(d *db.DB, id int64, site, postID string) error {
		return picture.SetSourceCommentaryTranslated(d, id, site, postID, "")
	})
}

// Freeform, no URL check: a booru declares it as lines of URLs or plain text.
func (s *Server) setSourceOriginal(w http.ResponseWriter, r *http.Request) {
	s.setSourceText(w, r, "original", "original source", loader.MaxOriginal, "Original source updated.", picture.SetSourceOriginal)
}

func (s *Server) removeSourceOriginal(w http.ResponseWriter, r *http.Request) {
	s.SourceMembershipAction(w, r, "Original source removed.", func(d *db.DB, id int64, site, postID string) error {
		return picture.SetSourceOriginal(d, id, site, postID, "")
	})
}

func (s *Server) setAnnotation(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	var wImg, hImg sql.NullInt64
	if err := s.Db().Read.QueryRow(`SELECT width, height FROM images WHERE id = ?`, id).Scan(&wImg, &hImg); err != nil {
		shell.ExternalErr(w, r, "image not found", http.StatusNotFound)
		return
	}
	x, okX := annotationCoord(r, "x")
	y, okY := annotationCoord(r, "y")
	bw, okW := annotationCoord(r, "w")
	bh, okH := annotationCoord(r, "h")
	if !okX || !okY || !okW || !okH {
		shell.ExternalErr(w, r, "coordinates must be non-negative integers", http.StatusBadRequest)
		return
	}
	if wImg.Valid && hImg.Valid && wImg.Int64 > 0 && hImg.Int64 > 0 {
		iw, ih := int(wImg.Int64), int(hImg.Int64)
		x = min(x, iw)
		y = min(y, ih)
		bw = min(bw, iw-x)
		bh = min(bh, ih-y)
	}
	if bw <= 0 || bh <= 0 {
		shell.ExternalErr(w, r, "the box has no area inside the image", http.StatusBadRequest)
		return
	}
	body := strings.TrimSpace(r.FormValue("body"))
	if utf8.RuneCountInString(body) > maxAnnotationBodyLen {
		shell.ExternalErr(w, r, fmt.Sprintf("annotation too long (max %d chars)", maxAnnotationBodyLen), http.StatusBadRequest)
		return
	}
	done := "Annotation added."
	if raw := strings.TrimSpace(r.FormValue("id")); raw != "" {
		annID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			shell.ExternalErr(w, r, "bad annotation id", http.StatusBadRequest)
			return
		}
		if err := s.Active().Edit(func(d *db.DB) error { return picture.UpdateAnnotation(d, id, annID, x, y, bw, bh, body) }); err != nil {
			shell.ExternalErr(w, r, err.Error(), s.ImageEditStatus(err))
			return
		}
		done = "Annotation updated."
	} else if err := s.Active().Edit(func(d *db.DB) error { return picture.AddManualAnnotation(d, id, x, y, bw, bh, body) }); err != nil {
		shell.ExternalErr(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	s.ImageEditDone(w, r, id, done)
}

func (s *Server) removeAnnotation(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	annID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil {
		shell.ExternalErr(w, r, "bad annotation id", http.StatusBadRequest)
		return
	}
	s.ApplyImageEdit(w, r, id, "Annotation removed.", func(d *db.DB) error { return picture.DeleteAnnotation(d, id, annID) })
}

func annotationCoord(r *http.Request, field string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue(field)))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
