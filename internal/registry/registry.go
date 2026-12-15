package registry

import "embed"

//go:embed plugins/themes/light plugins/plugins
var FS embed.FS

const LightThemeDir = "plugins/themes/light"
