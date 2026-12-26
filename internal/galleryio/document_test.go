package galleryio

import "database/sql"

type Export struct {
	Version          int                  `json:"version"`
	GalleryName      string               `json:"gallery_name"`
	GalleryPath      string               `json:"gallery_path"`
	TagCategories    []tagCategoryRow     `json:"tag_categories"`
	Tags             []tagRow             `json:"tags"`
	TagImplications  []tagImplicationRow  `json:"tag_implications"`
	TagNotes         []tagNoteRow         `json:"tag_notes,omitempty"`
	TagDistinctPairs []tagDistinctPairRow `json:"tag_distinct_pairs,omitempty"`
	Images           []imageRow           `json:"images"`
	ImageCollections []imageCollectionRow `json:"image_collections,omitempty"`
	FindRelations    []findRelationsRow   `json:"collection_find_relations,omitempty"`
	ImageSources     []imageSourceRow     `json:"image_sources,omitempty"`
	ImageAnnotations []imageAnnotationRow `json:"image_annotations,omitempty"`
	ImagePaths       []imagePathRow       `json:"image_paths"`
	ImageTags        []imageTagRow        `json:"image_tags"`
	ImageTagSources  []imageTagSourceRow  `json:"image_tag_sources,omitempty"`
	SDMetadata       []sdMetadataRow      `json:"sd_metadata"`
	ComfyUIMetadata  []comfyMetadataRow   `json:"comfyui_metadata"`
	MangaMetadata    []mangaMetadataRow   `json:"manga_metadata,omitempty"`
	DupGroups        []dupGroupRow        `json:"dup_groups,omitempty"`
	DupGroupMembers  []dupGroupMemberRow  `json:"dup_group_members,omitempty"`
	AltGroups        []altGroupRow        `json:"alt_groups,omitempty"`
	AltGroupMembers  []altGroupMemberRow  `json:"alt_group_members,omitempty"`
	VersionEdges     []versionEdgeRow     `json:"version_edges,omitempty"`
	DerivativeEdges  []derivativeEdgeRow  `json:"derivative_edges,omitempty"`
	NotRelatedPairs  []notRelatedPairRow  `json:"not_related_pairs,omitempty"`
	SavedSearches    []savedSearchRow     `json:"saved_searches"`
	ImageLookups     []imageLookupRow     `json:"image_lookups,omitempty"`

	ImagePluginData []imagePluginDataRow `json:"image_plugin_data,omitempty"`
}

type imageRow struct {
	ID                 int64           `json:"id"`
	SHA256             string          `json:"sha256"`
	MD5                string          `json:"md5,omitempty"`
	CanonicalPath      string          `json:"canonical_path"`
	FolderPath         string          `json:"folder_path"`
	FileType           string          `json:"file_type"`
	Width              sql.NullInt64   `json:"width"`
	Height             sql.NullInt64   `json:"height"`
	FileSize           int64           `json:"file_size"`
	IsMissing          int             `json:"is_missing"`
	IsFavorited        int             `json:"is_favorited"`
	IsInbox            int             `json:"is_inbox"`
	AutoTaggedAt       sql.NullString  `json:"auto_tagged_at"`
	SourceType         string          `json:"source_type"`
	Origin             string          `json:"origin"`
	Source             string          `json:"source"`
	URL                string          `json:"url"`
	PageCount          sql.NullInt64   `json:"page_count,omitempty"`
	DurationSeconds    sql.NullFloat64 `json:"duration_seconds,omitempty"`
	Series             string          `json:"collection,omitempty"`
	SeriesOrder        sql.NullInt64   `json:"collection_order,omitempty"`
	Note               string          `json:"note,omitempty"`
	OriginalSource     string          `json:"original_source,omitempty"`
	Phash              sql.NullInt64   `json:"phash,omitempty"`
	LastReadPage       sql.NullInt64   `json:"last_read_page,omitempty"`
	UploadBatch        sql.NullInt64   `json:"upload_batch,omitempty"`
	IngestedAt         string          `json:"ingested_at"`
	ScheduledLookup    int             `json:"scheduled_lookup"`
	ScheduledLookupPTR int             `json:"scheduled_lookup_ptr"`
}

type tagCategoryRow struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	IsBuiltin int    `json:"is_builtin"`
	Position  int    `json:"position"`
}

type tagRow struct {
	ID             int64          `json:"id"`
	Name           string         `json:"name"`
	CategoryID     int64          `json:"category_id"`
	UsageCount     int            `json:"usage_count"`
	IsAlias        int            `json:"is_alias"`
	CanonicalTagID sql.NullInt64  `json:"canonical_tag_id"`
	CreatedAt      string         `json:"created_at"`
	Origin         string         `json:"origin"`
	LastUsedAt     sql.NullString `json:"last_used_at"`
	Stale          int            `json:"stale,omitempty"`
	Rejected       int            `json:"rejected,omitempty"`
	RejectedDrops  int            `json:"rejected_drops,omitempty"`
	IsGlobal       int            `json:"is_global,omitempty"`
}

type tagImplicationRow struct {
	ParentTagID  int64  `json:"parent_tag_id"`
	ImpliedTagID int64  `json:"implied_tag_id"`
	CreatedAt    string `json:"created_at"`
	Origin       string `json:"origin"`
	Stale        int    `json:"stale,omitempty"`
}

type tagNoteRow struct {
	TagID int64  `json:"tag_id"`
	Body  string `json:"body"`
	Links string `json:"links"`
}

type tagDistinctPairRow struct {
	ATagID    int64  `json:"a_tag_id"`
	BTagID    int64  `json:"b_tag_id"`
	CreatedAt string `json:"created_at"`
}

type imageCollectionRow struct {
	ImageID  int64         `json:"image_id"`
	Name     string        `json:"name"`
	Position sql.NullInt64 `json:"position"`
}

type findRelationsRow struct {
	Name string `json:"name"`
}

type imagePathRow struct {
	ID          int64  `json:"id"`
	ImageID     int64  `json:"image_id"`
	Path        string `json:"path"`
	IsCanonical int    `json:"is_canonical"`
	MtimeUnix   int64  `json:"mtime_unix,omitempty"`
	MtimeNsec   int64  `json:"mtime_nsec,omitempty"`
}

type imageTagRow struct {
	ImageID    int64           `json:"image_id"`
	TagID      int64           `json:"tag_id"`
	IsAuto     int             `json:"is_auto"`
	IsImplied  int             `json:"is_implied,omitempty"`
	Confidence sql.NullFloat64 `json:"confidence"`
	TaggerName sql.NullString  `json:"tagger_name"`
	CreatedAt  string          `json:"created_at"`
	Stale      int             `json:"stale,omitempty"`
}

type imageTagSourceRow struct {
	ImageID   int64  `json:"image_id"`
	TagID     int64  `json:"tag_id"`
	Source    string `json:"source"`
	CreatedAt string `json:"created_at"`
}

type dupGroupRow struct {
	ID              int64  `json:"id"`
	OriginalImageID int64  `json:"original_image_id"`
	CreatedAt       string `json:"created_at"`
}

type dupGroupMemberRow struct {
	ImageID   int64  `json:"image_id"`
	GroupID   int64  `json:"group_id"`
	CreatedAt string `json:"created_at"`
}

type altGroupRow struct {
	ID        int64  `json:"id"`
	CreatedAt string `json:"created_at"`
}

type altGroupMemberRow struct {
	ImageID   int64  `json:"image_id"`
	GroupID   int64  `json:"group_id"`
	CreatedAt string `json:"created_at"`
}

type versionEdgeRow struct {
	ChildImageID  int64  `json:"child_image_id"`
	ParentImageID int64  `json:"parent_image_id"`
	CreatedAt     string `json:"created_at"`
}

type derivativeEdgeRow struct {
	DerivativeImageID int64  `json:"derivative_image_id"`
	SourceImageID     int64  `json:"source_image_id"`
	CreatedAt         string `json:"created_at"`
}

type notRelatedPairRow struct {
	AImageID  int64  `json:"a_image_id"`
	BImageID  int64  `json:"b_image_id"`
	CreatedAt string `json:"created_at"`
}

type savedSearchRow struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Query     string `json:"query"`
	Sort      string `json:"sort"`
	Order     string `json:"sort_order"`
	Seed      string `json:"seed"`
	CreatedAt string `json:"created_at"`
}

type imagePluginDataRow struct {
	ImageID int64           `json:"image_id"`
	Plugin  string          `json:"plugin"`
	Key     string          `json:"key"`
	Num     sql.NullFloat64 `json:"num"`
	Text    sql.NullString  `json:"text"`
}
