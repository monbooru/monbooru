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
