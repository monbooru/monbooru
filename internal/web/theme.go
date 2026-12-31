package web

import (
	"slices"

	"github.com/monbooru/moncore/webui"
)

// themeVars are the custom properties a theme sets: the stable surface
// the themes registry builds on, beside one --cat-<hex> per built-in
// category colour. Rules and every other variable may change in any
// release. The nav hues have no default in main.css.
var themeVars = append(slices.Clone(webui.ThemeVars),
	"--monloader", "--tagger", "--plugin", "--fav", "--remove", "--alternate", "--media-bg",
	"--nav-images", "--nav-inbox", "--nav-categories", "--nav-tags",
	"--nav-collections", "--nav-relations", "--nav-settings",
)

var mascotFaces = []string{"hello", "lost", "sleep", "panic", "sparkle-head"}
