package registry_test

import (
	"io/fs"
	"path"
	"testing"

	"github.com/monbooru/monbooru/internal/registry"
)

func TestBuiltinsAreEmbedded(t *testing.T) {
	for _, file := range []string{"theme.css", "logo.png", "favicon.png", "mascot-hello.png", "mascot-lost.png", "mascot-sleep.png", "mascot-panic.png", "mascot-sparkle-head.png"} {
		if _, err := fs.ReadFile(registry.FS, path.Join(registry.LightThemeDir, file)); err != nil {
			t.Errorf("light theme %s: %v", file, err)
		}
	}
	for _, file := range []string{"LICENSE", "theme.json"} {
		if _, err := fs.Stat(registry.FS, path.Join(registry.LightThemeDir, file)); err == nil {
			t.Errorf("light theme %s is embedded; the app's own licence covers the theme", file)
		}
	}
	if entries, err := fs.ReadDir(registry.FS, "plugins/themes"); err != nil || len(entries) != 1 {
		t.Errorf("embedded themes = %v, %v; want light alone", entries, err)
	}
}
