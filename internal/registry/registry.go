package registry

import "embed"

//go:embed plugins/themes/light plugins/plugins plugins/registry.json
var FS embed.FS

const LightThemeDir = "plugins/themes/light"
