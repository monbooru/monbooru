package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire/worker"
	"github.com/monbooru/monwire/worker/workertest"
)

func fakeWorker(t *testing.T, provider, digest string) *httptest.Server {
	t.Helper()
	f := &workertest.Fake{Token: "tok", Info: worker.Info{Version: "v1.0.0", Provider: provider, Slots: 1, ModelsDir: "/models"},
		Models: []worker.Model{{Name: "wd-swinv2", Kind: worker.KindTagger, Digest: digest, Ready: true}}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv
}

func usePool(t *testing.T, defs ...tagger.WorkerDef) {
	t.Helper()
	p := tagger.NewPool("")
	p.Set(defs)
	p.Refresh(context.Background())
	tagger.SetPool(p)
	t.Cleanup(func() { tagger.SetPool(tagger.NewPool("")) })
}

func workerRowHTML(t *testing.T, body, name string) string {
	t.Helper()
	_, row, ok := strings.Cut(body, `data-worker="`+name+`"`)
	if !ok {
		t.Fatalf("no row for %s in:\n%s", name, body)
	}
	row, _, _ = strings.Cut(row, "</tr>")
	return row
}

func TestTheWorkersBlockShowsEachWorkersState(t *testing.T) {
	srv := newTestServer(t)
	gone := fakeWorker(t, "cpu", "a")
	gone.Close()
	usePool(t,
		tagger.WorkerDef{Name: "gpu-box", URL: fakeWorker(t, "cuda", "a").URL, Token: "tok"},
		tagger.WorkerDef{Name: "desktop", URL: fakeWorker(t, "directml", "b").URL, Token: "tok"},
		tagger.WorkerDef{Name: "attic", URL: gone.URL, Token: "tok"},
		tagger.WorkerDef{Name: "spare", URL: gone.URL, Token: "tok", Paused: true},
	)
	_, body := getBody(t, srv, "/internal/workers")

	gpu := workerRowHTML(t, body, "gpu-box")
	for _, want := range []string{"footer-dot-ok", "v1.0.0", "CUDA", ">idle<", "wd-swinv2", "/pause", "/remove"} {
		wantIn(t, gpu, want)
	}
	wantNotIn(t, gpu, "differs")
	wantIn(t, workerRowHTML(t, body, "desktop"), "DirectML")
	wantIn(t, workerRowHTML(t, body, "desktop"), `title="Not the files gpu-box holds under this name">differs`)
	attic := workerRowHTML(t, body, "attic")
	wantIn(t, attic, "footer-dot-down")
	wantIn(t, attic, ">offline since ")
	spare := workerRowHTML(t, body, "spare")
	wantIn(t, spare, ">paused<")
	wantIn(t, spare, "/settings/workers/spare/resume")
	wantNotIn(t, body, "Add a worker")
	wantNotIn(t, body, "prepare_parallel")
}

func TestWorkersHaveTheirSectionBeforeAutoTagger(t *testing.T) {
	srv := newTestServer(t)
	usePool(t, tagger.WorkerDef{Name: "gpu-box", URL: fakeWorker(t, "cuda", "wd-swinv2").URL, Token: "tok"})
	_, page := getBody(t, srv, "/settings")
	order := []string{`<a href="#plugins">`, `<a href="#workers">Workers<span id="settings-worker-count"`, `<a href="#tagger">Models</a>`,
		`<section id="workers"`, `openWorkerAdd()">Add a worker</button>`, `id="tagger-workers"`, `<span class="status-badge status-ok">CUDA</span>`,
		`<section id="tagger"`, `name="prepare_parallel"`, `<table class="tagger-table`}
	at := 0
	for _, want := range order {
		i := strings.Index(page[at:], want)
		if i < 0 {
			t.Fatalf("%q missing or out of order", want)
		}
		at += i
	}
}

func TestTheWorkersBlockFollowsAWorkerThatStartsOrStopsTagging(t *testing.T) {
	srv := newTestServer(t)
	busy := fakeWorker(t, "cuda", "a")
	usePool(t, tagger.WorkerDef{Name: "gpu-box", URL: busy.URL, Token: "tok"})
	f := busy.Config.Handler.(*workertest.Fake)
	for _, state := range []string{"tagging", "idle"} {
		f.Mu.Lock()
		f.Info.Busy = state == "tagging"
		f.Mu.Unlock()
		_, body := getBody(t, srv, "/internal/workers")
		wantIn(t, workerRowHTML(t, body, "gpu-box"), ">"+state+"<")
	}
}

func TestWithNoWorkerOnlyTheWorkersBlockShows(t *testing.T) {
	srv := newTestServer(t)
	_, body := getBody(t, srv, "/settings")
	wantIn(t, body, `<p class="field-hint">No worker.</p>`)
	wantIn(t, body, `<dialog id="worker-add-dialog">`)
	wantNotIn(t, body, "<h4>Taggers</h4>")
	wantNotIn(t, body, "<h4>Local worker</h4>")
}

func TestALocalWorkerTurnedOffOffersToEnable(t *testing.T) {
	path, _ := standIn(t)
	srv := newTestServer(t)
	srv.local = &localWorker{path: path, addr: "127.0.0.1:47002"}
	_, body := getBody(t, srv, "/internal/workers")
	row := workerRowHTML(t, body, "local")
	for _, want := range []string{"footer-dot-paused", "this machine", ">disabled<", "/settings/workers/local/enable"} {
		wantIn(t, row, want)
	}

	w := postForm(t, srv, "/settings/workers/local/enable", url.Values{})
	wantIn(t, w.Body.String(), "Local worker enabled.")
	wantIn(t, w.Header().Get("HX-Trigger"), "settings-changed")
	if !srv.Conf.Current().Tagger.LocalWorker {
		t.Error("enable left local_worker off")
	}
	_ = postForm(t, srv, "/settings/workers/local/disable", url.Values{})
	if srv.Conf.Current().Tagger.LocalWorker {
		t.Error("disable left local_worker on")
	}

	srv, _ = newEnvPinnedServer(t, "MONBOORU_TAGGER_LOCAL_WORKER", "false", func(*config.Config) {})
	srv.local = &localWorker{path: path, addr: "127.0.0.1:47003"}
	_, body = getBody(t, srv, "/internal/workers")
	wantIn(t, workerRowHTML(t, body, "local"), "Set by MONBOORU_TAGGER_LOCAL_WORKER")
}

func TestALocalWorkerOnWithNoMonworkerSaysSo(t *testing.T) {
	srv := newTestServerWith(t, false, func(c *config.Config) { c.Tagger.LocalWorker = true })
	srv.local = &localWorker{}
	_, body := getBody(t, srv, "/internal/workers")
	row := workerRowHTML(t, body, "local")
	for _, want := range []string{"footer-dot-down", ">not found<", "No monworker beside monbooru or on PATH.", "/settings/workers/local/disable"} {
		wantIn(t, row, want)
	}
	_, page := getBody(t, srv, "/settings")
	wantIn(t, page, "No worker to tag with.")
	wantNotIn(t, page, "<h4>Taggers</h4>")
}

func TestAWorkersRequestWaitsInTheWorkersBlock(t *testing.T) {
	p := healthPeer(t)
	srv := newTestServer(t)
	id := workerOffer(t, srv, p, "gpu-box")

	_, body := getBody(t, srv, "/settings")
	wantIn(t, body, `href="/settings#workers"`)
	wantIn(t, body, "gpu-box wants to pair")
	wantIn(t, body, `<span id="settings-pair-count" class="nav-count"></span>`)
	wantIn(t, body, `<span id="settings-worker-count" class="nav-count"> (1)</span>`)
	_, workers := getBody(t, srv, "/internal/workers")
	wantIn(t, workers, "A worker wants to pair.")
	wantIn(t, workers, `<span id="settings-worker-count" class="nav-count" hx-swap-oob="true"> (1)</span>`)
	wantIn(t, workers, "/settings/plugins/pair/"+id+"/approve")
	_, panel := getBody(t, srv, "/internal/plugins/pairing")
	wantNotIn(t, panel, id)

	other := workerOffer(t, srv, p, "laptop")
	_, workers = getBody(t, srv, "/internal/workers")
	wantIn(t, workers, "2 workers want to pair.")
	mustCode(t, postForm(t, srv, "/settings/plugins/pair/"+other+"/deny", url.Values{}), http.StatusOK)

	w := postForm(t, srv, "/settings/plugins/pair/"+id+"/deny", url.Values{})
	wantIn(t, w.Body.String(), `id="tagger-workers"`)
	wantNotIn(t, w.Body.String(), "A worker wants to pair.")
}

func TestALocalNamedWorkerIsRefused(t *testing.T) {
	srv := newTestServer(t)
	req := httptest.NewRequest("POST", "/api/v1/pair/request", strings.NewReader(`{"app":"monworker","label":"local","url":"http://localhost:8457","peer_token":"sek"}`))
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("a worker named local: %d %s", rr.Code, rr.Body)
	}
}

func TestRemovingAWorkerTellsItAndForgetsIt(t *testing.T) {
	var told string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/pair/remove" {
			told = r.Header.Get("Authorization")
		}
	}))
	t.Cleanup(remote.Close)
	srv := newTestServerWith(t, false, func(c *config.Config) {
		c.Workers = []config.WorkerConfig{{Name: "gpu-box", URL: remote.URL, Token: "its-token"}}
	})

	mustCode(t, postForm(t, srv, "/settings/workers/gpu-box/pause", url.Values{}), http.StatusOK)
	if w := peer.FindWorker(srv.Conf.Current(), "gpu-box"); w == nil || !w.Paused {
		t.Fatalf("after pause: %+v", w)
	}
	mustCode(t, postForm(t, srv, "/settings/workers/gpu-box/resume", url.Values{}), http.StatusOK)
	if w := peer.FindWorker(srv.Conf.Current(), "gpu-box"); w == nil || w.Paused {
		t.Fatalf("after resume: %+v", w)
	}

	w := postForm(t, srv, "/settings/workers/gpu-box/remove", url.Values{})
	if told != "Bearer its-token" {
		t.Errorf("the worker was told with %q", told)
	}
	if len(srv.Conf.Current().Workers) != 0 {
		t.Errorf("workers after remove = %+v", srv.Conf.Current().Workers)
	}
	wantNotIn(t, w.Body.String(), "could not reach")
}

func TestTheInstallDialogNamesEachWorkersFolder(t *testing.T) {
	srv := newTestServer(t)
	usePool(t,
		tagger.WorkerDef{Name: "gpu-box", URL: fakeWorker(t, "cuda", "a").URL, Token: "tok"},
		tagger.WorkerDef{Name: "desktop", URL: fakeWorker(t, "cpu", "a").URL, Token: "tok"},
	)
	targets := srv.installTargets(srv.Conf.Current(), srv.workersView())
	if len(targets) != 2 || targets[0] != (installTarget{Name: "gpu-box", Dir: "/models"}) {
		t.Errorf("targets = %+v", targets)
	}
	_, body := getBody(t, srv, "/settings")
	wantIn(t, body, `<tr data-worker="desktop"><td><strong>desktop</strong></td><td><code>/models</code></td></tr>`)
	wantIn(t, body, "By hand, in the worker's models folder:")
	wantNotIn(t, body, "tagger-cmd-worker")
}

func TestATaggerOnOneOfTwoWorkersCanStillBeAddedToTheOther(t *testing.T) {
	srv := newTestServer(t)
	entry := worker.CatalogEntry{Name: "wd-swinv2", Description: "Anime tagger", Files: []worker.CatalogFile{{URL: "https://example.com/model.onnx", Filename: "model.onnx", Size: 10}}}
	serve := func(holds bool) string {
		f := &workertest.Fake{Token: "tok", Info: worker.Info{Version: "v1.1.0", Provider: "cpu", Slots: 1, ModelsDir: "/models"}}
		e := entry
		if holds {
			f.Models = []worker.Model{{Name: "wd-swinv2", Kind: worker.KindTagger, Digest: "a", Ready: true}}
		} else {
			e.Command = "mkdir -p 'wd-swinv2'"
		}
		f.Catalog = []worker.CatalogEntry{e}
		w := httptest.NewServer(f)
		t.Cleanup(w.Close)
		return w.URL
	}
	usePool(t,
		tagger.WorkerDef{Name: "gpu-box", URL: serve(true), Token: "tok"},
		tagger.WorkerDef{Name: "desktop", URL: serve(false), Token: "tok"},
	)
	_, body := getBody(t, srv, "/settings")
	row := taggerRowHTML(t, body, "wd-swinv2")
	wantIn(t, row, ">enabled<")
	wantIn(t, row, `data-lacking="desktop"`)
	wantIn(t, row, `data-host-cmd="mkdir -p &#39;wd-swinv2&#39;">Add to a worker</button>`)

	usePool(t,
		tagger.WorkerDef{Name: "gpu-box", URL: serve(true), Token: "tok"},
		tagger.WorkerDef{Name: "desktop", URL: serve(true), Token: "tok"},
	)
	_, body = getBody(t, srv, "/settings")
	wantNotIn(t, taggerRowHTML(t, body, "wd-swinv2"), "btn-tagger-cmd")
}

func TestOnlyAFolderOnThisMachineOffersDelete(t *testing.T) {
	srv, modelPath := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", ConfidenceThreshold: 0.35})
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"1girl"}})
	_, body := getBody(t, srv, "/settings")
	wantIn(t, body, "/settings/tagger/wd-swinv2/enable")
	wantNotIn(t, body, "/settings/tagger/wd-swinv2/delete")

	mustMkdirAll(t, filepath.Join(modelPath, "wd-swinv2"), 0o755)
	_, body = getBody(t, srv, "/settings")
	wantIn(t, body, "/settings/tagger/wd-swinv2/delete")
}

func TestTheStatsBlockOfTheTaggerPollsOnItsOwn(t *testing.T) {
	srv := newTestServer(t)
	_, page := getBody(t, srv, "/settings")
	_, block := getBody(t, srv, "/internal/tagger-stats")
	for _, body := range []string{page, block} {
		wantIn(t, body, `id="tagger-stats"`)
		wantIn(t, body, `hx-get="/internal/tagger-stats" hx-trigger="every 5s"`)
		wantIn(t, body, "<h4>Workers</h4>")
	}
	wantNotIn(t, block, "<h4>Database size per gallery</h4>")
}

func TestTheStatsBlockListsEveryWorker(t *testing.T) {
	srv := newTestServer(t)
	_, body := getBody(t, srv, "/internal/tagger-stats")
	wantIn(t, body, "<th>Status</th><td>no worker</td>")

	busy := fakeWorker(t, "cuda", "a")
	gone := fakeWorker(t, "cpu", "a")
	gone.Close()
	usePool(t,
		tagger.WorkerDef{Name: "gpu-box", URL: busy.URL, Token: "tok"},
		tagger.WorkerDef{Name: "laptop", URL: fakeWorker(t, "cpu", "a").URL, Token: "tok"},
		tagger.WorkerDef{Name: "attic", URL: gone.URL, Token: "tok"},
	)
	f := busy.Config.Handler.(*workertest.Fake)
	f.Mu.Lock()
	f.Info.Loaded, f.Info.Busy = []string{"wd-swinv2"}, true
	f.Mu.Unlock()
	_, body = getBody(t, srv, "/internal/tagger-stats")
	compact := strings.Join(strings.Fields(body), "")
	for _, want := range []string{
		`<th>gpu-box</th><td>tagging</td></tr><tr><thclass="stats-d1">Mode</th>`,
		`<th>laptop</th><td>idle</td>`,
		`<thclass="stats-d1">Mode</th><td>CUDA</td></tr><tr><thclass="stats-d1">Models</th><td>wd-swinv2</td>`,
		`<thclass="stats-d1">Models</th><td>notloaded</td>`,
		`<th>attic</th><td>offlinesince`,
	} {
		wantIn(t, compact, want)
	}
	_, attic, _ := strings.Cut(compact, "<th>attic</th>")
	wantNotIn(t, attic, "Mode")
	wantNotIn(t, compact, "WorkerPID")
}

func TestTheWorkersHintGivesMonbooruAddressAndWarnsOnLoopback(t *testing.T) {
	srv := newTestServerWith(t, false, func(c *config.Config) {
		c.Server.BaseURL, c.Server.BindAddress = "http://192.168.1.5:8455", "127.0.0.1:8455"
	})
	body := hintAt(srv, "192.168.1.5:8455")
	wantIn(t, body, `<code id="worker-add-pair-cmd">MONWORKER_MONBOORU_URL=http://192.168.1.5:8455 monworker</code>`)
	wantIn(t, body, `<p class="flash flash-warn">monbooru listens on 127.0.0.1:8455 only.</p>`)

	srv = newTestServerWith(t, false, func(c *config.Config) {
		c.Server.BaseURL, c.Server.BindAddress = "http://localhost:8455", "0.0.0.0:8455"
	})
	body = hintAt(srv, "localhost:8455")
	wantIn(t, body, `MONWORKER_MONBOORU_URL=&lt;monbooru&#39;s address on your network&gt; monworker</code>`)
	wantNotIn(t, body, "listens on")
}

func hintAt(srv *Server, host string) string {
	req := httptest.NewRequest("GET", "/settings", nil)
	req.Host = host
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr.Body.String()
}

func TestTheLocalWorkerStandingBySaysWhy(t *testing.T) {
	srv := newTestServer(t)
	usePool(t,
		tagger.WorkerDef{Name: tagger.LocalWorker, Local: true, URL: fakeWorker(t, "cpu", "a").URL, Token: "tok"},
		tagger.WorkerDef{Name: "gpu-box", URL: fakeWorker(t, "cuda", "a").URL, Token: "tok"})
	_, body := getBody(t, srv, "/internal/workers")
	wantIn(t, workerRowHTML(t, body, "local"), `title="Takes calls only when no paired worker can">standby<`)
}

func taggerRowHTML(t *testing.T, body, name string) string {
	t.Helper()
	_, table, _ := strings.Cut(body, `<table class="tagger-table`)
	_, row, ok := strings.Cut(table, "<strong>"+name+"</strong>")
	if !ok {
		t.Fatalf("no tagger row for %s", name)
	}
	row, _, _ = strings.Cut(row, "</tr>")
	return row
}

func TestTheTaggersTableNamesTheWorkersThatHoldEach(t *testing.T) {
	srv := newTestServer(t)
	usePool(t,
		tagger.WorkerDef{Name: "gpu-box", URL: fakeWorker(t, "cuda", "a").URL, Token: "tok"},
		tagger.WorkerDef{Name: "desktop", URL: fakeWorker(t, "cpu", "a").URL, Token: "tok"},
		tagger.WorkerDef{Name: "nas", URL: fakeWorker(t, "cpu", "a").URL, Token: "tok"},
	)
	_, body := getBody(t, srv, "/settings")
	wantIn(t, body, "<th>Status</th><th>Workers</th><th>Configuration</th>")
	wantIn(t, taggerRowHTML(t, body, "wd-swinv2"), `<td data-label="Workers">gpu-box, desktop,<br>nas</td>`)
}

func TestTheProvidersTheLocalWorkerCannotLoadAreGreyed(t *testing.T) {
	srv := newTestServerWith(t, false, func(c *config.Config) { c.Tagger.ExecutionProvider = "cuda" })
	srv.local = &localWorker{env: []string{"MONWORKER_PROVIDER=cuda"}}
	f := &workertest.Fake{Token: "tok", Info: worker.Info{Version: "v1.1.0", Provider: "cuda", Slots: 1}}
	local := httptest.NewServer(f)
	t.Cleanup(local.Close)
	usePool(t, tagger.WorkerDef{Name: tagger.LocalWorker, URL: local.URL, Token: "tok", Local: true})
	radio := func(body, name string) string {
		i := strings.Index(body, `name="execution_provider" value="`+name+`"`)
		if i < 0 {
			t.Fatalf("no %s radio", name)
		}
		return body[strings.LastIndex(body[:i], "<label") : i+strings.Index(body[i:], "</label>")]
	}
	_, body := getBody(t, srv, "/settings")
	wantIn(t, body, "<h4>Local worker</h4>")
	wantNotIn(t, body, "provider-off")

	f.Mu.Lock()
	f.Info.ProvidersOff = map[string]string{"coreml": "CoreML runs on macOS only", "cuda": "needs libonnxruntime_providers_cuda.so beside libonnxruntime.so"}
	f.Mu.Unlock()
	tagger.CurrentPool().Refresh(context.Background())
	_, body = getBody(t, srv, "/settings")
	coreml := radio(body, "coreml")
	wantIn(t, coreml, `class="provider-off" title="CoreML runs on macOS only"`)
	wantIn(t, coreml, " disabled>")
	cuda := radio(body, "cuda")
	wantIn(t, cuda, `class="provider-off" title="needs libonnxruntime_providers_cuda.so beside libonnxruntime.so"`)
	wantNotIn(t, cuda, "disabled")
	wantIn(t, cuda, "checked")
	wantIn(t, body, `<p class="flash flash-warn">The local worker cannot load CUDA: needs libonnxruntime_providers_cuda.so beside libonnxruntime.so.</p>`)
	wantNotIn(t, radio(body, "webgpu"), "disabled")
}
