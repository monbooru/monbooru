package web

import (
	"github.com/monbooru/monbooru/internal/api"
)

// Browsers fetch the manifest without credentials.
func appOpenPath(path string) bool { return path == "/manifest.json" || api.IsBooruPath(path) }
