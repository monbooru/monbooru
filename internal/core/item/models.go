// Package item holds an item's row, the file type registry and the
// reads and writes of an item's own fields.
package item

import (
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	OriginIngest = "ingest"
	OriginUpload = "upload"
)

// FileType is one format ingest stores. Exts[0] is the extension a file
// the app names itself takes; Accept are file-picker tokens beside MIME.
// Ext is what the medium's own code reads of the format.
type FileType struct {
	Name   string
	Exts   []string
	MIME   string
	Kind   string
	Accept []string
	Ext    any
}

var fileTypes []FileType

// RegisteredFileTypes is every format ingest stores.
func RegisteredFileTypes() []FileType {
	if len(fileTypes) == 0 {
		panic("item: not wired: the app calls library.Wire at start")
	}
	return fileTypes
}

func LookupFileType(name string) (FileType, bool) {
	for _, ft := range RegisteredFileTypes() {
		if ft.Name == name {
			return ft, true
		}
	}
	return FileType{}, false
}

func ExtFileType(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	for _, ft := range RegisteredFileTypes() {
		if slices.Contains(ft.Exts, ext) {
			return ft.Name
		}
	}
	return ""
}

// TypesOfKind names the registered file types of kind, in registry order.
func TypesOfKind(kind string) []string {
	var out []string
	for _, ft := range RegisteredFileTypes() {
		if ft.Kind == kind {
			out = append(out, ft.Name)
		}
	}
	return out
}

func MediaKind(fileType string) string {
	ft, _ := LookupFileType(fileType)
	return ft.Kind
}

type Image struct {
	ID            int64
	SHA256        string
	MD5           string // "" until computed
	CanonicalPath string
	FolderPath    string // relative to the gallery root; "" is the root
	FileType      string
	FileSize      int64
	IsMissing     bool
	IsFavorited   bool
	IsInbox       bool
	Origin        string   // an Origin* constant or the API caller's via label
	Note          string   // the operator's; never written by a push, enrich or import
	PageCount     *int     // paged rows only; nil otherwise
	LastReadPage  *int     // 1-based; nil when unstarted or finished
	DurationSec   *float64 // seconds; nil unless the medium measured it
	Series        string
	SeriesOrder   *int
	IngestedAt    time.Time
	UploadBatch   *int64 // shared by the files of one web-UI upload; nil otherwise
	// Ext is the medium's own part of the row, which it reads and writes.
	Ext any
}

type ImagePath struct {
	ID          int64
	ImageID     int64
	Path        string
	IsCanonical bool
}

type RowScanner interface {
	Scan(dest ...any) error
}

// RowExt is a medium's part of a row of images being read.
type RowExt interface {
	// Dests are where the medium's columns are scanned to, in the order
	// the select list names them.
	Dests() []any
	// Value is the Image's Ext, once the row is read.
	Value() any
}

type imageScan struct {
	img                       Image
	isMissing, isFav, isInbox int
	ingestedAt                string
}

type imageColumn struct {
	name string
	dest func(*imageScan) any
}

// imageColumns are the core's columns of a row of images, aliased i, and
// where a scan puts each.
var imageColumns = []imageColumn{
	{"i.id", func(s *imageScan) any { return &s.img.ID }},
	{"i.sha256", func(s *imageScan) any { return &s.img.SHA256 }},
	{"i.md5", func(s *imageScan) any { return &s.img.MD5 }},
	{"i.canonical_path", func(s *imageScan) any { return &s.img.CanonicalPath }},
	{"i.folder_path", func(s *imageScan) any { return &s.img.FolderPath }},
	{"i.file_type", func(s *imageScan) any { return &s.img.FileType }},
	{"i.file_size", func(s *imageScan) any { return &s.img.FileSize }},
	{"i.is_missing", func(s *imageScan) any { return &s.isMissing }},
	{"i.is_favorited", func(s *imageScan) any { return &s.isFav }},
	{"i.is_inbox", func(s *imageScan) any { return &s.isInbox }},
	{"i.origin", func(s *imageScan) any { return &s.img.Origin }},
	{"i.note", func(s *imageScan) any { return &s.img.Note }},
	{"i.page_count", func(s *imageScan) any { return &s.img.PageCount }},
	{"i.last_read_page", func(s *imageScan) any { return &s.img.LastReadPage }},
	{"i.duration_seconds", func(s *imageScan) any { return &s.img.DurationSec }},
	{"i.series", func(s *imageScan) any { return &s.img.Series }},
	{"i.series_order", func(s *imageScan) any { return &s.img.SeriesOrder }},
	{"i.ingested_at", func(s *imageScan) any { return &s.ingestedAt }},
	{"i.upload_batch", func(s *imageScan) any { return &s.img.UploadBatch }},
}

type imageRowSpec struct {
	cols string
	ext  func() RowExt
}

var imageRow *imageRowSpec

// ImageRow is a medium's own columns of a row of images, aliased i, which
// follow the core's, and how it reads them; the zero value has none.
type ImageRow struct {
	Cols string
	Ext  func() RowExt
}

// Wire sets the formats the medium stores and its part of a row of
// images, once; library.Wire calls it.
func Wire(fts []FileType, row ImageRow) {
	if imageRow != nil {
		panic("item: wired twice")
	}
	names := make([]string, 0, len(imageColumns)+1)
	for _, c := range imageColumns {
		names = append(names, c.name)
	}
	if strings.TrimSpace(row.Cols) != "" {
		names = append(names, row.Cols)
	}
	fileTypes = slices.Clone(fts)
	imageRow = &imageRowSpec{cols: strings.Join(names, ", "), ext: row.Ext}
}

func registeredImageRow() *imageRowSpec {
	if imageRow == nil {
		panic("item: not wired: the app calls library.Wire at start")
	}
	return imageRow
}

// ImageRowColumns is the select list ScanImageRow reads; callers alias
// images as i.
func ImageRowColumns() string { return registeredImageRow().cols }

func ScanImageRow(row RowScanner) (Image, error) {
	spec := registeredImageRow()
	var s imageScan
	var x RowExt
	dests := make([]any, 0, len(imageColumns)+8)
	for _, c := range imageColumns {
		dests = append(dests, c.dest(&s))
	}
	if spec.ext != nil {
		x = spec.ext()
		dests = append(dests, x.Dests()...)
	}
	if err := row.Scan(dests...); err != nil {
		return Image{}, err
	}
	img := s.img
	img.IsMissing = s.isMissing == 1
	img.IsFavorited = s.isFav == 1
	img.IsInbox = s.isInbox == 1
	img.IngestedAt, _ = time.Parse(time.RFC3339, s.ingestedAt)
	if x != nil {
		img.Ext = x.Value()
	}
	return img, nil
}
