package web

import (
	"net/http"
	"strings"
)

var sameOrigin http.CrossOriginProtection

func isPluginMount(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, pluginMountPrefix) }

// A mounted plugin's forms carry no monbooru token, and with login off no
// session gates the mount either, so the CSRF check lets it by and only its
// origin is held.
func pluginMountOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPluginMount(r) && sameOrigin.Check(r) != nil {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
