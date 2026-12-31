package web

import (
	"embed"
	"io/fs"

	coreweb "github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/moncore/app/shell"
)

//go:embed static templates
var FS embed.FS

// Pages and Slots are parsed after the library's layer, so a slot here
// replaces its default.
var (
	Pages = shell.Layer{FS: FS, Patterns: []string{"templates/*.html", "templates/partials/*.html"}}
	Slots = shell.Layer{FS: FS, Patterns: []string{"templates/slots/*.html"}}
)

// Static is the library's static folder, with monbooru.css and
// monbooru.js appended to its main.css and main.js.
var Static = shell.Stack(coreweb.Static, static, map[string]string{"main.css": "monbooru.css", "main.js": "monbooru.js"})

var static = func() fs.FS {
	sub, err := fs.Sub(FS, "static")
	if err != nil {
		panic(err)
	}
	return sub
}()
