package web

import (
	"embed"
	"io/fs"

	"github.com/monbooru/moncore/app/shell"
)

//go:embed static templates
var FS embed.FS

// Pages are the library's pages and its slots' defaults, parsed after the
// frame and before the app's own layers.
var Pages = shell.Layer{FS: FS, Patterns: []string{"templates/*.html", "templates/partials/*.html"}}

// Static is FS's static folder as served: the library's main.css and
// main.js, which an app stacks its own after with shell.Stack.
var Static = func() fs.FS {
	sub, err := fs.Sub(FS, "static")
	if err != nil {
		panic(err)
	}
	return sub
}()
