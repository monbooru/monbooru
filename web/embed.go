package web

import (
	"embed"
	"io/fs"

	coreweb "github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/moncore/app/shell"
)

//go:embed static templates
var FS embed.FS

// Pages are monbooru's own pages; Slots are its parts of the library's
// slots. Both are parsed after the library's layer.
var (
	Pages = shell.Layer{FS: FS, Patterns: []string{"templates/*.html", "templates/partials/*.html"}}
	Slots = shell.Layer{FS: FS, Patterns: []string{"templates/slots/*.html"}}
)

// Static is the static folder as served: the library's main.css and
// main.js come with monbooru's own monbooru.css and monbooru.js after
// them, each pair in the one file.
var Static = shell.Stack(coreweb.Static, static, map[string]string{"main.css": "monbooru.css", "main.js": "monbooru.js"})

var static = func() fs.FS {
	sub, err := fs.Sub(FS, "static")
	if err != nil {
		panic(err)
	}
	return sub
}()
