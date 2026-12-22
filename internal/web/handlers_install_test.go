package web

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/webui"
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
)

type installTokens struct{ monloader, handMade, plugin string }

func installServer(t *testing.T, allow bool) (*Server, installTokens) {
	t.Helper()
	srv := newTestServer(t)
	ml, mlSecret := apitoken.New("monloader (paired)", config.AllScopes)
	ml.Paired = "monloader"
	hand, handSecret := apitoken.New("everything", config.AllScopes)
	pl, plSecret := apitoken.New("monedit (paired)", config.AllScopes)
	pl.Paired = "monedit"
	setTokens(srv, []apitoken.Token{ml, hand, pl})
	srv.cfgMu.Lock()
	srv.cfg.Monloader.AllowInstall = allow
	srv.cfgMu.Unlock()
	return srv, installTokens{"Bearer " + mlSecret, "Bearer " + handSecret, "Bearer " + plSecret}
}

func send(srv *Server, method, target, bearer string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	req.Header.Set("Authorization", bearer)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

func themeTar(t *testing.T, files map[string]string, extra ...*tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, data := range files {
		_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(data))})
		_, _ = tw.Write([]byte(data))
	}
	for _, h := range extra {
		_ = tw.WriteHeader(h)
	}
	_ = tw.Close()
	return buf.Bytes()
}

const okThemeCSS = ":root { --bg: #101010; --fg: #eeeeee; }\n"

func TestOnlyMonloadersTokenWithTheSwitchOnInstalls(t *testing.T) {
	srv, tok := installServer(t, false)
	w := send(srv, "GET", "/api/v1/install", tok.monloader, nil)
	mustCode(t, w, http.StatusOK)
	if strings.TrimSpace(w.Body.String()) != `{"allowed":false,"plugins":[],"signed":true}` {
		t.Errorf("switch off: %s", w.Body.String())
	}
	tarball := themeTar(t, map[string]string{"theme.css": okThemeCSS})
	for _, c := range []struct{ method, path string }{{"PUT", "/api/v1/install/themes/mine"}, {"POST", "/api/v1/install/themes/mine/remove"}} {
		mustCode(t, send(srv, c.method, c.path, tok.monloader, tarball), http.StatusForbidden)
	}
	srv.cfgMu.Lock()
	srv.cfg.Monloader.AllowInstall = true
	srv.cfgMu.Unlock()
	for _, bearer := range []string{tok.handMade, tok.plugin} {
		mustCode(t, send(srv, "GET", "/api/v1/install", bearer, nil), http.StatusForbidden)
		mustCode(t, send(srv, "PUT", "/api/v1/install/themes/mine", bearer, tarball), http.StatusForbidden)
	}
	mustCode(t, send(srv, "GET", "/api/v1/install", "", nil), http.StatusUnauthorized)
	w = send(srv, "GET", "/api/v1/install", tok.monloader, nil)
	mustCode(t, w, http.StatusOK)
	var v installView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || !v.Allowed || v.Version == "" || !strings.Contains(v.Platform, "_") || len(v.Themes) < 2 || !v.Signed {
		t.Errorf("answer = %s (%v)", w.Body.String(), err)
	}
}

func TestAThemeIsInstalledCheckedAndRemoved(t *testing.T) {
	srv, tok := installServer(t, true)
	good := map[string]string{"theme.css": okThemeCSS, "logo.png": "\x89PNG\r\n\x1a\nxx", "LICENSE": "x"}
	mustCode(t, send(srv, "PUT", "/api/v1/install/themes/mine", tok.monloader, themeTar(t, good)), http.StatusNoContent)
	themes, _ := webui.ListThemes(builtinThemes, srv.themesDir())
	if _, found := webui.FindTheme(themes, "mine"); !found {
		t.Fatal("the theme is not in the picker's list")
	}
	page := do(srv, "GET", "/settings")
	mustCode(t, page, http.StatusOK)
	wantIn(t, page.Body.String(), ">mine<")
	for name, body := range map[string][]byte{
		"a link":               themeTar(t, map[string]string{"theme.css": okThemeCSS}, &tar.Header{Typeflag: tar.TypeSymlink, Name: "logo.png", Linkname: "/etc/passwd"}),
		"a path out":           themeTar(t, map[string]string{"theme.css": okThemeCSS, "../x.css": "x"}),
		"another file":         themeTar(t, map[string]string{"theme.css": okThemeCSS, "script.js": "x"}),
		"no css":               themeTar(t, map[string]string{"LICENSE": "x"}),
		"a css that fetches":   themeTar(t, map[string]string{"theme.css": ":root { --bg: url(https://x.test/a.png); }"}),
		"an image that is not": themeTar(t, map[string]string{"theme.css": okThemeCSS, "logo.png": "GIF89a"}),
	} {
		if w := send(srv, "PUT", "/api/v1/install/themes/other", tok.monloader, body); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	if _, err := os.Stat(filepath.Join(srv.themesDir(), "other")); !os.IsNotExist(err) {
		t.Error("a refused theme left a folder")
	}
	for _, name := range []string{"light", "dark", "con", "nul", "aux.x", "abc."} {
		mustCode(t, send(srv, "PUT", "/api/v1/install/themes/"+name, tok.monloader, themeTar(t, good)), http.StatusUnprocessableEntity)
	}
	srv.cfgMu.Lock()
	srv.cfg.Server.Theme = "mine"
	srv.cfgMu.Unlock()
	mustCode(t, send(srv, "POST", "/api/v1/install/themes/mine/remove", tok.monloader, nil), http.StatusConflict)
	srv.cfgMu.Lock()
	srv.cfg.Server.Theme = ""
	srv.cfgMu.Unlock()
	mustCode(t, send(srv, "POST", "/api/v1/install/themes/mine/remove", tok.monloader, nil), http.StatusNoContent)
	mustCode(t, send(srv, "POST", "/api/v1/install/themes/light/remove", tok.monloader, nil), http.StatusNotFound)
	if os.Geteuid() != 0 {
		if err := os.Chmod(srv.themesDir(), 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(srv.themesDir(), 0o755) })
		mustCode(t, send(srv, "PUT", "/api/v1/install/themes/mine", tok.monloader, themeTar(t, good)), http.StatusConflict)
	}
}

func TestAWorkersModelsReadInstalledPartialOrFailing(t *testing.T) {
	catalog := []worker.CatalogEntry{
		{Name: "half", Files: []worker.CatalogFile{{Filename: "model.onnx", Size: 3, SHA256: "abc"}}, Command: "curl ..."},
		{Name: "broken", Files: []worker.CatalogFile{{Filename: "model.onnx", Size: 3, SHA256: "abc"}}},
	}
	got := modelStates([]worker.Model{
		{Name: "ready", Ready: true},
		{Name: "half", Reason: "model.onnx missing"},
		{Name: "broken", Reason: "bad labels"},
		{Name: "checked", Ready: true},
		{Name: "half", Reason: "reading the weights"},
	}, catalog, map[string]bool{"ready": true}, func(m string) string {
		if m == "checked" {
			return "tagged nothing"
		}
		return ""
	})
	want := []contract.InstallModel{{Name: "ready", State: "installed", Enabled: true}, {Name: "half", State: "partial"},
		{Name: "broken", State: "failing", Reason: "bad labels"}, {Name: "checked", State: "failing", Reason: "tagged nothing"},
		{Name: "half", State: "installed", Reason: "reading the weights"}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
	for v, want := range map[*tagger.WorkerView]string{
		{Up: true}: "online", {OnDemand: true}: "asleep", {Paused: true, Up: true}: "paused", {}: "offline",
		{OnDemand: true, Up: true}: "asleep", {OnDemand: true, Up: true, InUse: true}: "online",
	} {
		if got := installWorkerState(*v); got != want {
			t.Errorf("%+v: %s, want %s", *v, got, want)
		}
	}
}

func TestTheAnswerListsAWorkersOwnCatalog(t *testing.T) {
	srv, tok := installServer(t, true)
	w := taggertest.Use(t, map[string][]string{"wd-swinv2": {"smile"}})
	free := int64(5 << 30)
	f := w.Fake()
	f.Mu.Lock()
	f.Info.FreeBytes, f.Info.ModelsWritable = &free, true
	f.Catalog = []worker.CatalogEntry{{Name: "wd-swinv2", Files: []worker.CatalogFile{{URL: "https://huggingface.co/x/model.onnx", Filename: "model.onnx", Size: 467, SHA256: "ab12"}}}}
	f.Mu.Unlock()
	w.Refresh()
	resp := send(srv, "GET", "/api/v1/install", tok.monloader, nil)
	mustCode(t, resp, http.StatusOK)
	var v installView
	_ = json.Unmarshal(resp.Body.Bytes(), &v)
	if len(v.Workers) != 1 {
		t.Fatalf("workers = %s", resp.Body.String())
	}
	got := v.Workers[0]
	if got.State != "online" || got.FreeBytes == nil || *got.FreeBytes != free || !got.Writable || len(got.Catalog) != 1 || got.Catalog[0].Files[0].SHA256 != "ab12" || got.Models[0].State != "installed" {
		t.Errorf("worker = %+v", got)
	}
}

func TestTheInstallSchemasNameTheFieldsTheAnswerCarries(t *testing.T) {
	srv, _ := installServer(t, true)
	w := send(srv, "GET", "/api/v1/openapi.json", "", nil)
	mustCode(t, w, http.StatusOK)
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	for schema, typ := range map[string]reflect.Type{
		"InstallState":  reflect.TypeFor[installView](),
		"InstallWorker": reflect.TypeFor[installWorker](),
		"InstallTheme":  reflect.TypeFor[contract.InstallTheme](),
		"InstallPlugin": reflect.TypeFor[contract.InstallPlugin](),
		"PluginAsset":   reflect.TypeFor[contract.PluginAsset](),
		"InstallModel":  reflect.TypeFor[contract.InstallModel](),
		"InstallCheck":  reflect.TypeFor[contract.InstallCheck](),
		"PluginHello":   reflect.TypeFor[helloAnswer](),
	} {
		var names []string
		for _, f := range reflect.VisibleFields(typ) {
			if f.Anonymous {
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			names = append(names, name)
		}
		declared := slices.Sorted(maps.Keys(doc.Components.Schemas[schema].Properties))
		if slices.Sort(names); !slices.Equal(names, declared) {
			t.Errorf("%s declares %v, %s sends %v", schema, declared, typ, names)
		}
	}
}

func TestInstallingAThemeLeavesOneNamedAfterItAndOld(t *testing.T) {
	srv, tok := installServer(t, true)
	tarball := themeTar(t, map[string]string{"theme.css": okThemeCSS, "LICENSE": "x"})
	for _, name := range []string{"blue.old", "blue", "blue"} {
		mustCode(t, send(srv, "PUT", "/api/v1/install/themes/"+name, tok.monloader, tarball), http.StatusNoContent)
	}
	themes, _ := webui.ListThemes(builtinThemes, srv.themesDir())
	for _, name := range []string{"blue", "blue.old"} {
		if _, found := webui.FindTheme(themes, name); !found {
			t.Errorf("%s is gone after installing blue twice", name)
		}
	}
}

func TestAThemeDoesNotReplaceACSSOnlyOne(t *testing.T) {
	srv, tok := installServer(t, true)
	own := filepath.Join(srv.themesDir(), "solo2.css")
	mustWriteFile(t, own, []byte(okThemeCSS), 0o644)
	tarball := themeTar(t, map[string]string{"theme.css": okThemeCSS})
	for _, name := range []string{"solo2.css", "solo2"} {
		if w := send(srv, "PUT", "/api/v1/install/themes/"+name, tok.monloader, tarball); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"name_taken"`) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	if data, err := os.ReadFile(own); err != nil || string(data) != okThemeCSS {
		t.Errorf("the CSS-only theme is gone: %q %v", data, err)
	}
}

func TestAThemeOverItsLimitIsTooLarge(t *testing.T) {
	srv, tok := installServer(t, true)
	big := themeTar(t, map[string]string{"theme.css": okThemeCSS + "/*" + strings.Repeat("x", maxThemeTar) + "*/\n"})
	if w := send(srv, "PUT", "/api/v1/install/themes/big", tok.monloader, big); w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), `"too_large"`) {
		t.Errorf("a theme over 1 MiB: %d %s", w.Code, w.Body.String())
	}
}

func TestTheInstallStateNamesWhatAThemeFolderHoldsBeyondItsInstall(t *testing.T) {
	srv, tok := installServer(t, true)
	edited := func(name string) []string {
		t.Helper()
		var v installView
		if err := json.Unmarshal(send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		for _, th := range v.Themes {
			if th.Name == name {
				return th.Edited
			}
		}
		t.Fatalf("no theme %s in %+v", name, v.Themes)
		return nil
	}
	mustCode(t, send(srv, "PUT", "/api/v1/install/themes/mine", tok.monloader, themeTar(t, map[string]string{"theme.css": okThemeCSS, "LICENSE": "x"})), http.StatusNoContent)
	if got := edited("mine"); got != nil {
		t.Errorf("as installed: %v, want nothing edited", got)
	}
	dir := filepath.Join(srv.themesDir(), "mine")
	mustWriteFile(t, filepath.Join(dir, "theme.css"), []byte(":root { --bg: #ff0000; }\n"), 0o644)
	mustWriteFile(t, filepath.Join(dir, "my-notes.txt"), []byte("mine"), 0o644)
	if got := edited("mine"); !slices.Equal(got, []string{"my-notes.txt", "theme.css"}) {
		t.Errorf("edited by hand: %v, want the two files", got)
	}

	hand := filepath.Join(srv.themesDir(), "sea_glass")
	if err := os.MkdirAll(hand, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(hand, "theme.css"), []byte(okThemeCSS), 0o644)
	if got := edited("sea_glass"); !slices.Equal(got, []string{"theme.css"}) {
		t.Errorf("a folder made by hand: %v, want every file", got)
	}
	mustCode(t, send(srv, "PUT", "/api/v1/install/themes/sea_glass", tok.monloader, themeTar(t, map[string]string{"theme.css": okThemeCSS})), http.StatusNoContent)
	if got := edited("sea_glass"); got != nil {
		t.Errorf("once installed over: %v, want nothing edited", got)
	}
}
