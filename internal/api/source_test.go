package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/contract"
)

func sourceEnv(t *testing.T) *testEnv {
	e := newTestEnv(t)
	for _, tok := range []apitoken.Token{
		{Name: "quality (plugin)", Paired: "quality", Class: apitoken.ClassPlugin},
		{Name: "notes (paired)", Paired: "notes", Class: apitoken.ClassPluginPaired},
		{Name: "simple-edit (paired)", Paired: "simple-edit"},
		{Name: "monloader (paired)", Paired: "monloader"},
	} {
		tok.ID, tok.TokenHash, tok.Scopes = tok.Paired, apitoken.Hash(tok.Paired), config.AllScopes
		e.cfg.Auth.Tokens = append(e.cfg.Auth.Tokens, tok)
	}
	return e
}

func (e *testEnv) as(secret, method, target, contentType string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+secret)
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

func (e *testEnv) sources(t *testing.T, id int64) map[string]string {
	t.Helper()
	rows, err := e.database.Read.Query(`SELECT t.name, group_concat(s.source, ' ') FROM image_tag_sources s JOIN tags t ON t.id = s.tag_id WHERE s.image_id = ? AND s.source != 'monbooru' GROUP BY t.name`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var name, source string
		if err := rows.Scan(&name, &source); err != nil {
			t.Fatal(err)
		}
		out[name] = source
	}
	return out
}

func wantSources(t *testing.T, got, want map[string]string) {
	t.Helper()
	if !maps.Equal(got, want) {
		t.Errorf("sources = %v, want %v", got, want)
	}
}

func TestTheTagsACallAddsGoUnderItsOwnSource(t *testing.T) {
	e := sourceEnv(t)
	for _, tc := range []struct {
		caller, via string
		status      int
		source      string
	}{
		{"quality", "", http.StatusOK, "plugin:quality"},
		{"quality", "user", http.StatusOK, "plugin:quality"},
		{"quality", "plugin:other", http.StatusOK, "plugin:quality"},
		{"notes", "danbooru", http.StatusOK, "plugin:notes"},
		{"simple-edit", "", http.StatusOK, "api"},
		{"simple-edit", "anything", http.StatusOK, "anything"},
		{"simple-edit", "plugin:quality", http.StatusUnprocessableEntity, ""},
		{"simple-edit", "plugin:simple-edit", http.StatusUnprocessableEntity, ""},
		{"simple-edit", "Automation:night", http.StatusUnprocessableEntity, ""},
		{"monloader", "danbooru", http.StatusOK, "danbooru"},
		{testAPIToken, "my-script", http.StatusOK, "my-script"},
		{testAPIToken, "PLUGIN:quality", http.StatusUnprocessableEntity, ""},
	} {
		t.Run(tc.caller+" via "+tc.via, func(t *testing.T) {
			id := e.createTestImage(t, fmt.Sprintf("%x.png", tc.caller+tc.via), 4+len(tc.caller), 4+len(tc.via))
			body, _ := json.Marshal(map[string]any{"tags": []string{"low_quality"}, "via": tc.via})
			w := e.as(tc.caller, "POST", fmt.Sprintf("/api/v1/images/%d/tags", id), "application/json", body)
			mustCode(t, w, tc.status)
			if tc.status != http.StatusOK {
				wantIn(t, w.Body.String(), "reserved_source")
				wantSources(t, e.sources(t, id), map[string]string{})
				return
			}
			wantSources(t, e.sources(t, id), map[string]string{"low_quality": tc.source})
		})
	}
}

func form(t *testing.T, png []byte, fields map[string]string) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	part, err := w.CreateFormFile(contract.FieldFile, "a.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(png)
	_ = w.Close()
	return w.FormDataContentType(), buf.Bytes()
}

func pngOf(t *testing.T, e *testEnv, name string, w, h int) []byte {
	t.Helper()
	path := e.writePNG(t, name, w, h)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	return data
}

func created(t *testing.T, w *httptest.ResponseRecorder) int64 {
	t.Helper()
	var got struct {
		ID    int64
		Image struct{ ID int64 }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.ID+got.Image.ID == 0 {
		t.Fatalf("answer = %d %s", w.Code, w.Body.String())
	}
	return got.ID + got.Image.ID
}

func TestAPushOfAContract2PluginTagsUnderItsOwnSource(t *testing.T) {
	e := sourceEnv(t)
	png := pngOf(t, e, "push.png", 9, 5)
	push := func(caller string, fields map[string]string) *httptest.ResponseRecorder {
		ct, body := form(t, png, fields)
		return e.as(caller, "POST", "/api/v1/images", ct, body)
	}
	w := push("quality", map[string]string{"tags": `["a"]`, "client_tags": `["b"]`, "via": "user", "source": "danbooru", "post_id": "7"})
	mustCode(t, w, http.StatusCreated)
	id := created(t, w)
	wantSources(t, e.sources(t, id), map[string]string{"a": "plugin:quality", "b": "plugin:quality"})
	var origin, site string
	if err := e.database.Read.QueryRow(`SELECT origin, source FROM images WHERE id = ?`, id).Scan(&origin, &site); err != nil || origin != "plugin:quality" || site != "danbooru" {
		t.Errorf("origin %q, site %q, %v: want the plugin and the site it named", origin, site, err)
	}

	mustCode(t, push("monloader", map[string]string{"tags": `["a","c"]`, "source": "danbooru", "post_id": "7"}), http.StatusOK)
	w = push("quality", map[string]string{"tags": `["d"]`, "source": "danbooru", "post_id": "7"})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), `"tags_added":1`)
	got := e.sources(t, id)
	for name, want := range map[string][]string{"a": {"plugin:quality", "danbooru"}, "b": {"plugin:quality"}, "c": {"danbooru"}, "d": {"plugin:quality"}} {
		have := strings.Fields(got[name])
		slices.Sort(have)
		if slices.Sort(want); !slices.Equal(have, want) {
			t.Errorf("%s is under %v, want %v", name, have, want)
		}
	}

	for _, fields := range []map[string]string{{"via": "plugin:quality"}, {"source": "plugin:quality"}, {"source": "automation:x"}} {
		w := push("simple-edit", fields)
		mustCode(t, w, http.StatusUnprocessableEntity)
		wantIn(t, w.Body.String(), "reserved_source")
	}
	mustCode(t, e.as("simple-edit", "PATCH", fmt.Sprintf("/api/v1/images/%d", id), "application/json", []byte(`{"source":"plugin:quality"}`)), http.StatusUnprocessableEntity)
}

func TestAContract2PluginNamesNoOtherOwnedSource(t *testing.T) {
	e := sourceEnv(t)
	id := e.createTestImage(t, "own.png", 6, 7)
	png := pngOf(t, e, "other.png", 9, 6)
	for _, source := range []string{"plugin:notes", "Automation:night"} {
		ct, body := form(t, png, map[string]string{"tags": `["a"]`, "source": source})
		w := e.as("quality", "POST", "/api/v1/images", ct, body)
		mustCode(t, w, http.StatusUnprocessableEntity)
		wantIn(t, w.Body.String(), "reserved_source")
		patch, _ := json.Marshal(map[string]string{"source": source})
		mustCode(t, e.as("quality", "PATCH", fmt.Sprintf("/api/v1/images/%d", id), "application/json", patch), http.StatusUnprocessableEntity)
	}
	mustCode(t, e.as("quality", "PATCH", fmt.Sprintf("/api/v1/images/%d", id), "application/json", []byte(`{"source":"plugin:quality"}`)), http.StatusOK)
	var site string
	if err := e.database.Read.QueryRow(`SELECT source FROM images WHERE id = ?`, id).Scan(&site); err != nil || site != "plugin:quality" {
		t.Errorf("site %q, %v: want the plugin's own", site, err)
	}
}

func TestAReplaceByAContract2PluginTagsUnderItsOwnSource(t *testing.T) {
	e := sourceEnv(t)
	id := e.createTestImage(t, "old.png", 6, 6)
	target := fmt.Sprintf("/api/v1/images/%d/file", id)
	ct, body := form(t, pngOf(t, e, "new.png", 7, 11), map[string]string{"tags": `["sharp"]`, "source": "danbooru"})
	mustCode(t, e.as("notes", "POST", target, ct, body), http.StatusOK)
	if got := e.sources(t, id)["sharp"]; got != "plugin:notes" {
		t.Errorf("sharp is under %q", got)
	}
	ct, body = form(t, pngOf(t, e, "newer.png", 8, 11), map[string]string{"source": "plugin:notes"})
	mustCode(t, e.as("simple-edit", "POST", target, ct, body), http.StatusUnprocessableEntity)
}

func TestEnrichIsNotAContract2Plugins(t *testing.T) {
	e := sourceEnv(t)
	id := e.createTestImage(t, "e.png", 6, 6)
	target, body := fmt.Sprintf("/api/v1/images/%d/enrich", id), []byte(`{"source":"danbooru","tags":["a"]}`)
	for caller, want := range map[string]int{"quality": http.StatusForbidden, "notes": http.StatusForbidden, "simple-edit": http.StatusOK, "monloader": http.StatusOK} {
		mustCode(t, e.as(caller, "POST", target, "application/json", body), want)
	}
	mustCode(t, e.as("monloader", "POST", target, "application/json", []byte(`{"source":"plugin:quality","tags":["a"]}`)), http.StatusUnprocessableEntity)
	wantSources(t, e.sources(t, id), map[string]string{"a": "danbooru"})
}

func TestAPluginTakesOffWhatItsOwnSourceGave(t *testing.T) {
	e := sourceEnv(t)
	e.cfg.Auth.Tokens[len(e.cfg.Auth.Tokens)-4].Scopes = []string{config.ScopeRead, config.ScopeWrite}
	id := e.createTestImage(t, "a.png", 12, 10)
	post := func(caller, body string, want int) string {
		t.Helper()
		w := e.as(caller, "POST", fmt.Sprintf("/api/v1/images/%d/tags", id), "application/json", []byte(body))
		mustCode(t, w, want)
		return w.Body.String()
	}
	post("quality", `{"tags":["blurry","shared","stays"],"items":[{"name":"dark","confidence":0.8,"is_auto":true}]}`, http.StatusOK)
	post("simple-edit", `{"tags":["shared","edited"],"via":"simple-edit"}`, http.StatusOK)
	post(testAPIToken, `{"tags":["mine"],"via":"user"}`, http.StatusOK)

	answer := post("quality", `{"tags":["sharp"],"remove":["blurry","shared","dark","mine","edited","never_seen"],"via":"user"}`, http.StatusOK)
	wantIn(t, answer, `"sharp"`)
	wantNotIn(t, answer, `"blurry"`)
	left := map[string]string{"stays": "plugin:quality", "sharp": "plugin:quality", "shared": "simple-edit", "edited": "simple-edit", "mine": "user"}
	wantSources(t, e.sources(t, id), left)
	if n := countRows(t, e.database, "image_tags it JOIN tags t ON t.id = it.tag_id WHERE t.name IN ('blurry', 'dark')"); n != 0 {
		t.Errorf("%d of its tags are still on the image", n)
	}

	for _, body := range []string{`{"remove":["edited"]}`, `{"remove":["edited"],"tags":["new"],"via":"simple-edit"}`, `{"remove":["mine"],"via":"user"}`} {
		for _, caller := range []string{"simple-edit", "monloader", testAPIToken} {
			wantIn(t, post(caller, body, http.StatusForbidden), "no_plugin")
		}
	}
	wantSources(t, e.sources(t, id), left)

	post("quality", `{"tags":["stays"],"remove":["stays"]}`, http.StatusOK)
	wantSources(t, e.sources(t, id), left)

	post(testAPIToken, `{"tags":["artist:stays"],"via":"ci"}`, http.StatusOK)
	wantIn(t, post("quality", `{"tags":["new"],"remove":["stays"]}`, http.StatusConflict), "use category:name")
	post("quality", `{"remove":["general:stays"]}`, http.StatusOK)
	wantSources(t, e.sources(t, id), map[string]string{"stays": "ci", "sharp": "plugin:quality", "shared": "simple-edit", "edited": "simple-edit", "mine": "user"})
}
