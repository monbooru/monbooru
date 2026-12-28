package web

import (
	"encoding/json"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monwire/plugin"
)

// readManifest takes the manifest as an object, or as the text of a
// plugin.toml.
func ReadManifest(sent json.RawMessage) (plugin.Manifest, plugin.Report) {
	var text string
	if json.Unmarshal(sent, &text) != nil {
		return plugins.Host().ParseJSON(sent)
	}
	m, report := plugins.Host().Parse([]byte(text))
	if m.Contract < 2 && report.Err() == nil {
		report.Refused = append(report.Refused, "a manifest is sent with contract 2")
	}
	return m, report
}
