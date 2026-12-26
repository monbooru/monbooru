// Package wiring hands monbooru's own parts to the library code it is
// built on.
package wiring

import (
	"mime"
	"sync"

	corelibrary "github.com/monbooru/monbooru/internal/core/library"
	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/galleryio"
	"github.com/monbooru/monbooru/internal/galleryio/compatibility"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/relations"
	"github.com/monbooru/monbooru/internal/search"
	"github.com/monbooru/monbooru/internal/searchkw"
	"github.com/monbooru/monbooru/internal/tags"
)

// Monbooru runs once, before any gallery opens.
var Monbooru = sync.OnceFunc(func() {
	doc := galleryio.Document()
	doc.Providers = compatibility.Providers()
	corelibrary.Wire(corelibrary.App{
		DB:         db.App(),
		FileTypes:  models.FileTypes,
		Medium:     gallery.Medium(),
		ImageRow:   models.PictureRow,
		Extension:  library.NewExtension,
		Document:   doc,
		KeyWords:   searchkw.Words,
		KeyOrder:   searchkw.Order,
		Keys:       search.Keys(),
		AutoTagged: tags.StampAutoTaggedAt,
		Relations:  relations.App(),
	})
	mimeTypes()
})

// On Windows the registry's MIME types override Go's built-ins.
// AddExtensionType loads the OS table first, so these win.
func mimeTypes() {
	for _, ft := range models.FileTypes {
		if ft.Kind == "archive" {
			continue
		}
		for _, ext := range ft.Exts {
			_ = mime.AddExtensionType(ext, ft.MIME)
		}
	}
}
