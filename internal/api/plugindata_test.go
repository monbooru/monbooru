package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/monwire"
)

func (e *testEnv) addPeer(name, class string) func(method, target, body string) *httptest.ResponseRecorder {
	secret := name + "-secret"
	e.cfg.Auth.Tokens = append(e.cfg.Auth.Tokens, apitoken.Token{ID: name, Name: name + " (paired)", TokenHash: apitoken.Hash(secret),
		Scopes: config.AllScopes, Paired: name, Class: class})
	return func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, req)
		return w
	}
}

func TestPluginData_IsWrittenAndReadBackUnderItsPlugin(t *testing.T) {
	env := newTestEnv(t)
	quality := env.addPeer("quality", apitoken.ClassPlugin)
	other := env.addPeer("simple-edit", "")
	a, b := env.createTestImage(t, "a.png", 12, 10), env.createTestImage(t, "b.png", 13, 10)

	w := quality("PUT", "/api/v1/images/data/score", fmt.Sprintf(`{"values":{"%d":0.25,"%d":3,"999":1}}`, a, b))
	mustCode(t, w, http.StatusOK)
	if !strings.Contains(w.Body.String(), `"written":2`) {
		t.Errorf("batch = %s, want 2 written", w.Body.String())
	}
	path := fmt.Sprintf("/api/v1/images/%d/data/", a)
	mustCode(t, quality("PUT", path+"verdict", `{"value":"blurry"}`), http.StatusNoContent)
	mustCode(t, other("PUT", path+"score", `{"value":7}`), http.StatusNoContent)

	data := func(id int64) string {
		t.Helper()
		_, rest, ok := strings.Cut(env.do("GET", fmt.Sprintf("/api/v1/images/%d", id)).Body.String(), `"data":{`)
		if !ok {
			return ""
		}
		rest, _, _ = strings.Cut(rest, "}")
		return rest
	}
	if got, want := data(a), `"quality.score":0.25,"quality.verdict":"blurry","simple-edit.score":7`; got != want {
		t.Errorf("data = %s, want %s", got, want)
	}
	if body := env.do("GET", "/api/v1/images/search?q=data:quality.score:>1").Body.String(); !strings.Contains(body, `"total":1`) || !strings.Contains(body, `"data":{"quality.score":3}`) {
		t.Errorf("search = %s, want b with its value", body)
	}
	if body := env.do("GET", "/api/v1/images/search?sort=data:quality.score&order=asc").Body.String(); strings.Index(body, `"quality.score":0.25`) > strings.Index(body, `"quality.score":3`) {
		t.Errorf("ascending = %s", body)
	}

	mustCode(t, quality("DELETE", path+"score", ""), http.StatusNoContent)
	if got, want := data(a), `"quality.verdict":"blurry","simple-edit.score":7`; got != want {
		t.Errorf("after the delete, data = %s, want %s", got, want)
	}
	mustExec(t, env.database.Write, `DELETE FROM images WHERE id = ?`, a)
	if n := countRows(t, env.database, "image_plugin_data WHERE image_id = ?", a); n != 0 {
		t.Errorf("deleting the image left %d values", n)
	}
}

func TestPluginData_ADeleteTakesTheWriteScope(t *testing.T) {
	env := newTestEnv(t)
	env.cfg.Auth.Tokens = append(env.cfg.Auth.Tokens, apitoken.Token{ID: "quality", Name: "quality (plugin)", TokenHash: apitoken.Hash("quality-secret"),
		Scopes: []string{monwire.ScopeRead, monwire.ScopeWrite}, Paired: "quality", Class: apitoken.ClassPlugin})
	id := env.createTestImage(t, "a.png", 12, 10)
	one := fmt.Sprintf("/api/v1/images/%d/data/score", id)
	call := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, one, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer quality-secret")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		env.mux.ServeHTTP(w, req)
		return w
	}
	mustCode(t, call("PUT", `{"value":1}`), http.StatusNoContent)
	mustCode(t, call("DELETE", ""), http.StatusNoContent)
	if n := countRows(t, env.database, "image_plugin_data WHERE image_id = ?", id); n != 0 {
		t.Errorf("%d values left", n)
	}
	env.cfg.Auth.Tokens[len(env.cfg.Auth.Tokens)-1].Scopes = []string{monwire.ScopeRead, monwire.ScopeDelete}
	mustCode(t, call("DELETE", ""), http.StatusForbidden)
}

func TestPluginData_Refusals(t *testing.T) {
	env := newTestEnv(t)
	quality := env.addPeer("quality", "")
	id := env.createTestImage(t, "a.png", 12, 10)
	one := fmt.Sprintf("/api/v1/images/%d/data/score", id)

	for _, call := range [][3]string{{"PUT", "/api/v1/images/data/score", `{"values":{"1":1}}`}, {"PUT", one, `{"value":1}`}, {"DELETE", one, ""}} {
		w := doJSON(env.mux, call[0], call[1], []byte(call[2]))
		mustCode(t, w, http.StatusForbidden)
		if !strings.Contains(w.Body.String(), "no_plugin") {
			t.Errorf("%s = %s, want no_plugin", call[1], w.Body.String())
		}
	}
	mustCode(t, env.addPeer("monloader", "")("PUT", one, `{"value":1}`), http.StatusForbidden)

	for body, want := range map[string]int{
		`{"value":null}`: 422, `{}`: 422, `{"value":true}`: 422, `{"value":"` + strings.Repeat("a", 257) + `"}`: 422, `{"value":"` + strings.Repeat("a", 256) + `"}`: 204,
	} {
		mustCode(t, quality("PUT", one, body), want)
	}
	mustCode(t, quality("PUT", "/api/v1/images/999/data/score", `{"value":1}`), http.StatusNotFound)
	mustCode(t, quality("PUT", fmt.Sprintf("/api/v1/images/%d/data/Score", id), `{"value":1}`), http.StatusUnprocessableEntity)
	if w := quality("PUT", "/api/v1/images/data/score", `{"values":{"abc":1}}`); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"values: abc: not an image id"`) {
		t.Errorf("a key that is no id = %d %s", w.Code, w.Body.String())
	}

	values := func(n int) string {
		list := make([]string, n)
		for i := range list {
			list[i] = fmt.Sprintf(`"%d":1`, i+1)
		}
		return `{"values":{` + strings.Join(list, ",") + `}}`
	}
	mustCode(t, quality("PUT", "/api/v1/images/data/score", values(maxDataValues)), http.StatusOK)
	if w := quality("PUT", "/api/v1/images/data/score", values(maxDataValues+1)); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "too_many_values") {
		t.Errorf("10,001 values = %d %s", w.Code, w.Body.String())
	}
	mustCode(t, quality("PUT", "/api/v1/images/data/score", `{"values":{}}`), http.StatusBadRequest)
	mustCode(t, quality("PUT", "/api/v1/images/data/score", `{"values":{"x":1}}`), http.StatusUnprocessableEntity)
	mustCode(t, quality("PUT", "/api/v1/images/data/score", fmt.Sprintf(`{"values":{"%d":[]}}`, id)), http.StatusUnprocessableEntity)

	for i := range 31 {
		mustCode(t, quality("PUT", fmt.Sprintf("/api/v1/images/%d/data/k%d", id, i), `{"value":1}`), http.StatusNoContent)
	}
	if w := quality("PUT", fmt.Sprintf("/api/v1/images/%d/data/k31", id), `{"value":1}`); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "too_many_keys") {
		t.Errorf("a 33rd key = %d %s", w.Code, w.Body.String())
	}
	mustCode(t, quality("PUT", one, `{"value":2}`), http.StatusNoContent)
}
