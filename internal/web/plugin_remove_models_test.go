package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/plugins/plugintest"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire/worker"
)

func upscaleOff(t *testing.T, other string) (*Server, []*taggertest.Worker) {
	t.Helper()
	srv := newTestServerWith(t, false, func(c *config.Config) {
		c.Plugins = []plugins.PluginConfig{{Name: "upscale", Contract: 2, Manifest: upscaleManifest}}
		if other != "" {
			c.Plugins = append(c.Plugins, plugins.PluginConfig{Name: "other", Contract: 2, Manifest: other})
		}
	})
	ws := taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "box"}, tagger.WorkerDef{Name: "attic"})
	for _, w := range ws {
		w.AddUpscaler(x4, 4)
	}
	return srv, ws
}

func deleted(w *taggertest.Worker) []string {
	w.Fake().Mu.Lock()
	defer w.Fake().Mu.Unlock()
	return slices.Clone(w.Fake().Deletes)
}

func TestRemoveOffersThePluginsModelsOnTheWorkers(t *testing.T) {
	srv, ws := upscaleOff(t, `{"contract":2,"grants":["infer"],"models":["another-x2"]}`)
	wantIn(t, dialog(t, srv, "upscale", "uninstall"), `name="models" value="1" checked> its models on your workers: realesrgan-x4 on box, attic</label>`)
	body := removeAll(t, srv, "upscale", "settings")
	wantNotIn(t, body, "stays on")
	if d := append(deleted(ws[0]), deleted(ws[1])...); len(d) != 0 {
		t.Errorf("not ticked, and %v went", d)
	}
	wantNotIn(t, dialog(t, srv, "other", "uninstall"), "models on your workers")

	srv, ws = upscaleOff(t, "")
	body = removeAll(t, srv, "upscale", "models", "settings")
	wantNotIn(t, body, "flash-err")
	for _, w := range ws {
		if d := deleted(w); !slices.Equal(d, []string{x4}) {
			t.Errorf("ticked, and the worker removed %v", d)
		}
	}
	if slices.ContainsFunc(tagger.CurrentPool().Workers(), func(v tagger.WorkerView) bool { return len(v.Others) > 0 || len(v.Models) != 1 }) {
		t.Errorf("the pool still lists %+v", tagger.CurrentPool().Workers())
	}
}

func TestRemoveKeepsAModelAnotherPluginIsApprovedToRun(t *testing.T) {
	srv, ws := upscaleOff(t, upscaleManifest)
	wantNotIn(t, dialog(t, srv, "upscale", "uninstall"), "models on your workers")
	removeAll(t, srv, "upscale", "models", "settings")
	if d := append(deleted(ws[0]), deleted(ws[1])...); len(d) != 0 {
		t.Errorf("a model another plugin runs: %v went", d)
	}
}

func TestRemoveKeepsAModelAnInstalledPluginDeclares(t *testing.T) {
	srv, ws := upscaleOff(t, "")
	plugintest.Write(t, srv.PluginsDir(), "again", "contract = 2\ngrants = [\"infer\"]\nmodels = [\"realesrgan-x4\"]\n")
	srv.PluginsChanged()
	wantNotIn(t, dialog(t, srv, "upscale", "uninstall"), "models on your workers")
	removeAll(t, srv, "upscale", "models", "settings")
	if d := append(deleted(ws[0]), deleted(ws[1])...); len(d) != 0 {
		t.Errorf("a model of a plugin not enabled yet: %v went", d)
	}
}

func TestRemoveNeverTakesATagger(t *testing.T) {
	srv, ws := upscaleOff(t, `{"contract":2,"grants":["infer"],"models":["wd"]}`)
	wantNotIn(t, dialog(t, srv, "other", "uninstall"), "models on your workers")
	removeAll(t, srv, "other", "models", "settings")
	if d := deleted(ws[0]); len(d) != 0 {
		t.Errorf("%v went", d)
	}
}

func noTileWait(t *testing.T) {
	was := tileWait
	tileWait = 0
	t.Cleanup(func() { tileWait = was })
}

func TestRemoveSaysWhichModelsStay(t *testing.T) {
	noTileWait(t)
	srv, ws := upscaleOff(t, "")
	ws[0].Fake().Mu.Lock()
	ws[0].Fake().InUse = []string{x4}
	ws[0].Fake().Mu.Unlock()
	ws[1].Cut()
	ws[1].Refresh()
	body := removeAll(t, srv, "upscale", "models", "settings")
	wantIn(t, body, "upscale was removed, but not its models everywhere: realesrgan-x4 stays on box (realesrgan-x4 is in use), realesrgan-x4 stays on attic (attic does not answer).")
	if _, ok := srv.Plugin("upscale"); ok {
		t.Error("the plugin stays")
	}

	srv, ws = upscaleOff(t, "")
	ws[0].Cut()
	wantIn(t, removeAll(t, srv, "upscale", "models", "settings"), "realesrgan-x4 stays on box (box stopped answering).")
	if d := deleted(ws[1]); !slices.Equal(d, []string{x4}) {
		t.Errorf("attic, which answers, removed %v", d)
	}
}

func TestRemoveWaitsForTheTileOfAnUpscaleItEnded(t *testing.T) {
	srv, ws := upscaleOff(t, "")
	up, err := tagger.CurrentPool().TakeUpscaler(x4, tagger.UpscaleAsk{})
	if err != nil {
		t.Fatal(err)
	}
	f := ws[1].Fake()
	f.Mu.Lock()
	f.InUse = []string{x4}
	f.Mu.Unlock()
	time.AfterFunc(300*time.Millisecond, func() {
		up.Release()
		f.Mu.Lock()
		f.InUse = nil
		f.Mu.Unlock()
	})
	wantNotIn(t, removeAll(t, srv, "upscale", "models", "settings"), "stays on")
	for _, w := range ws {
		if d := deleted(w); !slices.Equal(d, []string{x4}) {
			t.Errorf("a worker removed %v", d)
		}
	}
}

func TestAModelAWorkerKeepsStaysListed(t *testing.T) {
	noTileWait(t)
	srv, ws := upscaleOff(t, "")
	ws[0].Fake().Mu.Lock()
	ws[0].Fake().InUse = []string{x4}
	ws[0].Fake().Mu.Unlock()
	removeAll(t, srv, "upscale", "models")
	for _, v := range tagger.CurrentPool().Workers() {
		if v.Name == "box" && !slices.ContainsFunc(v.Others, func(m worker.Model) bool { return m.Name == x4 }) {
			t.Error("the pool forgot the model the worker kept")
		}
	}
}

func through(t *testing.T, name string, h func(worker http.Handler) http.HandlerFunc) {
	t.Helper()
	p := tagger.CurrentPool()
	var defs []tagger.WorkerDef
	for _, v := range p.Workers() {
		def := tagger.WorkerDef{Name: v.Name, URL: v.URL, Token: "tok"}
		if v.Name == name {
			at, err := url.Parse(v.URL)
			if err != nil {
				t.Fatal(err)
			}
			ts := httptest.NewServer(h(httputil.NewSingleHostReverseProxy(at)))
			t.Cleanup(ts.Close)
			def.URL = ts.URL
		}
		defs = append(defs, def)
	}
	p.Set(defs)
	p.Refresh(t.Context())
}

func TestRemoveLeavesAWorkerThatDoesNotAnswer(t *testing.T) {
	was := removeLimit
	removeLimit = 200 * time.Millisecond
	t.Cleanup(func() { removeLimit = was })
	srv, ws := upscaleOff(t, "")
	ws[0].AddUpscaler("other-x4", 4)
	if err := srv.WithConfig(func(c *config.Config) error {
		c.FindPlugin("upscale").Manifest = `{"contract":2,"grants":["infer"],"models":["realesrgan-x4","other-x4"]}`
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	asked := make(chan struct{}, 9)
	release := make(chan struct{})
	through(t, "box", func(next http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				asked <- struct{}{}
				<-release
				return
			}
			next.ServeHTTP(w, r)
		}
	})
	t.Cleanup(func() { close(release) })
	started := time.Now()
	body := removeAll(t, srv, "upscale", "models", "settings")
	wantIn(t, body, "realesrgan-x4 stays on box (box stopped answering), other-x4 stays on box (box stopped answering).")
	if d := deleted(ws[1]); !slices.Equal(d, []string{x4}) || time.Since(started) > 5*time.Second || len(asked) != 1 {
		t.Errorf("attic removed %v, in %s, box asked %d times", d, time.Since(started), len(asked))
	}
}

func TestRemoveGoesOnOnceThePageIsLeft(t *testing.T) {
	srv, ws := upscaleOff(t, "")
	ctx, leave := context.WithCancel(t.Context())
	through(t, "box", func(next http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				leave()
				time.Sleep(50 * time.Millisecond)
			}
			next.ServeHTTP(w, r)
		}
	})
	req := httptest.NewRequestWithContext(ctx, "POST", "/settings/plugins/upscale/uninstall", strings.NewReader("models=1&settings=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", srv.Sessions.CSRFToken("anon"))
	srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
	if d := append(deleted(ws[0]), deleted(ws[1])...); !slices.Equal(d, []string{x4, x4}) {
		t.Errorf("the workers removed %v", d)
	}
	if slices.ContainsFunc(tagger.CurrentPool().Workers(), func(v tagger.WorkerView) bool { return len(v.Others) > 0 }) {
		t.Errorf("the pool still lists %+v", tagger.CurrentPool().Workers())
	}
}
