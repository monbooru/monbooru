package picture

import (
	"context"
	"database/sql"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/metadata"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/moncore/logx"
	_ "golang.org/x/image/webp"
)

func decodeImageDimensions(path string) (w, h *int) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = f.Close() }()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, nil
	}
	return &cfg.Width, &cfg.Height
}

// The size is the display size, as a video's: a browser draws a JPEG or
// WebP turned by its EXIF orientation.
func stillDimensions(path, fileType string) (w, h *int) {
	if !IsFFmpegStill(fileType) {
		w, h = decodeImageDimensions(path)
		if o, _ := metadata.EXIFOrientation(path, fileType); w != nil && quarterTurn(o) {
			w, h = h, w
		}
		return w, h
	}
	pw, ph, ok := ProbeVideoDimensions(path)
	if !ok {
		return nil, nil
	}
	return &pw, &ph
}

// EXIF orientations 5 to 8 turn the image a quarter, swapping its sides.
func quarterTurn(o int) bool { return o >= 5 && o <= 8 }

// DisplayDimensions reads a still's or a cbz cover's size as a browser
// draws it, for the rows ingested before sizes were stored that way.
func DisplayDimensions(path, fileType string) (int, int, bool) {
	if fileType == models.FileTypeCBZ {
		archive, err := OpenManga(path)
		if err != nil {
			return 0, 0, false
		}
		defer func() { _ = archive.Close() }()
		w, h, err := archive.coverDimensions()
		return w, h, err == nil
	}
	w, h := stillDimensions(path, fileType)
	if w == nil {
		return 0, 0, false
	}
	return *w, *h, true
}

// fileFacts is the part of a picture's facts only monbooru reads.
type fileFacts struct {
	manga *models.MangaMetadata
	sd    *models.SDMetadata
	comfy *models.ComfyUIMetadata
}

// The error is an archive that will not open; the facts still carry its generation metadata.
func deriveFileFacts(path, fileType, logCtx string) (files.Facts, error) {
	var f files.Facts
	var x fileFacts
	if !IsVideoType(fileType) {
		x.sd, x.comfy, f.SourceType = ExtractGenerationMeta(path, fileType)
	}
	switch {
	case fileType == models.FileTypeCBZ:
		archive, err := OpenManga(path)
		if err != nil {
			f.Ext = x
			return f, err
		}
		defer func() { _ = archive.Close() }()
		if w, h, err := archive.coverDimensions(); err == nil {
			f.Width, f.Height = &w, &h
		} else {
			logx.Warnf("%s manga %q: cover dimensions: %v", logCtx, path, err)
		}
		if mm, err := metadata.ParseComicInfo(archive.Reader()); err != nil {
			logx.Warnf("%s manga %q: ComicInfo: %v", logCtx, path, err)
		} else {
			x.manga = mm
		}
		pages := len(archive.Pages)
		f.PageCount = &pages
	case IsVideoType(fileType):
		p := probeVideo(context.Background(), path)
		if p.duration > 0 {
			f.DurationSec = &p.duration
		}
		if p.width > 0 {
			f.Width, f.Height = &p.width, &p.height
		}
		x.comfy, f.SourceType = p.comfy, generationSourceType(nil, p.comfy)
	default:
		f.Width, f.Height = stillDimensions(path, fileType)
	}
	if x.manga != nil {
		f.Series = x.manga.Series
	}
	f.Ext = x
	return f, nil
}

// ExtractGenerationMeta reads a video's recipe from its container tags,
// through ffprobe. A path that rewrites a file's bytes must store all three.
func ExtractGenerationMeta(path, fileType string) (*models.SDMetadata, *models.ComfyUIMetadata, string) {
	var sd *models.SDMetadata
	var comfy *models.ComfyUIMetadata
	if IsVideoType(fileType) {
		comfy = probeVideo(context.Background(), path).comfy
	} else {
		sd, comfy = metadata.Extract(path, fileType)
	}
	return sd, comfy, generationSourceType(sd, comfy)
}

func generationSourceType(sd *models.SDMetadata, comfy *models.ComfyUIMetadata) string {
	switch {
	case sd != nil && comfy != nil:
		return models.SourceTypeBoth
	case sd != nil:
		return models.SourceTypeA1111
	case comfy != nil:
		return models.SourceTypeComfyUI
	}
	return models.SourceTypeNone
}

// replaceGenerationMetadata drops the old rows even when no new ones
// arrive: a rewrite can strip a recipe.
func replaceGenerationMetadata(ctx context.Context, tx *sql.Tx, imageID int64, sd *models.SDMetadata, comfy *models.ComfyUIMetadata) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM sd_metadata WHERE image_id = ?`, imageID); err != nil {
		return fmt.Errorf("clear sd_metadata: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM comfyui_metadata WHERE image_id = ?`, imageID); err != nil {
		return fmt.Errorf("clear comfyui_metadata: %w", err)
	}
	return insertGenerationMetadata(ctx, tx, imageID, sd, comfy)
}

func insertGenerationMetadata(ctx context.Context, tx *sql.Tx, imageID int64, sd *models.SDMetadata, comfy *models.ComfyUIMetadata) error {
	if sd != nil {
		sd.ImageID = imageID
		if err := insertSDMeta(ctx, tx, sd); err != nil {
			return fmt.Errorf("insert sd_metadata: %w", err)
		}
	}
	if comfy != nil {
		comfy.ImageID = imageID
		if err := insertComfyMeta(ctx, tx, comfy); err != nil {
			return fmt.Errorf("insert comfyui_metadata: %w", err)
		}
	}
	return nil
}

func insertSDMeta(ctx context.Context, tx *sql.Tx, sd *models.SDMetadata) error {
	_, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO sd_metadata (image_id, prompt, negative_prompt, model, seed, sampler, steps, cfg_scale, raw_params, generation_hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sd.ImageID, sd.Prompt, sd.NegativePrompt, sd.Model, sd.Seed, sd.Sampler, sd.Steps, sd.CFGScale, sd.RawParams, sd.GenerationHash,
	)
	return err
}

func insertComfyMeta(ctx context.Context, tx *sql.Tx, comfy *models.ComfyUIMetadata) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO comfyui_metadata (image_id, prompt, model_checkpoint, seed, sampler, steps, cfg_scale, raw_workflow, generation_hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		comfy.ImageID, comfy.Prompt, comfy.ModelCheckpoint, comfy.Seed, comfy.Sampler, comfy.Steps, comfy.CFGScale, comfy.RawWorkflow, comfy.GenerationHash,
	); err != nil {
		return err
	}
	return writeComfyTerms(ctx, tx, comfy.ImageID, comfy.RawWorkflow)
}

func insertMangaMeta(tx *sql.Tx, m *models.MangaMetadata) error {
	_, err := tx.Exec(
		`INSERT OR REPLACE INTO manga_metadata (image_id, title, series, number, volume, count, summary, notes,
		     year, month, day, writer, penciller, inker, colorist, letterer, cover_artist, editor, publisher,
		     imprint, genre, web, language_iso, format, manga, age_rating, community_rating, xml_page_count, raw_xml)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?,
		         ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		         ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ImageID, m.Title, m.Series, m.Number, m.Volume,
		m.Count, m.Summary, m.Notes,
		m.Year, m.Month, m.Day,
		m.Writer, m.Penciller, m.Inker, m.Colorist, m.Letterer, m.CoverArtist, m.Editor, m.Publisher,
		m.Imprint, m.Genre, m.Web, m.LanguageISO, m.Format, m.Manga, m.AgeRating,
		m.CommunityRating, m.XMLPageCount, m.RawXML,
	)
	return err
}
