package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire"
)

func (h *Handler) imageFile(w http.ResponseWriter, r *http.Request) (string, bool) {
	g, id, ok := h.GalleryAndID(w, r)
	if !ok {
		return "", false
	}
	return fileOf(w, g, id)
}

// The ...Of helpers set the headers and answer what they cannot serve, so
// the caller only streams the path.
func fileOf(w http.ResponseWriter, g *gallery.Gallery, id int64) (string, bool) {
	canonPath, fileType, ok := containedCanonical(w, g, id)
	if !ok || !fileAt(w, canonPath, fileType) {
		return "", false
	}
	return canonPath, true
}

// fileAt reads no gallery, so it can answer once the gallery lock is let go.
func fileAt(w http.ResponseWriter, canonPath, fileType string) bool {
	if !canonicalOnDisk(w, canonPath) {
		return false
	}
	if ct := item.MIMEForFileType(fileType); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Content-Disposition", files.ContentDispositionFor(canonPath))
	return true
}

func (h *Handler) serveImageStill(w http.ResponseWriter, r *http.Request) {
	canonPath, fileType, ok := h.lockedCanonical(w, r)
	if !ok || !canonicalOnDisk(w, canonPath) {
		return
	}
	if picture.IsVideoType(fileType) || fileType == models.FileTypeCBZ {
		httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, "image is a video or an archive")
		return
	}
	if !picture.IsFFmpegStill(fileType) {
		if ct := item.MIMEForFileType(fileType); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		http.ServeFile(w, r, canonPath)
		return
	}
	frame, err := picture.RenderStillFrame(context.Background(), canonPath, os.TempDir(), 0)
	if api.ServerError(w, err) {
		return
	}
	defer func() { _ = os.Remove(frame) }()
	http.ServeFile(w, r, frame)
}

func (h *Handler) lockedCanonical(w http.ResponseWriter, r *http.Request) (canonPath, fileType string, ok bool) {
	if h.lock != nil {
		defer h.lock()()
	}
	g, id, ok := h.GalleryAndID(w, r)
	if !ok {
		return "", "", false
	}
	return containedCanonical(w, g, id)
}

func containedCanonical(w http.ResponseWriter, g *gallery.Gallery, id int64) (canonPath, fileType string, ok bool) {
	err := g.DB.Read.QueryRow(
		`SELECT canonical_path, file_type FROM images WHERE id = ?`, id,
	).Scan(&canonPath, &fileType)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !files.NamedInside(g.GalleryPath, canonPath) {
		httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, "image not found")
		return "", "", false
	}
	if api.ServerError(w, err) {
		return "", "", false
	}
	return canonPath, fileType, true
}

func canonicalOnDisk(w http.ResponseWriter, canonPath string) bool {
	if _, err := os.Stat(canonPath); err != nil {
		httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, "image file not found")
		return false
	}
	return true
}

func (h *Handler) thumbnail(w http.ResponseWriter, r *http.Request) (string, bool) {
	g, id, ok := h.galleryAndExistingID(w, r)
	if !ok {
		return "", false
	}
	return thumbnailOf(w, g, id)
}

func thumbnailOf(w http.ResponseWriter, g *gallery.Gallery, id int64) (string, bool) {
	thumbPath := filepath.Join(g.ThumbnailsPath, strconv.FormatInt(id, 10)+".jpg")
	if _, err := os.Stat(thumbPath); err != nil {
		httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, "thumbnail not found")
		return "", false
	}
	return thumbPath, true
}

func (h *Handler) mangaPage(
	ensure func(thumbnailsPath, canonPath string, imageID int64, n int) (string, error),
) func(http.ResponseWriter, *http.Request) (string, bool) {
	return func(w http.ResponseWriter, r *http.Request) (string, bool) {
		g, id, ok := h.GalleryAndID(w, r)
		if !ok {
			return "", false
		}
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil || n < 1 {
			httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "invalid page number")
			return "", false
		}
		canonPath, fileType, ok := containedCanonical(w, g, id)
		if !ok {
			return "", false
		}
		if fileType != models.FileTypeCBZ {
			httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, "image is not a manga archive")
			return "", false
		}
		page, err := ensure(g.ThumbnailsPath, canonPath, id, n)
		if err != nil {
			logx.Warnf("api: page %d of image %d: %v", n, id, err)
			httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, "page not found")
			return "", false
		}
		return page, true
	}
}
