// Package galleryio holds monbooru's own sections of a gallery document,
// its images row and the upgrade of its older documents.
package galleryio

import "database/sql"

type imageLookupRow struct {
	ImageID    int64          `json:"image_id"`
	Backend    string         `json:"backend"`
	Attempts   int            `json:"attempts"`
	QueuedAt   sql.NullString `json:"queued_at"`
	JobID      sql.NullInt64  `json:"job_id"`
	LastAt     sql.NullString `json:"last_at"`
	LastResult string         `json:"last_result"`
	NextDueAt  sql.NullString `json:"next_due_at"`
	PTRCursor  sql.NullInt64  `json:"ptr_cursor"`
}

type imageSourceRow struct {
	ImageID     int64   `json:"image_id"`
	Site        string  `json:"site"`
	PostID      string  `json:"post_id"`
	URL         string  `json:"url"`
	MD5         string  `json:"md5"`
	Commentary  string  `json:"commentary"`
	Translated  string  `json:"commentary_translated,omitempty"`
	Original    string  `json:"original,omitempty"`
	Similarity  float64 `json:"similarity,omitempty"`
	MD5Match    string  `json:"md5_match,omitempty"`
	ParentURL   string  `json:"parent_url,omitempty"`
	UpgradeKept int     `json:"upgrade_kept,omitempty"`
	PostWidth   int64   `json:"post_width,omitempty"`
	PostHeight  int64   `json:"post_height,omitempty"`
	PostSize    int64   `json:"post_size,omitempty"`
	PostExt     string  `json:"post_ext,omitempty"`
	FetchedAt   string  `json:"fetched_at"`
}

type imageAnnotationRow struct {
	ImageID   int64  `json:"image_id"`
	Site      string `json:"site"`
	PostID    string `json:"post_id"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	W         int    `json:"w"`
	H         int    `json:"h"`
	Body      string `json:"body"`
	Manual    int    `json:"manual,omitempty"`
	FetchedAt string `json:"fetched_at"`
}

type sdMetadataRow struct {
	ImageID        int64           `json:"image_id"`
	Prompt         sql.NullString  `json:"prompt"`
	NegativePrompt sql.NullString  `json:"negative_prompt"`
	Model          sql.NullString  `json:"model"`
	Seed           sql.NullInt64   `json:"seed"`
	Sampler        sql.NullString  `json:"sampler"`
	Steps          sql.NullInt64   `json:"steps"`
	CFGScale       sql.NullFloat64 `json:"cfg_scale"`
	RawParams      sql.NullString  `json:"raw_params"`
	GenerationHash sql.NullString  `json:"generation_hash"`
}

type comfyMetadataRow struct {
	ImageID         int64           `json:"image_id"`
	Prompt          sql.NullString  `json:"prompt"`
	ModelCheckpoint sql.NullString  `json:"model_checkpoint"`
	Seed            sql.NullInt64   `json:"seed"`
	Sampler         sql.NullString  `json:"sampler"`
	Steps           sql.NullInt64   `json:"steps"`
	CFGScale        sql.NullFloat64 `json:"cfg_scale"`
	RawWorkflow     sql.NullString  `json:"raw_workflow"`
	GenerationHash  sql.NullString  `json:"generation_hash"`
}

type mangaMetadataRow struct {
	ImageID         int64           `json:"image_id"`
	Title           sql.NullString  `json:"title"`
	Series          sql.NullString  `json:"series"`
	Number          sql.NullString  `json:"number"`
	Volume          sql.NullString  `json:"volume"`
	Count           sql.NullInt64   `json:"count"`
	Summary         sql.NullString  `json:"summary"`
	Notes           sql.NullString  `json:"notes"`
	Year            sql.NullInt64   `json:"year"`
	Month           sql.NullInt64   `json:"month"`
	Day             sql.NullInt64   `json:"day"`
	Writer          sql.NullString  `json:"writer"`
	Penciller       sql.NullString  `json:"penciller"`
	Inker           sql.NullString  `json:"inker"`
	Colorist        sql.NullString  `json:"colorist"`
	Letterer        sql.NullString  `json:"letterer"`
	CoverArtist     sql.NullString  `json:"cover_artist"`
	Editor          sql.NullString  `json:"editor"`
	Publisher       sql.NullString  `json:"publisher"`
	Imprint         sql.NullString  `json:"imprint"`
	Genre           sql.NullString  `json:"genre"`
	Web             sql.NullString  `json:"web"`
	LanguageISO     sql.NullString  `json:"language_iso"`
	Format          sql.NullString  `json:"format"`
	Manga           sql.NullString  `json:"manga"`
	AgeRating       sql.NullString  `json:"age_rating"`
	CommunityRating sql.NullFloat64 `json:"community_rating"`
	XMLPageCount    sql.NullInt64   `json:"xml_page_count"`
	RawXML          sql.NullString  `json:"raw_xml"`
}
