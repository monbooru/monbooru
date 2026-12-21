package plugins

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestCallsToPluginsTakeNoProxyFromTheEnvironment(t *testing.T) {
	var p *Peers
	mount := p.MountProxy(httptest.NewRequest("GET", "/plugins/notes/", nil), "notes", &url.URL{}, "", "", "")
	for name, rt := range map[string]http.RoundTripper{"a stream": streamClient.Transport, "a page": mount.Transport} {
		if tr, ok := rt.(*http.Transport); !ok || tr.Proxy != nil {
			t.Errorf("%s takes a proxy", name)
		}
	}
}
