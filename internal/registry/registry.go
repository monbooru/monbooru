package registry

import "embed"

//go:embed plugins/themes/light
var FS embed.FS

const LightThemeDir = "plugins/themes/light"
