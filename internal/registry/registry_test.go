package registry_test

import (
	"io/fs"
	"path"
	"testing"
	"testing/fstest"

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

func TestTheRegistrysPluginsAreEmbedded(t *testing.T) {
	files, err := fs.Glob(registry.FS, "plugins/plugins/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("embedded plugin entries = %v, %v; want the registry's plugins/", files, err)
	}
}

func TestTheReleaseListsThePluginsBuiltForAPlatform(t *testing.T) {
	const asset = `{"url":"https://x/a.tar.gz","size":3,"sha256":"abc"}`
	tree := fstest.MapFS{
		"plugins/plugins/built.json": {Data: []byte(`{"format":2,"language":"go","assets":{"linux_amd64":` + asset + `}}`)},
		"plugins/plugins/new.json":   {Data: []byte(`{"format":2,"language":"go"}`)},
		"plugins/plugins/link.json":  {Data: []byte(`{"format":1,"language":"python"}`)},
	}
	if listed := registry.Listed(tree, "linux_amd64"); len(listed) != 1 || listed["built"].SHA256 != "abc" {
		t.Errorf("listed for linux_amd64 = %v", listed)
	}
	if listed := registry.Listed(tree, "windows_arm64"); len(listed) != 0 {
		t.Errorf("listed for windows_arm64 = %v", listed)
	}
}

func TestTheRegistrysPicksAreRead(t *testing.T) {
	if picks := registry.Picks(registry.FS, "taggers"); len(picks) == 0 {
		t.Errorf("embedded tagger picks = %v; want the registry.json picks", picks)
	}
	tree := fstest.MapFS{"plugins/registry.json": {Data: []byte(`{"format":1,"picks":{"taggers":["joytag"],"plugins":[]}}`)}}
	if picks := registry.Picks(tree, "taggers"); len(picks) != 1 || picks[0] != "joytag" {
		t.Errorf("tagger picks = %v", picks)
	}
	if picks := registry.Picks(fstest.MapFS{}, "taggers"); picks != nil {
		t.Errorf("picks without a registry.json = %v", picks)
	}
}
