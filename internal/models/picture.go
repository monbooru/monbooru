package models

import (
	"time"

	"github.com/monbooru/monbooru/internal/core/item"
)

// PictureRow is monbooru's part of a row of images.
var PictureRow = item.ImageRow{
	Cols: `i.width, i.height, i.auto_tagged_at, i.source_type, i.source, i.url, i.original_source, i.phash`,
	Ext:  func() item.RowExt { return &pictureRow{} },
}

// Picture is monbooru's part of an image: what its pixels and its
// generation metadata say, and where it comes from.
type Picture struct {
	Width          *int
	Height         *int
	AutoTaggedAt   *time.Time
	SourceType     string
	Source         string
	URL            string // http(s) only
	OriginalSource string // read-only: only a gallery transfer or import carries it over
	Phash          *int64 // nil until backfilled, or when no thumbnail decodes
}

// PictureOf is img's Picture, the zero one when it carries none.
func PictureOf(img item.Image) Picture {
	p, _ := img.Ext.(Picture)
	return p
}

type pictureRow struct {
	p            Picture
	autoTaggedAt *string
}

func (r *pictureRow) Dests() []any {
	return []any{&r.p.Width, &r.p.Height, &r.autoTaggedAt, &r.p.SourceType, &r.p.Source, &r.p.URL, &r.p.OriginalSource, &r.p.Phash}
}

func (r *pictureRow) Value() any {
	if r.autoTaggedAt != nil {
		t, _ := time.Parse(time.RFC3339, *r.autoTaggedAt)
		r.p.AutoTaggedAt = &t
	}
	return r.p
}
