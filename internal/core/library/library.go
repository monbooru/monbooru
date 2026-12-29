// Package library takes an app's own parts, once, at start: the core keeps
// one app per process.
package library

import (
	"database/sql"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/galleryio"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/search/keys"
	"github.com/monbooru/monbooru/internal/core/tags"
)

// App is every part an app adds to the core. DB (its Name, RatingRank and
// EventTypes),
// FileTypes, Medium and Document.CopyProvenance are required; the rest is
// optional, as each part's own type says: ImageRow, Extension (nil keeps
// nothing per gallery), the rest of Document, KeyWords and KeyOrder (the
// core keys' words and the cheat sheet's order), Keys (the app's own),
// AutoTagged (nil stamps nothing), OriginName (nil names no tag origin) and
// Relations.
type App struct {
	DB         db.App
	FileTypes  []item.FileType
	Medium     files.Medium
	ImageRow   item.ImageRow
	Extension  func(cx *gallery.Gallery) gallery.Extension
	Document   galleryio.Document
	KeyWords   []keys.Key
	KeyOrder   []string
	Keys       []search.Key
	AutoTagged func(tx *sql.Tx, imageID int64, stamp string) error
	OriginName func(origin string) string
	Relations  relations.App
}

var wired bool

// Wire hands every part of a to the core, before any gallery opens. A
// second call, or an app missing a required part, is refused at once.
func Wire(a App) {
	var missing []string
	for name, absent := range map[string]bool{
		"DB.Name":                 a.DB.Name == "",
		"DB.RatingRank":           a.DB.RatingRank == nil,
		"DB.EventTypes":           a.DB.EventTypes == db.EventTypes{},
		"FileTypes":               len(a.FileTypes) == 0,
		"Medium":                  a.Medium == nil,
		"Document.CopyProvenance": a.Document.CopyProvenance == nil,
	} {
		if absent {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		panic("library: the app lacks " + strings.Join(missing, ", "))
	}
	if wired {
		panic("library: wired twice")
	}
	wired = true
	db.Wire(a.DB)
	item.Wire(a.FileTypes, a.ImageRow)
	files.Wire(a.Medium)
	gallery.Wire(a.Extension)
	galleryio.Wire(a.Document)
	tags.Wire(a.AutoTagged, a.OriginName)
	relations.Wire(a.Relations)
	search.Wire(a.KeyWords, a.KeyOrder, a.Keys...)
}
