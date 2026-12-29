// Package wiring hands monbooru's own parts to the library code it is
// built on.
package wiring

import (
	"mime"
	"sync"

	"github.com/monbooru/monbooru/internal/appdb"
	"github.com/monbooru/monbooru/internal/core/library"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/galleryext"
	"github.com/monbooru/monbooru/internal/galleryio"
	"github.com/monbooru/monbooru/internal/galleryio/compatibility"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/phash"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/monbooru/internal/searchkeys"
	"github.com/monbooru/monbooru/internal/tags"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/plugin"
)

// Monbooru runs once, before any gallery opens.
var Monbooru = sync.OnceFunc(func() {
	doc := galleryio.Document()
	doc.Providers = compatibility.Providers()
	library.Wire(library.App{
		DB:         appdb.App(),
		FileTypes:  models.FileTypes,
		Medium:     picture.Medium(),
		ImageRow:   models.PictureRow,
		Extension:  galleryext.NewExtension,
		Document:   doc,
		KeyWords:   searchkeys.Words,
		KeyOrder:   searchkeys.Order,
		Keys:       searchkeys.Keys(),
		AutoTagged: tags.StampAutoTaggedAt,
		OriginName: tags.OriginName,
		Relations:  phash.App(),
	})
	plugins.Wire(plugins.App{Host: plugin.Monbooru, Companion: companion})
	mimeTypes()
})

// A companion is monloader, or a worker: each pairs as itself, not as a
// plugin.
func companion(paired string) bool {
	_, worker := link.Label(monwire.AppMonworker, paired)
	return paired == monwire.AppMonloader || worker
}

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
