package web

import (
	"net/http"
	"strings"
)

var sameOrigin http.CrossOriginProtection

func IsPluginMount(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, PluginMountPrefix) }

// A mounted plugin's forms carry no app token, and with login off no
// session gates the mount either, so the CSRF check lets it by and only its
// origin is held.
func PluginMountOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsPluginMount(r) && sameOrigin.Check(r) != nil {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
