// Package picture is monbooru's side of a gallery's files: the Medium for
// pictures, video and archives, their thumbnails, hashes, metadata and sources.
package picture

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/lookup"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/moncore/logx"
)

// Medium is pictures, the medium of every gallery.
func Medium() files.Medium { return pictures{} }

// pictures is monbooru's medium: stills, animations, videos and cbz
// archives.
type pictures struct{}

func (pictures) Sniff(path string) (string, error) { return MagicFileType(path) }

func (pictures) Probe(path, fileType, logCtx string) (files.Facts, error) {
	f, err := deriveFileFacts(path, fileType, logCtx)
	if err != nil {
		err = &files.ProbeError{What: "manga", Err: err}
	}
	return f, err
}

func (pictures) Placeholder() files.Facts { return files.Facts{SourceType: models.SourceTypeNone} }

// A file read again keeps its generation rows from OnBytesReplaced.
func (pictures) WriteFacts(tx *sql.Tx, imageID int64, f files.Facts, fresh bool) error {
	x, _ := f.Ext.(fileFacts)
	if fresh {
		if err := insertGenerationMetadata(context.Background(), tx, imageID, x.sd, x.comfy); err != nil {
			return err
		}
		if x.manga != nil {
			x.manga.ImageID = imageID
			if err := insertMangaMeta(tx, x.manga); err != nil {
				return fmt.Errorf("inserting manga_metadata: %w", err)
			}
		}
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM manga_metadata WHERE image_id = ?`, imageID); err != nil {
		return fmt.Errorf("clear manga_metadata: %w", err)
	}
	if x.manga != nil {
		x.manga.ImageID = imageID
		if err := insertMangaMeta(tx, x.manga); err != nil {
			return fmt.Errorf("insert manga_metadata: %w", err)
		}
	}
	return nil
}

func (pictures) Render(path, thumbnailsPath string, imageID int64, fileType string) error {
	return generate(path, thumbnailsPath, imageID, fileType)
}

func (pictures) Derive(h files.Handle, path string, imageID int64, fileType, logCtx string, fresh bool) *int64 {
	// New bytes that draw nothing must not keep the old picture's thumbnail,
	// and the reader serves cached pages without revalidating them.
	if !fresh {
		RemoveImageArtifacts(h.ThumbnailsPath, imageID, fileType)
	}
	phash := regenerateDerived(h.DB, h.ThumbnailsPath, path, imageID, fileType, logCtx)
	// After the thumbnail, which is what the greyscale probe reads.
	if err := ApplyMetaTags(h, imageID); err != nil {
		logx.Warnf("%s: meta tags for %q: %v", logCtx, path, err)
	}
	return phash
}

// ThumbnailPath is the thumbnail Render draws for imageID.
func ThumbnailPath(dir string, imageID int64) string {
	return filepath.Join(dir, fmt.Sprintf("%d.jpg", imageID))
}

func (pictures) DropArtifacts(thumbnailsPath string, imageID int64, fileType string) {
	RemoveImageArtifacts(thumbnailsPath, imageID, fileType)
}

func (pictures) ArtifactOwner(name string) (int64, bool) {
	for _, suffix := range []string{"_hover.webp", "_view.jpg", "_mid.jpg", ".jpg"} {
		if idStr, ok := strings.CutSuffix(name, suffix); ok {
			id, err := strconv.ParseInt(idStr, 10, 64)
			return id, err == nil
		}
	}
	return 0, false
}

func (pictures) WaitRendered(d time.Duration) bool { return WaitPageThumbs(d) }

// An auto-tag killed mid-chunk leaves its page folder.
func (pictures) ScratchPrefixes() []string { return []string{"autotag-"} }

func (pictures) CacheName() string { return "manga cache" }

func (pictures) NameTokens() []files.NameToken {
	return []files.NameToken{
		{Name: "w", Column: "COALESCE(width, 0)", Format: sizeOrEmpty},
		{Name: "h", Column: "COALESCE(height, 0)", Format: sizeOrEmpty},
		{Name: "source"},
		{Name: "post_id"},
	}
}

func sizeOrEmpty(v any) string {
	if n, _ := v.(int64); n > 0 {
		return strconv.FormatInt(n, 10)
	}
	return ""
}

func (pictures) CacheDirs(thumbnailsPath string) []string {
	return []string{MangaCacheDir(thumbnailsPath)}
}

// Annotations are boxes in the old file's pixels.
func (pictures) OnReplaced(tx *sql.Tx, imageID int64, old, f files.Facts) error {
	oldW, oldH, newW, newH := old.Width, old.Height, f.Width, f.Height
	if oldW != nil && oldH != nil && newW != nil && newH != nil &&
		*oldW > 0 && *oldH > 0 && (*oldW != *newW || *oldH != *newH) {
		rw := float64(*newW) / float64(*oldW)
		rh := float64(*newH) / float64(*oldH)
		if _, err := tx.Exec(
			`UPDATE image_annotations SET
				   x = CAST(ROUND(x * ?) AS INTEGER), w = CAST(ROUND(w * ?) AS INTEGER),
				   y = CAST(ROUND(y * ?) AS INTEGER), h = CAST(ROUND(h * ?) AS INTEGER)
				 WHERE image_id = ?`, rw, rw, rh, rh, imageID,
		); err != nil {
			return fmt.Errorf("scale annotations: %w", err)
		}
	}
	return nil
}

func (pictures) ImageExt(f files.Facts, derived *int64) any {
	return models.Picture{Width: f.Width, Height: f.Height, SourceType: f.SourceType, Phash: derived}
}

func (pictures) Derived(img *item.Image) *int64 { return models.PictureOf(*img).Phash }

func (pictures) OnBytesReplaced(tx *sql.Tx, imageID int64, newBytes bool, f files.Facts) error {
	if newBytes {
		if _, err := tx.Exec(`DELETE FROM image_tagger_runs WHERE image_id = ?`, imageID); err != nil {
			return fmt.Errorf("forget tagger runs: %w", err)
		}
	}
	if err := lookup.DeleteForImage(tx, imageID); err != nil {
		return fmt.Errorf("drop lookup history: %w", err)
	}
	x, _ := f.Ext.(fileFacts)
	return replaceGenerationMetadata(context.Background(), tx, imageID, x.sd, x.comfy)
}
