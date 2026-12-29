package web

import (
	"bytes"
	"image/color"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/moncore/logx"
)

func newSetupServer(t *testing.T) *Server {
	t.Helper()
	isolateDesktopHome(t)
	srv := newTestServerWith(t, false, func(c *config.Config) {
		c.Server.BindAddress = "127.0.0.1:8455"
		c.SetupDone = false
	})
	srv.Desktop = true
	isolateDesktopApp(t, srv)
	return srv
}

func postSetup(srv *Server, body string) *httptest.ResponseRecorder {
	r := localRequest("POST", "/setup", body)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if srv.Conf.Current().Auth.EnablePassword {
		r.AddCookie(&http.Cookie{Name: "monbooru_session", Value: srv.Sessions.Create(1)})
	}
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	return w
}

func setupForm(t *testing.T, extra string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pics")
	mustMkdirAll(t, dir, 0o755)
	return "gallery_path=" + url.QueryEscape(dir) + "&" + extra
}

func TestSetupGateRedirectsEveryPage(t *testing.T) {
	srv := newSetupServer(t)
	h := srv.Handler()
	for _, path := range []string{"/", "/tags", "/settings", "/collections"} {
		w := httptest.NewRecorder()
		r := localRequest("GET", path, "")
		h.ServeHTTP(w, r)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup" {
			t.Errorf("%s: status = %d location = %q, want 303 -> /setup", path, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestSetupGateExemptsWhatTheWizardNeeds(t *testing.T) {
	srv := newSetupServer(t)
	h := srv.Handler()
	for _, path := range []string{"/health", "/setup", "/static/main.css"} {
		w := callLocal(h.ServeHTTP, "GET", path, "")
		if w.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", path, w.Code)
		}
	}
}

func TestSetupGateLeavesTheLoginReachable(t *testing.T) {
	srv := newSetupServer(t)
	if err := srv.WithConfig(func(c *config.Config) error {
		c.Auth.EnablePassword = true
		c.Auth.PasswordHash = "$2a$10$hash"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	for _, path := range []string{"/login", "/manifest.json"} {
		w := callLocal(h.ServeHTTP, "GET", path, "")
		if w.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", path, w.Code)
		}
	}
}

func TestSetupGateAnswersTheAPIInItsOwnEnvelope(t *testing.T) {
	srv := newSetupServer(t)
	h := srv.Handler()
	w := callLocal(h.ServeHTTP, "POST", "/api/v1/pair/request", "")
	mustCode(t, w, http.StatusConflict)
	var body struct{ Error, Code string }
	mustUnmarshal(t, w.Body.Bytes(), &body)
	if body.Code != "setup_required" {
		t.Errorf("code = %q, want setup_required", body.Code)
	}
}

func TestSetupGateRefusalIsReadableAcrossOrigins(t *testing.T) {
	srv := newSetupServer(t)
	editConfig(srv, func(c *config.Config) { c.Server.CORSOrigins = []string{"moz-extension://x"} })
	h := srv.Handler()
	r := localRequest("POST", "/api/v1/pair/request", "")
	r.Header.Set("Origin", "moz-extension://x")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	mustCode(t, w, http.StatusConflict)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "moz-extension://x" {
		t.Errorf("Access-Control-Allow-Origin = %q, want the listed origin", got)
	}

	r = localRequest("OPTIONS", "/api/v1/images", "")
	r.Header.Set("Origin", "moz-extension://x")
	r.Header.Set("Access-Control-Request-Method", "POST")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	mustCode(t, w, http.StatusNoContent)
	if got := w.Header().Get("Access-Control-Allow-Methods"); got == "" {
		t.Error("the preflight carries no Access-Control-Allow-Methods")
	}
}

func TestSetupGateAnswersHTMXWithARedirectHeader(t *testing.T) {
	srv := newSetupServer(t)
	h := srv.Handler()
	w := httptest.NewRecorder()
	r := localRequest("GET", "/internal/sidebar", "")
	r.Header.Set("HX-Request", "true")
	h.ServeHTTP(w, r)
	if got := w.Header().Get("HX-Redirect"); got != "/setup" {
		t.Errorf("HX-Redirect = %q, want /setup", got)
	}
}

func TestSetupGateIsOffWithoutTheDesktopProfile(t *testing.T) {
	srv := newTestServerWith(t, false, func(c *config.Config) { c.SetupDone = false })
	h := srv.Handler()
	w := callLocal(h.ServeHTTP, "GET", "/", "")
	wantCode(t, w, http.StatusOK)
	w = callLocal(h.ServeHTTP, "GET", "/setup", "")
	wantCode(t, w, http.StatusNotFound)
}

func TestSetupRepointsTheGalleryAndClearsTheGate(t *testing.T) {
	srv := newSetupServer(t)
	dir := filepath.Join(t.TempDir(), "pics")
	mustMkdirAll(t, dir, 0o755)
	w := postSetup(srv, "gallery_path="+url.QueryEscape(dir)+"&reach=local")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("status = %d location = %q: %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if got := srv.Active().GalleryPath; got != dir {
		t.Errorf("gallery path = %q, want %q", got, dir)
	}
	if srv.SetupPending() {
		t.Error("the gate should be down once the wizard is through")
	}
}

func TestSetupIndexesTheFolderItIsGiven(t *testing.T) {
	srv := newSetupServer(t)
	dir := filepath.Join(t.TempDir(), "pics")
	mustMkdirAll(t, dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "a.png"), tinyPNG(t, 8, 8, color.RGBA{R: 200, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := postSetup(srv, "gallery_path="+url.QueryEscape(dir)+"&reach=local"); w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	if !srv.Jobs.WaitIdle(30 * time.Second) {
		t.Fatal("the sync did not end")
	}
	if n := countRows(t, srv.Db(), "images"); n != 1 {
		t.Errorf("images after setup = %d, want 1", n)
	}
}

func TestSetupRefusesAnUnreadableFolder(t *testing.T) {
	srv := newSetupServer(t)
	missing := filepath.Join(t.TempDir(), "not-here")
	w := postSetup(srv, "gallery_path="+url.QueryEscape(missing)+"&reach=lan")
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "not readable")
	if !srv.SetupPending() {
		t.Error("a failed submit must not clear the gate")
	}
	if got := srv.Conf.Current().Server.BindAddress; got != "127.0.0.1:8455" {
		t.Errorf("bind = %q, want the address left alone", got)
	}
}

func TestSetupRefusalKeepsWhatWasEntered(t *testing.T) {
	srv := newSetupServer(t)
	missing := filepath.Join(t.TempDir(), "not-here")
	w := postSetup(srv, "gallery_path="+url.QueryEscape(missing)+"&reach=lan&start_at_login=on")
	body := w.Body.String()
	wantIn(t, body, missing)
	wantIn(t, body, `value="lan" checked`)
}

func TestSetupOpensTheBindToTheNetwork(t *testing.T) {
	srv := newSetupServer(t)
	w := postSetup(srv, setupForm(t, "reach=lan"))
	mustCode(t, w, http.StatusSeeOther)
	if got := srv.Conf.Current().Server.BindAddress; got != "0.0.0.0:8455" {
		t.Errorf("bind = %q, want 0.0.0.0:8455", got)
	}
}

func TestSetupKeepsLoopbackForThisComputerOnly(t *testing.T) {
	srv := newSetupServer(t)
	w := postSetup(srv, setupForm(t, "reach=local"))
	mustCode(t, w, http.StatusSeeOther)
	if got := srv.Conf.Current().Server.BindAddress; got != "127.0.0.1:8455" {
		t.Errorf("bind = %q", got)
	}
}

func TestSetupLogsTheReachOfAnEnvironmentPinnedBind(t *testing.T) {
	isolateDesktopHome(t)
	srv, _ := newEnvPinnedServer(t, "MONBOORU_SERVER_BIND_ADDRESS", "0.0.0.0:8455", func(file *config.Config) {
		file.Server.BindAddress = "127.0.0.1:8455"
		file.SetupDone = false
	})
	srv.Desktop = true
	isolateDesktopApp(t, srv)

	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	prev := logx.Get()
	logx.Set("info")
	t.Cleanup(func() { logx.Set(prev) })

	w := postSetup(srv, setupForm(t, "menu_entry=on"))
	mustCode(t, w, http.StatusSeeOther)
	wantIn(t, buf.String(), "setup: done, reachable from the network")
}

func TestSetupLeavesTheLoginAlone(t *testing.T) {
	for _, reach := range []string{"local", "lan"} {
		srv := newSetupServer(t)
		if err := srv.WithConfig(func(c *config.Config) error {
			c.Auth.EnablePassword = true
			c.Auth.PasswordHash = "$2a$10$hash"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		postSetup(srv, setupForm(t, "reach="+reach))
		cfg := srv.Conf.Current()
		if !cfg.Auth.EnablePassword || cfg.Auth.PasswordHash != "$2a$10$hash" {
			t.Errorf("reach=%s dropped the password: %+v", reach, cfg.Auth)
		}
	}
}

func TestSetupDropsTheSectionThePlatformCannotFill(t *testing.T) {
	srv := newSetupServer(t)
	w := callLocal(srv.Handler().ServeHTTP, "GET", "/setup", "")
	body := w.Body.String()
	mustIn(t, body, "Where are your images?")
	if got, want := strings.Contains(body, "start_at_login"), srv.DesktopHook().Integration(false).Supported(); got != want {
		t.Errorf("start_at_login rendered = %v, want %v", got, want)
	}
}

func TestSetupIsGoneOnceDone(t *testing.T) {
	srv := newSetupServer(t)
	if err := srv.WithConfig(func(c *config.Config) error { c.SetupDone = true; return nil }); err != nil {
		t.Fatal(err)
	}
	w := callLocal(srv.Handler().ServeHTTP, "GET", "/setup", "")
	wantCode(t, w, http.StatusNotFound)
	w = postSetup(srv, setupForm(t, "reach=lan"))
	wantCode(t, w, http.StatusNotFound)
	if got := srv.Conf.Current().Server.BindAddress; got != "127.0.0.1:8455" {
		t.Errorf("bind = %q, want the address left alone", got)
	}
}

func TestSetupRefusesARemotePeer(t *testing.T) {
	srv := newSetupServer(t)
	r := localRequest("POST", "/setup", setupForm(t, "reach=lan"))
	r.RemoteAddr = "192.168.1.20:54321"
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	wantCode(t, w, http.StatusNotFound)
	if !srv.SetupPending() {
		t.Error("a remote submit must not clear the gate")
	}
	if got := srv.Conf.Current().Server.BindAddress; got != "127.0.0.1:8455" {
		t.Errorf("bind = %q, want the address left alone", got)
	}
}

func TestSetupFormNamesTheDefaultGallery(t *testing.T) {
	isolateDesktopHome(t)
	second := filepath.Join(t.TempDir(), "second")
	mustMkdirAll(t, second, 0o755)
	srv := newTestServerWith(t, false, func(c *config.Config) {
		c.Server.BindAddress = "127.0.0.1:8455"
		c.SetupDone = false
		db, th := c.Paths.DerivePaths("second")
		c.Galleries = append(c.Galleries, config.Gallery{GalleryEntry: gallery.GalleryEntry{Name: "second", GalleryPath: second, DBPath: db, ThumbnailsPath: th}})
		c.DefaultGallery = "second"
	})
	srv.Desktop = true
	w := callLocal(srv.Handler().ServeHTTP, "GET", "/setup", "")
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), `value="`+second+`"`)
}

func TestSetupPageShowsTheThemesHelloDrawingOrNone(t *testing.T) {
	srv := newSetupServer(t)
	for theme, want := range map[string]string{"dark": "/static/mascot-hello.png", "light": "/static/light/mascot-hello.png"} {
		editConfig(srv, func(c *config.Config) { c.Server.Theme = theme })
		body := do(srv, "GET", "/setup").Body.String()
		wantIn(t, body, `<div id="setup-page" class="setup-drawn">`)
		wantIn(t, body, `src="`+want+`"`)
		wantIn(t, body, `<h1>Mon<span class="wordmark-accent">booru</span></h1>`)
	}
	installThemes(t, srv, map[string]string{"plain/theme.css": ":root{--bg:#222}"})
	editConfig(srv, func(c *config.Config) { c.Server.Theme = "plain" })
	body := do(srv, "GET", "/setup").Body.String()
	if strings.Contains(body, `class="mascot"`) {
		t.Error("a setup page under a theme without drawings shows one")
	}
	wantIn(t, body, `<div id="setup-page">`)
}

func TestSetupGateLetsTheWizardLoadAThemesDrawing(t *testing.T) {
	srv := newSetupServer(t)
	installThemes(t, srv, map[string]string{"aurora/theme.css": ":root{}", "aurora/mascot-hello.png": "hello-bytes"})
	editConfig(srv, func(c *config.Config) { c.Server.Theme = "aurora" })
	wantIn(t, do(srv, "GET", "/setup").Body.String(), `src="/theme.mascot/hello"`)
	if rr := do(srv, "GET", "/theme.mascot/hello"); rr.Code != http.StatusOK || rr.Body.String() != "hello-bytes" {
		t.Errorf("/theme.mascot/hello during setup = %d %q", rr.Code, rr.Body.String())
	}
}
