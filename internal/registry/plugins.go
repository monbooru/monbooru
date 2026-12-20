package registry

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"

	"github.com/monbooru/monbooru/internal/shared/contract"
)

// Listed is each plugin this release lists for the platform, by name: with
// the signed manifest's, the only archives an install may unpack.
func Listed(fsys fs.FS, platform string) map[string]contract.PluginAsset {
	out := map[string]contract.PluginAsset{}
	files, _ := fs.Glob(fsys, "plugins/plugins/*.json")
	for _, f := range files {
		data, err := fs.ReadFile(fsys, f)
		if err != nil {
			continue
		}
		if a, ok := pluginAsset(data, platform); ok {
			out[strings.TrimSuffix(path.Base(f), ".json")] = a
		}
	}
	return out
}

// pluginAsset reads a registry plugins/<name>.json for one platform's asset.
func pluginAsset(data []byte, platform string) (contract.PluginAsset, bool) {
	var p struct {
		Assets map[string]contract.PluginAsset `json:"assets"`
	}
	if json.Unmarshal(data, &p) != nil {
		return contract.PluginAsset{}, false
	}
	a, ok := p.Assets[platform]
	return a, ok && a.SHA256 != "" && a.Size > 0
}

// Picks are the names the registry recommends among one kind, taggers or
// plugins, as its registry.json said when this build was made.
func Picks(fsys fs.FS, kind string) []string {
	data, err := fs.ReadFile(fsys, "plugins/registry.json")
	if err != nil {
		return nil
	}
	var r struct {
		Picks map[string][]string `json:"picks"`
	}
	if json.Unmarshal(data, &r) != nil {
		return nil
	}
	return r.Picks[kind]
}
