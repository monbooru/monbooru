package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger"
)

func TestAnInferTheViewerWaitsForPassesTheTagJob(t *testing.T) {
	srv, bearer, w := inferServer(t)
	plugin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"progress":0.1}`)
	}))
	t.Cleanup(plugin.Close)
	setConfig(srv, func(c *config.Config) {
		c.Plugins[0].PeerToken = "sek"
		c.Plugins[0].Manifest = strings.TrimSuffix(upscaleManifest, "}") + `,"slot":[{"id":"copy","slot":"viewer-variant","label":"4x","path":"/copy/{image_id}"}]}`
		c.Auth.Tokens[0].PeerURL = plugin.URL
	})
	seen, other := imageOf(t, srv, "a.png", 12, 7), imageOf(t, srv, "b.png", 9, 5)
	w.Hold(true)
	defer tagger.CurrentPool().Running([][]string{{"wd"}}, nil)()
	upscales := func() int { return len(w.Upscales()) }
	jobOf(t, askInfer(srv, bearer, x4, other))
	job := jobOf(t, askInfer(srv, bearer, x4, seen))
	time.Sleep(300 * time.Millisecond)
	if n := upscales(); n != 0 {
		t.Fatalf("%d upscales under a tag job before anyone looks", n)
	}

	wantCode(t, do(srv, "GET", variantURL(seen)), http.StatusAccepted)

	time.Sleep(time.Second)
	if !srv.peers.Wanted("upscale", "default", seen) {
		t.Error("the mark is gone between two requests of the viewer")
	}
	for deadline := time.Now().Add(5 * time.Second); upscales() == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	if got := w.Upscales(); len(got) != 1 || got[0].Request.Priority != worker.PriorityInteractive {
		t.Fatalf("on the worker: %+v, want the awaited one alone", got)
	}
	w.Finish()
	if at := waitInfer(t, srv, bearer, job); at.Error != "" {
		t.Error(at.Error)
	}

	wantCode(t, sendForm(t, srv, "DELETE", variantURL(seen), url.Values{}), http.StatusNoContent)
	jobOf(t, askInfer(srv, bearer, x4, seen))
	before := upscales()
	time.Sleep(300 * time.Millisecond)
	if n := upscales(); n != before {
		t.Error("once the viewer left, an infer still passes the tag job")
	}
}
