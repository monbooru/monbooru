package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/monwire"
)

func scopedRequest(t *testing.T, scopes []string, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := newBareEnv(t, nil, func(cfg *config.Config, g *gallery.Gallery) {
		cfg.Auth.Tokens = []apitoken.Token{{
			ID: "scoped", Name: "scoped", TokenHash: apitoken.Hash("scoped-token"), Scopes: scopes,
		}}
	})
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer scoped-token")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestBearerAuthEnforcesEachScopeArm(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scopes []string
		method string
		target string
		body   string
		want   int
	}{
		{"read token reads", []string{monwire.ScopeRead}, "GET", "/api/v1/tags", "", http.StatusOK},
		{"read token cannot write", []string{monwire.ScopeRead}, "POST", "/api/v1/tags", `{"name":"nope"}`, http.StatusForbidden},
		{"read token cannot patch", []string{monwire.ScopeRead}, "PATCH", "/api/v1/tags/1", `{"name":"nope"}`, http.StatusForbidden},
		{"read token cannot delete", []string{monwire.ScopeRead}, "DELETE", "/api/v1/tags/1", "", http.StatusForbidden},
		{"write token writes", []string{monwire.ScopeRead, monwire.ScopeWrite}, "POST", "/api/v1/tags", `{"name":"yes"}`, http.StatusCreated},
		{"write token cannot delete", []string{monwire.ScopeRead, monwire.ScopeWrite}, "DELETE", "/api/v1/tags/1", "", http.StatusForbidden},
		{"delete token deletes", []string{monwire.ScopeRead, monwire.ScopeDelete}, "DELETE", "/api/v1/tags/1", "", http.StatusNoContent},
		{"read token searches images", []string{monwire.ScopeRead}, "GET", "/api/v1/images/search", "", http.StatusOK},
		{"read token cannot tag an image", []string{monwire.ScopeRead}, "POST", "/api/v1/images/1/tags", `{"tags":["nope"]}`, http.StatusForbidden},
		{"write token tags past the scope check", []string{monwire.ScopeRead, monwire.ScopeWrite}, "POST", "/api/v1/images/1/tags", `{"tags":["yes"]}`, http.StatusNotFound},
		{"write token cannot delete an image", []string{monwire.ScopeRead, monwire.ScopeWrite}, "DELETE", "/api/v1/images/1", "", http.StatusForbidden},
		{"delete token deletes an image past the scope check", []string{monwire.ScopeRead, monwire.ScopeDelete}, "DELETE", "/api/v1/images/1", "", http.StatusNotFound},
	} {
		w := scopedRequest(t, tc.scopes, tc.method, tc.target, tc.body)
		wantCode(t, w, tc.want)
		if tc.want == http.StatusForbidden && !strings.Contains(w.Body.String(), "insufficient_scope") {
			t.Errorf("%s: body = %s, want insufficient_scope", tc.name, w.Body.String())
		}
	}
}

func TestAuthHandsTheHandlerItsToken(t *testing.T) {
	h := newBareHandler(t, nil, func(cfg *config.Config, _ *gallery.Gallery) {
		cfg.Auth.Tokens = []apitoken.Token{
			{ID: "own", Name: "own", TokenHash: apitoken.Hash("own-token"), Scopes: []string{monwire.ScopeRead}},
			{ID: "peer", Name: "simple-edit (paired)", TokenHash: apitoken.Hash("peer-token"), Scopes: []string{monwire.ScopeRead}, Paired: "simple-edit"},
		}
	})
	rt := mount(t, h)
	rt.API("GET /api/v1/whose", "", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(apitoken.Of(r).ID + "|" + plugins.Of(r)))
	})
	for secret, want := range map[string]string{"own-token": "own|", "peer-token": "peer|simple-edit"} {
		req := httptest.NewRequest("GET", "/api/v1/whose", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, req)
		if got := w.Body.String(); got != want {
			t.Errorf("%s: got %q, want %q", secret, got, want)
		}
	}
}
