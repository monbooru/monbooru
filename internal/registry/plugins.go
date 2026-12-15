package registry

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"

	"github.com/monbooru/monbooru/internal/shared/contract"
)

// Listed is each plugin this release lists for the platform, by name: the
// only archives an install may unpack.
func Listed(fsys fs.FS, platform string) map[string]contract.PluginAsset {
	out := map[string]contract.PluginAsset{}
	files, _ := fs.Glob(fsys, "plugins/plugins/*.json")
	for _, f := range files {
		data, err := fs.ReadFile(fsys, f)
		if err != nil {
			continue
		}
		var p struct {
			Assets map[string]contract.PluginAsset `json:"assets"`
		}
		if json.Unmarshal(data, &p) != nil {
			continue
		}
		if a, ok := p.Assets[platform]; ok && a.SHA256 != "" && a.Size > 0 {
			out[strings.TrimSuffix(path.Base(f), ".json")] = a
		}
	}
	return out
}
