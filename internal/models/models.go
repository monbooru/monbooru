// Package models holds the row types and constants several packages
// share.
package models

import "github.com/monbooru/monbooru/internal/core/item"

const (
	FileTypeJPEG = "jpeg"
	FileTypePNG  = "png"
	FileTypeWEBP = "webp"
	FileTypeAVIF = "avif"
	FileTypeJXL  = "jxl"
	FileTypeGIF  = "gif"
	FileTypeMP4  = "mp4"
	FileTypeWEBM = "webm"
	// FileTypeCBZ also covers .zip archives.
	FileTypeCBZ = "cbz"

	SourceTypeA1111   = "a1111"
	SourceTypeComfyUI = "comfyui"
	SourceTypeNone    = "none"
	SourceTypeBoth    = "a1111,comfyui"

	// OriginExtract marks a page extracted from a cbz archive in the reader.
	OriginExtract = "extract"
	// OriginGenerate marks a cbz archive monbooru built from a collection.
	OriginGenerate = "generate"
)

// MediaKinds lists every bucket MediaKind returns.
var MediaKinds = []string{"image", "archive", "animated"}

// PictureType is what monbooru's code reads of a format.
type PictureType struct {
	Video       bool
	FFmpegStill bool // a still only ffmpeg decodes
	PageImage   bool // read as a page inside a cbz
}

func PictureTypeOf(ft item.FileType) PictureType {
	p, _ := ft.Ext.(PictureType)
	return p
}

// FileTypes is every picture format monbooru stores; adding one is a row
// here plus its decode path.
var FileTypes = []item.FileType{
	{Name: FileTypeJPEG, Exts: []string{".jpg", ".jpeg"}, MIME: "image/jpeg", Kind: "image", Ext: PictureType{PageImage: true}},
	{Name: FileTypePNG, Exts: []string{".png"}, MIME: "image/png", Kind: "image", Ext: PictureType{PageImage: true}},
	{Name: FileTypeWEBP, Exts: []string{".webp"}, MIME: "image/webp", Kind: "image", Ext: PictureType{PageImage: true}},
	// The bare extensions reach a picker on an OS with no MIME entry for
	// the format.
	{Name: FileTypeAVIF, Exts: []string{".avif"}, MIME: "image/avif", Kind: "image", Ext: PictureType{FFmpegStill: true, PageImage: true}, Accept: []string{".avif"}},
	{Name: FileTypeJXL, Exts: []string{".jxl"}, MIME: "image/jxl", Kind: "image", Ext: PictureType{FFmpegStill: true, PageImage: true}, Accept: []string{".jxl"}},
	{Name: FileTypeGIF, Exts: []string{".gif"}, MIME: "image/gif", Kind: "animated", Ext: PictureType{PageImage: true}},
	// Some OSes file .m4v under video/x-m4v, which a video/mp4 picker hides.
	{Name: FileTypeMP4, Exts: []string{".mp4", ".m4v"}, MIME: "video/mp4", Kind: "animated", Ext: PictureType{Video: true}, Accept: []string{".m4v"}},
	{Name: FileTypeWEBM, Exts: []string{".webm"}, MIME: "video/webm", Kind: "animated", Ext: PictureType{Video: true}},
	// Served as what the stdlib sniffer already answers for a PK archive.
	{Name: FileTypeCBZ, Exts: []string{".cbz", ".zip"}, MIME: "application/zip", Kind: "archive", Accept: []string{"application/vnd.comicbook+zip", "application/x-cbz"}},
}

type ImageSource struct {
	Site                 string
	PostID               string // "" for a manually added origin
	URL                  string
	Commentary           string
	CommentaryTranslated string
	Original             string  // the artist source the post declared; several are newline-joined
	Similarity           float64 // lookup match score; 0 = exact or manual
	MD5                  string  // the md5 the source last claimed
	MD5Match             string  // claimed md5 vs the file: "" unknown, "match" or "differ"
	// UpgradeKept is the operator's "keep my file" ruling on this origin.
	UpgradeKept bool
	// The file as the post describes it; zero where the source published
	// nothing.
	PostWidth, PostHeight int
	PostSize              int64
	PostExt               string
}

// Annotation coordinates are original-image pixels; a Manual box has no
// Site or PostID.
type Annotation struct {
	ID     int64
	Site   string
	PostID string
	X      int
	Y      int
	W      int
	H      int
	Body   string
	Manual bool
}

// MangaMetadata is parsed from ComicInfo.xml; Image.PageCount, not
// XMLPageCount, is the page count to trust.
type MangaMetadata struct {
	ImageID         int64
	Title           string
	Series          string
	Number          string
	Volume          string
	Count           *int
	Summary         string
	Notes           string
	Year            *int
	Month           *int
	Day             *int
	Writer          string
	Penciller       string
	Inker           string
	Colorist        string
	Letterer        string
	CoverArtist     string
	Editor          string
	Publisher       string
	Imprint         string
	Genre           string
	Web             string
	LanguageISO     string
	Format          string
	Manga           string // "Yes" | "YesAndRightToLeft" | "No" | "Unknown"
	AgeRating       string
	CommunityRating *float64
	XMLPageCount    *int
	RawXML          string // verbatim, truncated at 64 KiB
}

type SDParam struct {
	Key string
	Val string
}

type SDMetadata struct {
	ImageID        int64
	Prompt         string
	NegativePrompt string
	Model          string
	Seed           *int64
	Sampler        string
	Steps          *int
	CFGScale       *float64
	RawParams      string
	ParsedParams   []SDParam
	GenerationHash string // hex digest of the generation settings, seed excluded
}

type ComfyUIMetadata struct {
	ImageID         int64
	Prompt          string
	ModelCheckpoint string
	Seed            *int64
	Sampler         string
	Steps           *int
	CFGScale        *float64
	RawWorkflow     string
	GenerationHash  string // hex digest of the generation settings, seed excluded
}

type ComfyNode struct {
	Key       string
	Title     string
	ClassType string
	Params    []ComfyNodeParam
	// SearchTerm is the `comfyui:` term the node class is indexed under.
	SearchTerm string
}

type ComfyNodeParam struct {
	Name  string
	Value string
	IsRef bool // true if the value is a reference to another node
	// SearchTerm is "" when the value isn't indexed; a link on it would
	// land on an empty result.
	SearchTerm string
}

const (
	JobTypeAutotag       = "autotag"
	JobTypeReExtract     = "re-extract"
	JobTypeRebuildThumbs = "rebuild-thumbs"
	JobTypeMetaTags      = "meta-tags"
	JobTypeIndexWork     = "index-workflows"
	JobTypeLookup        = "lookup"
)
