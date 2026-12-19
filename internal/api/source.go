package api

import (
	"net/http"
	"slices"

	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/contract"
)

// tagVia is where the tags of a call go: under its own source for the token
// of a contract 2 plugin, whatever the call names, and under via for any
// other, which cannot name a source plugins and automations own.
func tagVia(w http.ResponseWriter, r *http.Request, via string, sources ...string) (string, bool) {
	if plugins.Contract2(plugins.TokenOf(r)) {
		return plugins.Source(plugins.Of(r)), true
	}
	if i := slices.IndexFunc(append(sources, via), plugins.OwnedSource); i >= 0 {
		contract.WriteError(w, http.StatusUnprocessableEntity, "reserved_source",
			"a source that starts with plugin: or automation: belongs to that plugin or automation")
		return "", false
	}
	return via, true
}
