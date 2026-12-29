package web

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func variantURL(id int64) string {
	return fmt.Sprintf("/internal/plugins/upscale/variant?slot=copy&gallery=default&ids=%d", id)
}

func variantServer(t *testing.T) (*Server, *fakePlugin, int64) {
	t.Helper()
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "upscale", `{"id":"copy","slot":"viewer-variant","label":"4x","media":"image","path":"/variant/{gallery}/{sha256}"}`)
	return srv, f, id
}

func TestACopyPassesOnItsBytesAndItsTypeAlone(t *testing.T) {
	srv, f, id := variantServer(t)
	f.answer = func(w http.ResponseWriter, _ *http.Request) bool {
		if !srv.Peers.Wanted("upscale", "default", id) {
			t.Error("the image is not marked while its copy is asked for")
		}
		w.Header().Set("Content-Type", "image/png; charset=binary")
		w.Header().Set("Set-Cookie", "monbooru_session=mine")
		w.Header().Set("X-Own", "1")
		_, _ = io.WriteString(w, "png bytes")
		return true
	}
	w := do(srv, "GET", variantURL(id))
	h := w.Header()
	if w.Code != http.StatusOK || w.Body.String() != "png bytes" || h.Get("Content-Type") != "image/png" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Set-Cookie")+h.Get("X-Own") != "" {
		t.Errorf("copy = %d %q %v", w.Code, w.Body.String(), h)
	}
	if call := f.last(t); !strings.HasPrefix(call.Path, "/variant/default/") || len(call.Path) != len("/variant/default/")+64 || call.Auth != "Bearer peer-upscale" {
		t.Errorf("the plugin saw %+v", call)
	}
	if !srv.Peers.Wanted("upscale", "default", id) || srv.Peers.Wanted("upscale", "default", id+1) || srv.Peers.Wanted("quality", "default", id) {
		t.Error("the mark does not stand for this plugin and image until the next request")
	}

	f.answer = nil
	wantCode(t, sendForm(t, srv, "DELETE", variantURL(id), url.Values{}), http.StatusNoContent)
	if call := f.last(t); call.Method != "DELETE" || !strings.HasPrefix(call.Path, "/variant/default/") {
		t.Errorf("on leaving the plugin saw %+v", call)
	}
	if srv.Peers.Wanted("upscale", "default", id) {
		t.Error("the mark outlives the viewer's leaving")
	}
}

func TestACopyThatIsNotOneIsRefused(t *testing.T) {
	srv, f, id := variantServer(t)
	for name, tc := range map[string]struct {
		status           int
		kind, body, want string
		code             int
	}{
		"working":         {http.StatusAccepted, "application/json", `{"progress":0.62}`, `{"progress":0.62}`, http.StatusAccepted},
		"more than done":  {http.StatusAccepted, "application/json", `{"progress":62}`, `{"progress":1}`, http.StatusAccepted},
		"nothing":         {http.StatusNoContent, "", "", "", http.StatusNoContent},
		"a page":          {http.StatusOK, "text/html", "<script>alert(1)</script>", "upscale did not answer with a copy", http.StatusBadGateway},
		"a drawing":       {http.StatusOK, "image/svg+xml", "<svg onload=alert(1)>", "upscale did not answer with a copy", http.StatusBadGateway},
		"a video":         {http.StatusOK, "video/mp4", "x", "upscale did not answer with a copy", http.StatusBadGateway},
		"no type":         {http.StatusOK, "", "<script>", "upscale did not answer with a copy", http.StatusBadGateway},
		"another address": {http.StatusFound, "image/png", "", "upscale did not answer with a copy", http.StatusBadGateway},
	} {
		f.answer = func(w http.ResponseWriter, _ *http.Request) bool {
			w.Header().Set("Content-Type", tc.kind)
			w.Header().Set("Location", "http://127.0.0.1:1/")
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
			return true
		}
		w := do(srv, "GET", variantURL(id))
		if w.Code != tc.code || strings.TrimSpace(w.Body.String()) != tc.want || w.Header().Get("Location") != "" {
			t.Errorf("%s: %d %q %v", name, w.Code, w.Body.String(), w.Header())
		}
	}
}

func TestACopyWithoutALengthIsNotPassedOnCut(t *testing.T) {
	srv, f, id := variantServer(t)
	f.answer = func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		chunk := make([]byte, 1<<20)
		for range 257 {
			if _, err := w.Write(chunk); err != nil {
				break
			}
		}
		return true
	}
	app := httptest.NewServer(srv.Handler())
	defer app.Close()
	resp, err := http.Get(app.URL + variantURL(id))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if n, err := io.Copy(io.Discard, resp.Body); resp.StatusCode != http.StatusOK || err == nil {
		t.Errorf("a copy over 256 MiB = %d, %d bytes and a clean end", resp.StatusCode, n)
	}
}

func TestACopyRefusedInAPluginsOwnWordsSaysThemMasked(t *testing.T) {
	srv, f, id := variantServer(t)
	f.answer = func(w http.ResponseWriter, _ *http.Request) bool {
		http.Error(w, "no worker holds realesrgan-x4 for peer-upscale: install it from monloader's Registry\nsecond line", http.StatusInternalServerError)
		return true
	}
	w := do(srv, "GET", variantURL(id))
	if want := "upscale: no worker holds realesrgan-x4 for ***: install it from monloader's Registry"; w.Code != http.StatusBadGateway || strings.TrimSpace(w.Body.String()) != want {
		t.Errorf("answer = %d %q, want %q", w.Code, w.Body.String(), want)
	}
	if f, _ := srv.Peers.Fault("upscale"); f.Text != "upscale returned 500 Internal Server Error: no worker holds realesrgan-x4 for ***: install it from monloader's Registry" {
		t.Errorf("the row says %+v", f)
	}
}

func TestACopyIsWaitedForFiveSeconds(t *testing.T) {
	srv, f, id := variantServer(t)
	f.answer = func(http.ResponseWriter, *http.Request) bool { time.Sleep(6 * time.Second); return false }
	started := time.Now()
	wantCode(t, do(srv, "GET", variantURL(id)), http.StatusBadGateway)
	if took := time.Since(started); took < 4500*time.Millisecond || took > 5700*time.Millisecond {
		t.Errorf("it waited %s", took)
	}
	if f, _ := srv.Peers.Fault("upscale"); f.Text != "no answer in time" || f.Call != "copy copy" {
		t.Errorf("the row says %+v", f)
	}
}

func TestACopyIsAskedForByItsOwnPageAlone(t *testing.T) {
	srv, f, id := variantServer(t)
	wantCode(t, do(srv, "GET", variantURL(id), [2]string{"Sec-Fetch-Site", "cross-site"}), http.StatusForbidden)
	wantCode(t, do(srv, "GET", strings.Replace(variantURL(id), "default", "other", 1)), http.StatusConflict)
	wantCode(t, do(srv, "GET", strings.Replace(variantURL(id), "slot=copy", "slot=x", 1)), http.StatusNotFound)
	wantCode(t, do(srv, "GET", variantURL(9999)), http.StatusNoContent)
	mustExec(t, srv.Db().Write, `UPDATE images SET file_type = 'mp4' WHERE id = ?`, id)
	wantCode(t, do(srv, "GET", variantURL(id)), http.StatusNoContent)
	if n := len(f.seen()); n != 0 {
		t.Errorf("%d requests reached the plugin", n)
	}
}
