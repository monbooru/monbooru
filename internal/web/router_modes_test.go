package web

import (
	"bytes"
	"image/color"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/shell"
)

var wantWriteRoutes = []string{
	"GET /i/{sha}",
	"POST /internal/gallery/switch",
	"POST /settings/galleries",
	"POST /settings/galleries/{name}/default",
	"POST /settings/galleries/{name}/delete",
	"POST /settings/galleries/{name}/import",
	"POST /settings/galleries/{name}/rename",
	"POST /setup",
}

var wantFreeRoutes = []string{
	"GET /manifest.json",
	"GET /settings/galleries/{name}/export",
	"GET /static/",
	"GET /static/shared/",
	"GET /theme.css",
	"GET /theme.favicon",
	"GET /theme.logo",
	"GET /theme.mascot/{face}",
	"GET /thumbnails/{gallery}/{file}",
	"GET /images/{id}/file",
	"GET /images/{id}/view",
	"GET /images/{id}/page/{n}",
	"GET /images/{id}/page/{n}/thumb",

	"DELETE /settings/auth/tokens/{id}",
	"GET /favicon.ico",
	"GET /health",
	"GET /internal/browse",
	"GET /internal/desktop-power",
	"GET /internal/import-files",
	"GET /login",
	"GET /settings/auth/tokens/{id}/privileges",
	"POST /internal/open-folder",
	"POST /login",
	"POST /logout",
	"GET /settings",
	"GET /settings/tagger/{name}/labels",
	"POST /settings/auth/booru-endpoint",
	"POST /settings/auth/booru-gallery",
	"POST /settings/auth/password",
	"POST /settings/auth/remove-password",
	"POST /settings/auth/tokens",
	"POST /settings/auth/tokens/{id}/privileges",
	"POST /settings/desktop",
	"POST /settings/monloader",
	"POST /settings/quit",
	"POST /settings/restart",
	"POST /settings/schedule",
	"POST /settings/schedule/run",
	"POST /settings/tagger",
	"POST /settings/tagger/jobs",
	"POST /settings/tagger/{name}/config",
	"POST /settings/tagger/{name}/delete",
	"POST /settings/tagger/{name}/disable",
	"POST /settings/tagger/{name}/enable",
	"POST /settings/tagger/{name}/reset",
	"POST /settings/workers/local/enable",
	"POST /settings/workers/add",
	"POST /settings/workers/local/disable",
	"POST /settings/workers/{name}/pause",
	"POST /settings/workers/{name}/resume",
	"POST /settings/workers/{name}/remove",
	"POST /settings/workers/{name}/models/{model}/remove",
	"GET /internal/workers",
	"GET /internal/tagger-stats",
	"GET /api/v1/pair/status",
	"GET /booru/",
	"GET /internal/plugins/pairing",
	"GET /internal/plugins/{name}/panel",
	"GET /internal/plugins/{name}/variant",
	"DELETE /internal/plugins/{name}/variant",
	"POST /api/v1/pair/check",
	"POST /api/v1/pair/remove",
	"GET /api/v1/install",
	"PUT /api/v1/install/manifest",
	"PUT /api/v1/install/themes/{name}",
	"POST /api/v1/install/themes/{name}/remove",
	"PUT /api/v1/install/plugins/{name}",
	"POST /api/v1/install/plugins/{name}/remove",
	"POST /api/v1/install/plugins/{name}/stop",
	"PUT /api/v1/install/workers/{worker}/models/{model}/files/{file}",
	"POST /api/v1/install/workers/{worker}/models/{model}/check",
	"POST /api/v1/install/workers/{worker}/models/{model}/registry",
	"POST /api/v1/install/workers/{worker}/models/{model}/remove",
	"POST /api/v1/pair/request",
	"POST /api/v1/plugin/hello",
	"POST /api/v1/tasks",
	"PATCH /api/v1/tasks/{id}",
	"DELETE /api/v1/tasks/{id}",
	"POST /api/v1/notices",
	"POST /internal/plugin/task/{id}/cancel",
	"GET /api/v1/plugin/settings",
	"POST /api/v1/infer",
	"GET /api/v1/infer/{job}",
	"GET /api/v1/infer/{job}/result",
	"DELETE /api/v1/infer/{job}",
	"GET /settings/plugins/{name}/enable",
	"GET /settings/themes/{name}/{file}",
	"POST /settings/plugins/{name}/workers",
	"GET /settings/plugins/{name}/uninstall",
	"POST /settings/plugins/{name}/restart",
	"POST /settings/plugins/{name}/uninstall",

	"GET " + web.PluginMountPrefix + "{name}/",
	"POST " + web.PluginMountPrefix + "{name}/",
	"DELETE " + web.PluginMountPrefix + "{name}/",
	"GET /images/{id}/ptr-contrib-dialog",
	"GET /images/{id}/ptr-contrib-panel",
	"GET /images/{id}/ptr-pull-dialog",
	"GET /internal/monloader-status",
	"GET /tags/{id}/ptr-contrib-dialog",
	"GET /tags/{id}/ptr-contrib-panel",
	"GET /tags/{id}/rules",
	"GET /tags/{id}/ptr-lookup-preview",
	"GET /tags/{id}/ptr-lookup-search",
	"GET /tags/{id}/ptr-pull-dialog",
	"POST /images/{id}/lookup",
	"POST /images/{id}/ptr-contrib",
	"POST /images/{id}/ptr-pull",
	"POST /images/{id}/replace",
	"POST /images/{id}/sources/fetch",
	"POST /internal/batch-download",
	"POST /internal/monloader/disconnect",
	"POST /internal/monloader/reconnect",
	"POST /internal/plugin/relay",
	"POST /upload",
	"GET /api/v1/",
	"POST /api/v1/",
	"PUT /api/v1/",
	"PATCH /api/v1/",
	"DELETE /api/v1/",
	"OPTIONS /api/v1/",
	"POST /settings/plugins/pair/window",
	"POST /settings/plugins/pair/{id}/approve",
	"POST /settings/plugins/pair/{id}/deny",
	"POST /settings/plugins/theme",
	"POST /settings/plugins/theme/remove",
	"POST /settings/plugins/{name}/pause",
	"POST /settings/plugins/{name}/remove",
	"POST /settings/plugins/{name}/start",
	"POST /settings/plugins/{name}/stop",
	"POST /tags/{id}/ptr-contrib",
}

type routeModes map[string]shell.Mode

func (m routeModes) Read(pattern string, _ http.HandlerFunc)      { m[pattern] = shell.ModeRead }
func (m routeModes) Write(pattern string, _ http.HandlerFunc)     { m[pattern] = shell.ModeWrite }
func (m routeModes) Free(pattern string, _ http.HandlerFunc)      { m[pattern] = shell.ModeFree }
func (m routeModes) Unguarded(pattern string, _ http.HandlerFunc) { m[pattern] = shell.ModeFree }
func (m routeModes) Mount(pattern string, mode shell.Mode, _ *shell.Routes, _ func(http.HandlerFunc) http.HandlerFunc) {
	m[pattern] = mode
}

func registeredModes(srv *Server) routeModes {
	m := routeModes{}
	srv.registerRoutes(m)
	return m
}

func TestRouteModes(t *testing.T) {
	srv := newTestServer(t)

	got := map[shell.Mode][]string{}
	for pattern, mode := range registeredModes(srv) {
		got[mode] = append(got[mode], pattern)
	}
	for _, c := range []struct {
		mode shell.Mode
		name string
		want []string
	}{
		{shell.ModeWrite, "gallery-write", wantWriteRoutes},
		{shell.ModeFree, "gallery-free", wantFreeRoutes},
	} {
		have, want := slices.Sorted(slices.Values(got[c.mode])), slices.Sorted(slices.Values(c.want))
		if !slices.Equal(have, want) {
			t.Errorf("%s routes:\n got %q\nwant %q", c.name, have, want)
		}
	}
	if len(got[shell.ModeRead]) == 0 {
		t.Error("no route registered gallery-read")
	}
}

func TestGalleryFreeRoutesAnswerWhileASwitchWaits(t *testing.T) {
	srv := newTestServer(t)
	csrf := srv.Sessions.CSRFToken("anon")
	for _, tc := range []struct {
		method, path, body string
	}{
		{"GET", "/health", ""},
		{"POST", "/settings/schedule", "time=02:00&mode=at_time"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			srv.Set.RLock()
			locked := make(chan struct{})
			go func() {
				srv.Set.Lock()
				close(locked)
				srv.Set.Unlock()
			}()

			time.Sleep(50 * time.Millisecond)
			answered := make(chan int, 1)
			go func() {
				req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.Header.Set("X-CSRF-Token", csrf)
				w := httptest.NewRecorder()
				srv.Handler().ServeHTTP(w, req)
				answered <- w.Code
			}()
			select {
			case code := <-answered:
				if code != http.StatusOK {
					t.Errorf("%s = %d, want 200", tc.path, code)
				}
			case <-time.After(time.Second):
				t.Errorf("%s waited behind the pending switch", tc.path)
			}
			srv.Set.RUnlock()
			<-locked
		})
	}
}

func TestGalleryExportPinsTheGalleryInsteadOfTheLock(t *testing.T) {
	srv := newMultiGalleryServer(t)
	upload := mustExport(t, srv, "default", "json").String()
	sw := &stalledWriter{header: http.Header{}, started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Handler().ServeHTTP(sw, httptest.NewRequest("GET", "/settings/galleries/stock/export?format=json", nil))
	}()
	select {
	case <-sw.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the export never started streaming")
	}

	if !srv.Set.TryLock() {
		close(sw.release)
		<-done
		t.Fatal("the export holds the gallery lock while it streams")
	}
	srv.Set.Unlock()
	for _, tc := range []struct {
		what string
		call func() error
	}{
		{"remove", func() error { _, err := srv.RemoveGallery("stock", false); return err }},
		{"rename", func() error { return srv.RenameGallery("stock", "other") }},
		{"repoint", func() error { return srv.RepointGallery("stock", t.TempDir()) }},
		{"import over", func() error { return importNow(srv, "stock", "json", strings.NewReader(upload)) }},
	} {
		if err := tc.call(); err == nil || !strings.Contains(err.Error(), "is being exported") {
			t.Errorf("%s mid-export = %v, want the export named", tc.what, err)
		}
	}

	close(sw.release)
	<-done
	if _, err := srv.RemoveGallery("stock", false); err != nil {
		t.Errorf("remove once the export ended: %v", err)
	}
}

func TestWritesFromAPageOfAnotherGalleryAreRefused(t *testing.T) {
	srv := newMultiGalleryServer(t)
	checkedFree := []string{
		"POST /images/{id}/lookup", "POST /images/{id}/ptr-contrib", "POST /images/{id}/ptr-pull", "POST /images/{id}/replace", "POST /images/{id}/sources/fetch",
		"POST /internal/batch-download", "POST /internal/plugin/relay", "POST /tags/{id}/ptr-contrib",
	}
	wildcard := regexp.MustCompile(`\{[^}]*\}`)
	for pattern, mode := range registeredModes(srv) {
		method, path, _ := strings.Cut(pattern, " ")
		if method == http.MethodGet || strings.HasPrefix(path, "/api/") {
			continue
		}
		if mode != shell.ModeRead && !slices.Contains(checkedFree, pattern) {
			continue
		}
		body := url.Values{"url": {"http://example.com/post/1"}}.Encode()
		req := httptest.NewRequest(method, wildcard.ReplaceAllString(path, "1"), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-CSRF-Token", srv.Sessions.CSRFToken("anon"))
		req.Header.Set("X-Monbooru-Gallery", "stock")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusConflict || w.Header().Get("X-Monbooru-Gallery") != "default" {
			t.Errorf("%s from a page of gallery stock: %d %q", pattern, w.Code, w.Body.String())
		}
	}
}

func TestUploadsReadTheirBodyOutsideTheGalleryLock(t *testing.T) {
	srv := newTestServer(t)
	setTokens(srv, []apitoken.Token{{ID: "t", Name: "t", TokenHash: apitoken.Hash("bearer-1"), Scopes: config.AllScopes}})
	for _, tc := range []struct{ path, field string }{{"/upload", "files"}, {"/api/v1/images", "file"}} {
		pr, pw := io.Pipe()
		mw := multipart.NewWriter(pw)
		req := httptest.NewRequest("POST", tc.path, pr)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-CSRF-Token", srv.Sessions.CSRFToken("anon"))
		req.Header.Set("Authorization", "Bearer bearer-1")
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
		}()
		part, err := mw.CreateFormFile(tc.field, "slow.png")
		if err != nil {
			t.Fatal(err)
		}

		if _, err := part.Write([]byte("the first bytes")); err != nil {
			t.Fatal(err)
		}
		if srv.Set.TryLock() {
			srv.Set.Unlock()
		} else {
			t.Errorf("%s holds the gallery lock while its body streams", tc.path)
		}
		_ = mw.Close()
		_ = pw.Close()
		<-done
	}
}

func TestTheAPIReadsAJSONBodyOutsideTheGalleryLock(t *testing.T) {
	srv := newTestServer(t)
	setTokens(srv, []apitoken.Token{{ID: "t", Name: "t", TokenHash: apitoken.Hash("bearer-1"), Scopes: config.AllScopes}})
	id := strconv.FormatInt(seedImage(t, srv, "a.png", 10, 10), 10)
	for _, tc := range []struct{ method, path, start, end string }{
		{"PATCH", "/api/v1/images/" + id, `{"collection":`, `"slow"}`},
		{"POST", "/api/v1/images", `{"path":`, `"none.png"}`},
		{"POST", "/api/v1/tags", `{"name":`, `"slow"}`},
	} {
		pr, pw := io.Pipe()
		req := httptest.NewRequest(tc.method, tc.path, pr)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer bearer-1")
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.Handler().ServeHTTP(w, req)
		}()
		_, _ = pw.Write([]byte(tc.start))
		if srv.Set.TryLock() {
			srv.Set.Unlock()
		} else {
			t.Errorf("%s %s holds the gallery lock while its body streams", tc.method, tc.path)
		}
		_, _ = pw.Write([]byte(tc.end))
		_ = pw.Close()
		<-done
		if tc.path != "/api/v1/images" && w.Code >= 400 {
			t.Errorf("%s %s = %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

func TestUploadsLeaveNoTempFile(t *testing.T) {
	srv := newTestServer(t)
	setTokens(srv, []apitoken.Token{{ID: "t", Name: "t", TokenHash: apitoken.Hash("bearer-1"), Scopes: config.AllScopes}})
	for _, tc := range []struct{ path, field string }{
		{"/upload", "files"}, {"/api/v1/images", "file"}, {"/api/v1/images/1/file", "file"},
		{"/upload?q=%zz", "files"}, {"/api/v1/images?q=%zz", "file"},
	} {
		dir := t.TempDir()
		t.Setenv("TMPDIR", dir)
		t.Setenv("TMP", dir)
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, _ := mw.CreateFormFile(tc.field, "big.png")
		_, _ = part.Write(make([]byte, 33<<20))
		_ = mw.Close()
		req := httptest.NewRequest("POST", tc.path, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-CSRF-Token", srv.Sessions.CSRFToken("anon"))
		req.Header.Set("Authorization", "Bearer bearer-1")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		left, err := os.ReadDir(dir)
		if err != nil || len(left) > 0 {
			t.Errorf("%s: %d, %d temp files left (%v)", tc.path, w.Code, len(left), err)
		}
	}
}

func TestImageBytesStreamWithoutTheGalleryLock(t *testing.T) {
	srv := newTestServer(t)
	setTokens(srv, []apitoken.Token{{ID: "t", Name: "t", TokenHash: apitoken.Hash("bearer-1"), Scopes: config.AllScopes}})
	img := strconv.FormatInt(seedImage(t, srv, "a.png", 10, 10), 10)
	manga := strconv.FormatInt(seedManga(t, srv, "m.cbz", [][]byte{tinyPNG(t, 8, 8, color.RGBA{1, 2, 3, 255})}), 10)
	for _, path := range []string{
		"/images/" + img + "/file",
		"/images/" + img + "/view",
		"/images/" + manga + "/page/1",
		"/images/" + manga + "/page/1/thumb",
		"/api/v1/images/" + img + "/file",
		"/api/v1/images/" + img + "/still",
		"/api/v1/images/" + img + "/thumbnail",
		"/api/v1/images/" + manga + "/page/1",
		"/api/v1/images/" + manga + "/page/1/thumb",
	} {
		sw := &stalledWriter{header: http.Header{}, started: make(chan struct{}), release: make(chan struct{})}
		done := make(chan struct{})
		go func() {
			defer close(done)
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set("Authorization", "Bearer bearer-1")
			srv.Handler().ServeHTTP(sw, req)
		}()
		select {
		case <-sw.started:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s never started streaming", path)
		}
		if srv.Set.TryLock() {
			srv.Set.Unlock()
		} else {
			t.Errorf("%s holds the gallery lock while it streams", path)
		}
		close(sw.release)
		<-done
	}
}

func TestThePolledRoutesLogAtDebug(t *testing.T) {
	for _, p := range []string{"/internal/job/status", "/internal/workers", "/internal/tagger-stats", "/internal/plugins/pairing", "/api/v1/pair/status"} {
		if !isNoisyPath(p) {
			t.Errorf("%s logs at info", p)
		}
	}
	if isNoisyPath("/api/v1/pair/request") {
		t.Error("an offer logs at debug")
	}
}
