package web

import (
	"bytes"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/moncore/desktop"
)

func isolateDesktopHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("FLATPAK_ID", "")
}

func isolateDesktopApp(t *testing.T, srv *Server) {
	t.Helper()
	t.Cleanup(func() { _ = srv.DesktopHook().SetAutostart(false) })
}

func newDesktopServer(t *testing.T) *Server {
	t.Helper()
	isolateDesktopHome(t)
	root := t.TempDir()
	srv := newTestServerWith(t, false, func(c *config.Config) {
		c.Server.BindAddress = "127.0.0.1:8455"

		c.Paths.ModelPath = filepath.Join(root, "models")
		c.SetupDone = true
	})
	srv.Desktop = true
	isolateDesktopApp(t, srv)
	srv.LogDir = filepath.Join(root, "logs")
	return srv
}

func localRequest(method, target string, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.RemoteAddr = "127.0.0.1:54321"
	r.Host = "127.0.0.1:8455"
	return r
}

func callLocal(h func(http.ResponseWriter, *http.Request), method, target, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h(w, localRequest(method, target, body))
	return w
}

func serveLocal(srv *Server, r *http.Request) *httptest.ResponseRecorder {
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	return w
}

func callFrame(srv *Server, method, target, body string) *httptest.ResponseRecorder {
	return serveLocal(srv, localRequest(method, target, body))
}

type desktopProbe struct {
	path   string
	method string
	body   string
}

var desktopProbes = []desktopProbe{
	{"/internal/browse?into=x", "GET", ""},
	{"/internal/open-folder", "POST", "kind=config"},
	{"/settings/quit", "POST", ""},
	{"/settings/restart", "POST", ""},
	{"/internal/desktop-power", "GET", ""},
}

func awaitQuit(t *testing.T, srv *Server) {
	t.Helper()
	select {
	case <-srv.QuitRequested():
	case <-time.After(5 * time.Second):
		t.Fatal("QuitRequested never fired")
	}
}

func TestBrowseListsSubdirectoriesOnly(t *testing.T) {
	srv := newDesktopServer(t)
	root := t.TempDir()
	for _, d := range []string{"alpha", "beta", ".hidden"} {
		mustMkdirAll(t, filepath.Join(root, d), 0o755)
	}
	mustWriteFile(t, filepath.Join(root, "a-file.txt"), []byte("x"), 0o644)

	w := callFrame(srv, "GET", "/internal/browse?into=gallery-add-path&path="+url.QueryEscape(root), "")
	mustCode(t, w, http.StatusOK)
	body := w.Body.String()
	for _, want := range []string{"alpha/", "beta/"} {
		wantIn(t, body, want)
	}
	wantNotIn(t, body, "a-file.txt")
	wantNotIn(t, body, ".hidden")
}

func TestBrowseOpensOnTheNearestFolderThatExists(t *testing.T) {
	srv := newDesktopServer(t)
	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "kept"), 0o755)

	w := callFrame(srv, "GET", "/internal/browse?into=gallery-add-path&path="+url.QueryEscape(filepath.Join(root, "gone", "deeper")), "")
	mustCode(t, w, http.StatusOK)
	body := w.Body.String()
	wantIn(t, body, "kept/")
	wantNotIn(t, body, "Cannot read this folder.")
}

func TestBrowseListsASymlinkedFolder(t *testing.T) {
	srv := newDesktopServer(t)
	root := t.TempDir()
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(target, "nothing"), filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(root, "plain.txt"), []byte("x"), 0o644)

	w := callFrame(srv, "GET", "/internal/browse?into=gallery-add-path&path="+url.QueryEscape(root), "")
	body := w.Body.String()
	if !strings.Contains(body, "linked/") {
		t.Error("a symlinked folder is missing from the listing")
	}
	if strings.Contains(body, "dangling/") {
		t.Error("a symlink pointing at nothing was listed as a folder")
	}
	if strings.Contains(body, "plain.txt") {
		t.Error("a file was listed")
	}
}

func TestBrowseSurvivesAnUnreadableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder with no permissions")
	}
	srv := newDesktopServer(t)
	locked := filepath.Join(t.TempDir(), "locked")
	mustMkdirAll(t, locked, 0o755)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	w := callFrame(srv, "GET", "/internal/browse?into=x&path="+url.QueryEscape(locked), "")
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "Cannot read this folder.")
}

func TestBrowseRejectsABadTargetField(t *testing.T) {
	srv := newDesktopServer(t)
	w := callFrame(srv, "GET", "/internal/browse?into="+url.QueryEscape(`" onload="x`), "")
	wantCode(t, w, http.StatusBadRequest)
}

func TestDesktopControlsAreGated(t *testing.T) {
	cases := []struct {
		name    string
		profile bool
		bind    string
		remote  string
	}{
		{"no desktop profile", false, "127.0.0.1:8455", "127.0.0.1:5000"},
		{"remote is not loopback", true, "127.0.0.1:8455", "192.168.1.20:5000"},
		{"remote is not loopback on a network bind", true, "0.0.0.0:8455", "192.168.1.20:5000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServerWith(t, false, func(c *config.Config) { c.Server.BindAddress, c.SetupDone = tc.bind, true })
			srv.Desktop = tc.profile

			for _, probe := range desktopProbes {
				r := localRequest(probe.method, probe.path, probe.body)
				r.RemoteAddr = tc.remote
				if w := serveLocal(srv, r); w.Code != http.StatusNotFound {
					t.Errorf("%s %s: status = %d, want 404", probe.method, probe.path, w.Code)
				}
			}
		})
	}
}

func TestDesktopControlsRefuseAForwardedHop(t *testing.T) {
	srv := newDesktopServer(t)
	for _, header := range []string{"X-Forwarded-For", "Forwarded", "X-Real-IP", "Via"} {
		r := localRequest("GET", "/internal/browse?into=x", "")
		r.Header.Set(header, "192.168.1.20")
		if srv.DesktopLocal(r) {
			t.Errorf("%s: a proxied request passed as the local machine", header)
		}
		if w := serveLocal(srv, r); w.Code != http.StatusNotFound {
			t.Errorf("%s: browse status = %d, want 404", header, w.Code)
		}
	}
}

func TestEveryLocalControlIsRoutedThroughTheGate(t *testing.T) {
	srv := newDesktopServer(t)
	if err := srv.WithConfig(func(c *config.Config) error { c.SetupDone = true; return nil }); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	forwarded := func(probe desktopProbe) {
		t.Helper()
		w := httptest.NewRecorder()
		r := localRequest(probe.method, probe.path, probe.body)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("X-Forwarded-For", "192.168.1.20")
		h.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s: status = %d, want 404", probe.method, probe.path, w.Code)
		}
	}
	for _, probe := range append(desktopProbes, desktopProbe{"/settings/desktop", "POST", "tray=on"}) {
		forwarded(probe)
	}
	if err := srv.WithConfig(func(c *config.Config) error { c.SetupDone = false; return nil }); err != nil {
		t.Fatal(err)
	}
	forwarded(desktopProbe{"/setup", "POST", setupForm(t, "reach=lan")})
	if !srv.SetupPending() {
		t.Error("a forwarded submit cleared the setup gate")
	}
}

func TestDesktopControlsSurviveANetworkBind(t *testing.T) {
	srv := newTestServerWith(t, false, func(c *config.Config) { c.Server.BindAddress = "0.0.0.0:8455" })
	srv.Desktop = true

	w := callFrame(srv, "GET", "/internal/browse?into=x", "")
	wantCode(t, w, http.StatusOK)
	if !srv.DesktopLocal(localRequest("POST", "/settings/restart", "")) {
		t.Error("the restart control is gone on the address the wizard offers")
	}
}

func TestAvailableFoldersDropsWhatIsNotConfigured(t *testing.T) {
	srv := newDesktopServer(t)
	const models = `{"kind":"models"}`
	if body := callFrame(srv, "GET", "/settings", "").Body.String(); !strings.Contains(body, models) {
		t.Fatalf("models missing with a model path set:\n%s", body)
	}
	if err := srv.WithConfig(func(c *config.Config) error { c.Paths.ModelPath = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	if body := callFrame(srv, "GET", "/settings", "").Body.String(); strings.Contains(body, models) {
		t.Error("models still offered with no model path")
	}
}

func TestOpenFolderRefusesAnUnknownKind(t *testing.T) {
	srv := newDesktopServer(t)
	w := callFrame(srv, "POST", "/internal/open-folder", "kind=/etc")
	wantCode(t, w, http.StatusBadRequest)
}

func TestDesktopFolderResolvesEveryKind(t *testing.T) {
	srv := newDesktopServer(t)
	for _, kind := range openFolderKinds {
		dir, ours := srv.desktopFolder(kind)
		if dir == "" {
			t.Errorf("kind %q resolved to an empty path", kind)
		}
		if kind == "gallery" && ours {
			t.Error("the gallery is the operator's; monbooru must not create it")
		}
	}
	if _, ok := srv.desktopFolder("passwd"); ok {
		t.Error("an unknown kind must not resolve")
	}
}

func TestQuitSignalsTheCommand(t *testing.T) {
	srv := newDesktopServer(t)
	w := callFrame(srv, "POST", "/settings/quit", "")
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "has stopped")
	awaitQuit(t, srv)
}

func TestOpenFolderCreatesATaggerSubfolder(t *testing.T) {
	srv := newDesktopServer(t)
	models, ours := srv.desktopFolder("models")
	dir, err := modelFolder(localRequest("POST", "/internal/open-folder", "kind=models&name=wd-swinv2"), "models", models)
	if want := filepath.Join(srv.cfgSnapshot().Paths.ModelPath, "wd-swinv2"); err != nil || dir != want || !ours {
		t.Errorf("folder %q %v, ours %v, want %q", dir, err, ours, want)
	}
}

func TestOpenFolderRefusesATaggerNameThatIsAPath(t *testing.T) {
	for _, name := range []string{"../etc", "a/b", ".."} {
		srv := newDesktopServer(t)
		w := callFrame(srv, "POST", "/internal/open-folder", "kind=models&name="+url.QueryEscape(name))
		if w.Code != http.StatusBadRequest {
			t.Errorf("name %q: status = %d, want 400", name, w.Code)
		}
	}
}

func TestDesktopTestServersLeaveTheRealEntriesAlone(t *testing.T) {
	for _, srv := range []*Server{newDesktopServer(t), newSetupServer(t)} {
		if got := srv.DesktopHook().App; got == "monbooru" {
			t.Errorf("a test server drives the real %q entries", got)
		}
	}
}

func TestTraySwitchFollowsTheBuild(t *testing.T) {
	srv := newDesktopServer(t)
	w := callLocal(srv.settingsHandler, "GET", "/settings", "")
	shown := strings.Contains(w.Body.String(), `name="tray"`)
	if want := desktop.TrayAvailable(); shown != want {
		t.Errorf("tray switch rendered = %v, want %v", shown, want)
	}
	if !srv.TrayEnabled() {
		t.Error("the tray should start on")
	}

	w = callFrame(srv, "POST", "/settings/desktop", "")
	mustCode(t, w, http.StatusOK)
	if got, want := srv.TrayEnabled(), !desktop.TrayAvailable(); got != want {
		t.Errorf("tray after an unticked save = %v, want %v", got, want)
	}
}

func TestADesktopSaveThatFailsAnswersAFlash(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the write bit")
	}
	srv := newDesktopServer(t)
	data := os.Getenv("XDG_DATA_HOME")
	mustMkdirAll(t, data, 0o755)
	if err := os.Chmod(data, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(data, 0o755) })

	w := callFrame(srv, "POST", "/settings/desktop", "menu_entry=on")
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), `<div class="flash flash-err">menu entry: `)
}

func TestRestartAsksForAFreshProcess(t *testing.T) {
	srv := newDesktopServer(t)
	if srv.RestartRequested() {
		t.Fatal("nothing has asked for a restart yet")
	}
	w := callFrame(srv, "POST", "/settings/restart", "")
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "is restarting")
	awaitQuit(t, srv)
	if !srv.RestartRequested() {
		t.Error("the command would stop instead of starting again")
	}
}

func TestJobWarningNamesTheRunningJob(t *testing.T) {
	srv := newDesktopServer(t)
	if got := srv.desktopJobWarning(); got != "" {
		t.Errorf("warning = %q, want none on an idle server", got)
	}
	mustStartJob(t, srv.jobs, models.JobTypeRebuildThumbs)
	if got, want := srv.desktopJobWarning(), "A thumbnail rebuild is running and will not resume."; got != want {
		t.Errorf("warning = %q, want %q", got, want)
	}
	srv.jobs.Complete("")

	mustStartJob(t, srv.jobs, "some-new-job")
	if got, want := srv.desktopJobWarning(), "A job is running and will not resume."; got != want {
		t.Errorf("unmapped warning = %q, want %q", got, want)
	}
	srv.jobs.Complete("")
}

func TestClose_WaitsForTheRunningJob(t *testing.T) {
	srv := newTestServer(t)
	mustStartJob(t, srv.jobs, "test")
	ended := make(chan struct{})
	go func() {
		<-srv.jobs.Context().Done()
		time.Sleep(100 * time.Millisecond)
		srv.jobs.Complete("cancelled")
		close(ended)
	}()
	srv.Close()
	select {
	case <-ended:
	default:
		t.Fatal("Close returned while the job's worker was still running")
	}
}

func TestRunningJobNames_CoverEveryCancellableJob(t *testing.T) {
	for jobType := range cancelTitles {
		if _, ok := runningJobNames[jobType]; !ok {
			t.Errorf("%q has no running-job name", jobType)
		}
	}
}

func TestQuitDoesNotAskForARestart(t *testing.T) {
	srv := newDesktopServer(t)
	callFrame(srv, "POST", "/settings/quit", "")
	awaitQuit(t, srv)
	if srv.RestartRequested() {
		t.Error("a stop asked for a restart")
	}
}

func TestMonloaderWebURLHintNamesTheCompanionPort(t *testing.T) {
	srv := newTestServerWith(t, false, nil)
	if got := srv.monloaderRow().WebURLHint; got != "http://localhost:8456" {
		t.Errorf("hint = %q", got)
	}
	srv.Desktop = true
	if got := srv.monloaderRow().WebURLHint; got != "http://localhost:8456" {
		t.Errorf("desktop hint = %q", got)
	}
}

var hicolorSizes = []int{16, 22, 24, 32, 36, 48, 64, 72, 96, 128, 192, 256, 512}

func TestDesktopHookIconFitsTheIconTheme(t *testing.T) {
	srv := newDesktopServer(t)
	cfg, err := png.DecodeConfig(bytes.NewReader(srv.DesktopHook().Icon))
	if err != nil {
		t.Fatalf("decoding the hook icon: %v", err)
	}
	if cfg.Width != cfg.Height {
		t.Fatalf("icon is %dx%d, want a square", cfg.Width, cfg.Height)
	}
	if !slices.Contains(hicolorSizes, cfg.Width) {
		t.Errorf("icon is %dpx, want one of %v", cfg.Width, hicolorSizes)
	}
}

func TestDesktopHookFilesMonbooruAsAnImageViewer(t *testing.T) {
	if got := newDesktopServer(t).DesktopHook().Categories; got != "Graphics;2DGraphics;RasterGraphics;Viewer;" {
		t.Errorf("menu categories = %q", got)
	}
}

func TestThePowerButtonsWarnOfAJobStartedAfterThePageRendered(t *testing.T) {
	srv := newDesktopServer(t)
	get := func() string { return callFrame(srv, "GET", "/internal/desktop-power", "").Body.String() }
	if body := get(); strings.Contains(body, "data-confirm-danger=") || !strings.Contains(body, `hx-trigger="every 5s [!confirmOpen()]"`) {
		t.Errorf("idle fragment = %q, want a polled one with no warning", body)
	}
	mustStartJob(t, srv.jobs, "rebuild-thumbs")
	defer srv.jobs.Complete("")
	if body := get(); !strings.Contains(body, "will not resume.") {
		t.Errorf("fragment during a job = %q, want its warning", body)
	}
}
