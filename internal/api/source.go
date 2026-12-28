package api

import (
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/httpx"
)

// tagVia is where the tags of a call go: under its own source for the token
// of a contract 2 plugin, whatever via the call names, and under via for any
// other. No caller may name a source another plugin or an automation owns.
func tagVia(w http.ResponseWriter, r *http.Request, via string, sources ...string) (string, bool) {
	own := ""
	if plugins.Contract2(apitoken.Of(r)) {
		own = plugins.Source(plugins.Of(r))
		via = own
	} else {
		sources = append(sources, via)
	}
	if slices.ContainsFunc(sources, func(s string) bool {
		return plugins.OwnedSource(s) && !strings.EqualFold(strings.TrimSpace(s), own)
	}) {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "reserved_source",
			"a source that starts with plugin: or automation: belongs to that plugin or automation")
		return "", false
	}
	return via, true
}
