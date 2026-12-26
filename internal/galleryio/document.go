package galleryio

import (
	"database/sql"
	"fmt"

	"github.com/monbooru/monbooru/internal/core/galleryio"
)

// Document is monbooru's own part of a gallery document: its image
// columns and sections, and the copy of an image's provenance on a
// transfer.
func Document() galleryio.Document {
	return galleryio.Document{
		CopyProvenance:  transferProvenance,
		UpgradeDocument: upgradePictureRows,
		ImageColumns: galleryio.ImageColumns{Row: pictureRow{},
			Cols: `width, height, auto_tagged_at, source_type, source, url, original_source, phash, scheduled_lookup, scheduled_lookup_ptr`},
		Sections: []galleryio.Sections{{After: "collection_find_relations", Tables: []galleryio.Section{
			galleryio.Table[imageSourceRow]{Name: "image_sources", Label: "image_source", Scope: "image_id", Order: `rowid`, OrIgnore: true,
				Cols: `image_id, site, post_id, url, md5, commentary, commentary_translated, original, similarity,
		       md5_match, parent_url, upgrade_kept, post_width, post_height, post_size, post_ext, fetched_at`,
				Fields: func(r *imageSourceRow) []any {
					return []any{&r.ImageID, &r.Site, &r.PostID, &r.URL, &r.MD5, &r.Commentary, &r.Translated, &r.Original, &r.Similarity,
						&r.MD5Match, &r.ParentURL, &r.UpgradeKept, &r.PostWidth, &r.PostHeight, &r.PostSize, &r.PostExt, &r.FetchedAt}
				}},
			galleryio.Table[imageAnnotationRow]{Name: "image_annotations", Label: "image_annotation (image)", Cols: `image_id, site, post_id, x, y, w, h, body, manual, fetched_at`, Scope: "image_id", Order: `id`,
				Fields: func(r *imageAnnotationRow) []any {
					return []any{&r.ImageID, &r.Site, &r.PostID, &r.X, &r.Y, &r.W, &r.H, &r.Body, &r.Manual, &r.FetchedAt}
				}},
		}}, {After: "image_tag_sources", Tables: []galleryio.Section{
			galleryio.Table[sdMetadataRow]{Name: "sd_metadata", Label: "sd_metadata", Cols: `image_id, prompt, negative_prompt, model, seed, sampler, steps, cfg_scale, raw_params, generation_hash`, Scope: "image_id",
				Fields: func(r *sdMetadataRow) []any {
					return []any{&r.ImageID, &r.Prompt, &r.NegativePrompt, &r.Model, &r.Seed, &r.Sampler, &r.Steps, &r.CFGScale, &r.RawParams, &r.GenerationHash}
				}},
			galleryio.Table[comfyMetadataRow]{Name: "comfyui_metadata", Label: "comfyui_metadata", Cols: `image_id, prompt, model_checkpoint, seed, sampler, steps, cfg_scale, raw_workflow, generation_hash`, Scope: "image_id",
				Fields: func(r *comfyMetadataRow) []any {
					return []any{&r.ImageID, &r.Prompt, &r.ModelCheckpoint, &r.Seed, &r.Sampler, &r.Steps, &r.CFGScale, &r.RawWorkflow, &r.GenerationHash}
				}},
			galleryio.Table[mangaMetadataRow]{Name: "manga_metadata", Label: "manga_metadata", Scope: "image_id",
				Cols: `image_id, title, series, number, volume, count, summary, notes,
		       year, month, day, writer, penciller, inker, colorist, letterer, cover_artist, editor, publisher,
		       imprint, genre, web, language_iso, format, manga, age_rating, community_rating, xml_page_count, raw_xml`,
				Fields: func(r *mangaMetadataRow) []any {
					return []any{&r.ImageID, &r.Title, &r.Series, &r.Number, &r.Volume, &r.Count, &r.Summary, &r.Notes,
						&r.Year, &r.Month, &r.Day, &r.Writer, &r.Penciller, &r.Inker, &r.Colorist, &r.Letterer, &r.CoverArtist,
						&r.Editor, &r.Publisher, &r.Imprint, &r.Genre, &r.Web, &r.LanguageISO, &r.Format, &r.Manga, &r.AgeRating,
						&r.CommunityRating, &r.XMLPageCount, &r.RawXML}
				}},
		}}, {After: "saved_searches", Tables: []galleryio.Section{
			galleryio.Table[imageLookupRow]{Name: "image_lookups", Label: "image_lookup", Cols: `image_id, backend, attempts, queued_at, job_id, last_at, last_result, next_due_at, ptr_cursor`, Scope: "image_id", Order: `image_id, backend`,
				Fields: func(r *imageLookupRow) []any {
					return []any{&r.ImageID, &r.Backend, &r.Attempts, &r.QueuedAt, &r.JobID, &r.LastAt, &r.LastResult, &r.NextDueAt, &r.PTRCursor}
				}},
		}}},
	}
}

func upgradePictureRows(tx *sql.Tx, version int) error {
	if version < 10 {
		// Pre-v10 documents lack the opt-ins, which decoded as 0: opted out.
		if _, err := tx.Exec(`UPDATE images SET scheduled_lookup = 1, scheduled_lookup_ptr = 1`); err != nil {
			return fmt.Errorf("opt images in: %w", err)
		}
	}
	return nil
}

// pictureRow is monbooru's own columns of the images section, placed
// where the document has always had them.
type pictureRow struct {
	Width              sql.NullInt64  `json:"width" after:"file_type"`
	Height             sql.NullInt64  `json:"height"`
	AutoTaggedAt       sql.NullString `json:"auto_tagged_at" after:"is_inbox"`
	SourceType         string         `json:"source_type"`
	Source             string         `json:"source" after:"origin"`
	URL                string         `json:"url"`
	OriginalSource     string         `json:"original_source,omitempty" after:"note"`
	Phash              sql.NullInt64  `json:"phash,omitempty"`
	ScheduledLookup    int            `json:"scheduled_lookup" after:"ingested_at"`
	ScheduledLookupPTR int            `json:"scheduled_lookup_ptr"`
}
