package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire/worker"
	"github.com/monbooru/monwire/worker/workertest"
)

func TestTheInstallSwitchIsSetOnTheRowAndGoesWithThePairing(t *testing.T) {
	srv := newTestServer(t)
	tick := url.Values{"monloader_url": {"http://loader:8456"}, "install_drawn": {"1"}, "allow_install": {"on"}}
	wantIn(t, postForm(t, srv, "/settings/monloader", tick).Body.String(), "monloader is not paired.")
	if srv.Conf.Current().Server.MonloaderURL != "" {
		t.Error("a refused save kept the address")
	}
	pairPeer(srv, "monloader")
	off := func() bool { return srv.Conf.Current().Monloader.InstallsOff }
	if off() {
		t.Fatal("a monloader just paired may not install")
	}
	postForm(t, srv, "/settings/monloader", url.Values{"install_drawn": {"1"}})
	if !off() {
		t.Fatal("the switch does not go off")
	}
	mustCode(t, postForm(t, srv, "/settings/monloader", tick), http.StatusOK)
	if off() {
		t.Fatal("the switch does not come back on")
	}
	postForm(t, srv, "/settings/monloader", url.Values{"install_drawn": {"1"}})
	postForm(t, srv, "/settings/monloader", url.Values{})
	if !off() {
		t.Error("a form that did not draw the switch turned it on")
	}
	if err := srv.WithConfig(func(c *config.Config) error {
		peer.Revoke(c, "monloader")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if off() {
		t.Error("removing the pairing kept the switch off")
	}
}

func TestMonloadersFoldNamesWhatItHoldsAndTheSwitch(t *testing.T) {
	srv := newTestServer(t)
	summary := func() string { return strings.Join(srv.monloaderRow().Summary, " · ") }
	if got := summary(); got != "addresses" {
		t.Errorf("unpaired: %q", got)
	}
	wantIn(t, do(srv, "GET", "/settings").Body.String(), `data-plugin="monloader" id="plugins-monloader"`)
	pairPeer(srv, "monloader")
	if got := summary(); got != "addresses · may read, edit and delete from the library" {
		t.Errorf("paired, no registry: %q", got)
	}
	stub := rulesStubAt(t, "v2.0.0", `{"category_kept":true,"sites":[]}`)
	editConfig(srv, func(c *config.Config) { c.Monloader.APIURL = stub.URL })
	srv.ml.Refresh(context.Background())
	if got := summary(); got != "addresses · may read, edit and delete from the library · installs on" {
		t.Errorf("switch on: %q", got)
	}
	editConfig(srv, func(c *config.Config) { c.Monloader.InstallsOff = true })
	if got := summary(); got != "addresses · may read, edit and delete from the library · installs off" {
		t.Errorf("switch off: %q", got)
	}
}

func TestSettingsLinksToMonloadersRegistryOnlyWhenItCanAnswer(t *testing.T) {
	stub := rulesStubAt(t, "v2.0.0", `{"category_kept":true,"sites":[]}`)
	srv := newTestServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"smile"}})
	links := []string{`id="registry-taggers"`, `id="registry-themes"`, `id="registry-plugins"`, `class="tagger-install-registry"`}
	page := do(srv, "GET", "/settings").Body.String()
	for _, l := range append(links, "Put a plugin folder", "To add a theme", "More taggers", `id="tagger-registry"`) {
		wantNotIn(t, page, l)
	}
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
		c.Server.MonloaderURL = stub.URL
	})
	srv.ml.Refresh(context.Background())
	page = do(srv, "GET", "/settings").Body.String()
	for _, l := range links {
		wantIn(t, page, l)
	}
	wantIn(t, page, `href="`+stub.URL+`/registry?view=themes"`)
	saved := postForm(t, srv, "/settings/monloader", url.Values{"monloader_url": {stub.URL}, "api_url": {stub.URL}, "install_drawn": {"1"}})
	wantIn(t, saved.Header().Get("HX-Trigger"), `"blocks":["themes","tagger","plugins-registry"]`)
	page = do(srv, "GET", "/settings").Body.String()
	for _, l := range links {
		wantNotIn(t, page, l)
	}
	wantIn(t, page, `id="monloader-allow-install"`)
	editConfig(srv, func(c *config.Config) {
		c.Monloader.InstallsOff = false
		c.Server.MonloaderURL = ""
	})
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), links[0])
	old := rulesStubAt(t, "v1.15.1", `{"category_kept":true,"sites":[]}`)
	editConfig(srv, func(c *config.Config) { c.Monloader.APIURL, c.Server.MonloaderURL = old.URL, old.URL })
	srv.ml.Cache.Store(srv.ml.Probe(context.Background()))
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), links[0])
}

func TestSettingsLinksToADevMonloaderThatServesTheSetsRules(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"version":"v1.15.1"}`))
		case "/api/v1/rules/taggers":
			_, _ = w.Write([]byte(`{"rules":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(stub.Close)
	srv := newTestServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"smile"}})
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
		c.Server.MonloaderURL = stub.URL
	})
	srv.ml.Refresh(context.Background())
	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, `href="`+stub.URL+`/registry?view=taggers"`)
	wantIn(t, page, `id="registry-plugins"`)

	w := postForm(t, srv, "/settings/tagger/wd-swinv2/mapping", url.Values{"rule_source": {"smile"}, "rule_category": {"meta"}})
	wantIn(t, w.Body.String(), `href="`+stub.URL+`/rules/share?from=monbooru"`)
	wantIn(t, do(srv, "GET", "/settings/tagger/wd-swinv2/config").Body.String(), `href="`+stub.URL+`/rules/share?from=monbooru"`)
	editConfig(srv, func(c *config.Config) { c.Server.MonloaderURL = "" })
	wantNotIn(t, do(srv, "GET", "/settings/tagger/wd-swinv2/config").Body.String(), "Share in monloader")
}

func TestTheInstallDialogsLinkToMonloadersRegistry(t *testing.T) {
	stub := rulesStubAt(t, "v2.0.0", `{"category_kept":true,"sites":[]}`)
	for _, desktop := range []bool{false, true} {
		srv := newTestServer(t)
		if desktop {
			isolateDesktopHome(t)
			srv.Desktop = true
			editConfig(srv, func(c *config.Config) { c.SetupDone = true })
			isolateDesktopApp(t, srv)
		}
		w := taggertest.Use(t, map[string][]string{"wd-swinv2": {"smile"}})
		w.Fake().Mu.Lock()
		w.Fake().Catalog = []worker.CatalogEntry{{
			Name: "wd-swinv2", Description: "Anime tagger",
			Files:   []worker.CatalogFile{{URL: "https://example.invalid/wd.onnx", Filename: "wd.onnx"}},
			Command: "curl -L -o 'wd-swinv2/wd.onnx' 'https://example.invalid/wd.onnx'",
		}}
		w.Fake().Mu.Unlock()
		w.Refresh()
		page := func() string {
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, localRequest("GET", "/settings", ""))
			return rec.Body.String()
		}
		dialog := `id="tagger-cmd-dialog"`
		if desktop {
			dialog = `id="tagger-get-wd-swinv2"`
		}
		link := `<a href="` + stub.URL + `/registry?view=taggers" target="_blank" rel="noopener" class="tagger-install-registry">Install it in monloader's Registry ↗</a>`
		body := page()
		wantIn(t, body, dialog)
		wantNotIn(t, body, link)
		pairPeer(srv, "monloader")
		editConfig(srv, func(c *config.Config) {
			c.Monloader.APIURL = stub.URL
			c.Monloader.APIToken = "tok"
			c.Server.MonloaderURL = stub.URL
		})
		srv.ml.Refresh(context.Background())
		body = page()
		if i := strings.Index(body, dialog); i < 0 || !strings.Contains(body[i:], link) {
			t.Errorf("desktop %v: the Install dialog has no Registry link", desktop)
		}
	}
}

func TestALinkToATaggerNotHereSaysToInstallIt(t *testing.T) {
	stub := rulesStubAt(t, "v2.0.0", `{"category_kept":true,"sites":[]}`)
	srv := newTestServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"smile"}})
	const flash = "No tagger named joytag here."
	wantNotIn(t, do(srv, "GET", "/settings?tagger=wd-swinv2&panel=mappings&q=smile").Body.String(), "No tagger named")
	body := do(srv, "GET", "/settings?tagger=joytag&panel=mappings&q=smile").Body.String()
	wantIn(t, body, flash+"</div>")
	if i, j := strings.Index(body, `id="action-flash"`), strings.Index(body, flash); i < 0 || j < i || strings.Contains(body[i:j], "</div>") {
		t.Error("the flash is not in the corner")
	}
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
		c.Server.MonloaderURL = stub.URL
	})
	srv.ml.Refresh(context.Background())
	body = do(srv, "GET", "/settings?tagger=joytag&panel=mappings&q=smile").Body.String()
	wantIn(t, body, flash+` Install it in <a href="`+stub.URL+`/registry?view=taggers" target="_blank" rel="noopener">monloader's Registry ↗</a>.`)
}

func TestTheRegistryLinksGoWhileMonloaderIsDown(t *testing.T) {
	stub := rulesStubAt(t, "v2.0.0", `{"category_kept":true,"sites":[]}`)
	srv := newTestServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"smile"}})
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
		c.Server.MonloaderURL = stub.URL
	})
	srv.ml.Refresh(context.Background())
	body := do(srv, "GET", "/settings").Body.String()
	wantIn(t, body, `id="registry-plugins"`)
	wantIn(t, body, "files sent by monloader or through the API")
	stub.Close()
	srv.ml.Cache.Store(srv.ml.Probe(context.Background()))
	body = do(srv, "GET", "/settings").Body.String()
	for _, link := range []string{`id="registry-plugins"`, `id="registry-themes"`, `id="registry-taggers"`, "files sent by monloader"} {
		wantNotIn(t, body, link)
	}
	wantIn(t, body, "files sent through the API")
}

func TestTheInstallSwitchWaitsForAMonloaderWithItsRegistry(t *testing.T) {
	srv := newTestServer(t)
	tok := pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) { c.Monloader.APIToken = "tok" })
	old := rulesStubAt(t, "v1.15.1", `{"category_kept":true,"sites":[]}`)
	editConfig(srv, func(c *config.Config) { c.Monloader.APIURL = old.URL })
	srv.ml.Refresh(context.Background())
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), `id="monloader-allow-install"`)

	stub := rulesStubAt(t, "v2.0.0", `{"category_kept":true,"sites":[]}`)
	editConfig(srv, func(c *config.Config) { c.Monloader.APIURL = stub.URL })
	srv.ml.Cache.Store(srv.ml.Probe(context.Background()))
	for i := range srv.Conf.Current().Auth.Tokens {
		if srv.Conf.Current().Auth.Tokens[i].ID == tok.ID {
			editConfig(srv, func(c *config.Config) { c.Auth.Tokens[i].PeerURL = "http://192.168.1.20:8456" })
		}
	}
	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, `id="monloader-allow-install" checked`)
	wantIn(t, page, `href="http://192.168.1.20:8456/registry?view=themes"`)
}

func taggerOrder(body string) []string {
	_, table, _ := strings.Cut(body, `<table class="tagger-table`)
	table, _, _ = strings.Cut(table, "</table>")
	var names []string
	for _, part := range strings.Split(table, "<strong>")[1:] {
		name, _, _ := strings.Cut(part, "</strong>")
		names = append(names, name)
	}
	return names
}

func TestTheTaggerTableListsTheInstalledOnesAloneWithMonloader(t *testing.T) {
	stub := rulesStubAt(t, "v2.0.0", `{"category_kept":true,"sites":[]}`)
	srv := newTestServer(t)
	f := &workertest.Fake{Token: "tok", Info: worker.Info{Version: "v1.1.0", Provider: "cpu", Slots: 1, ModelsDir: "/models"},
		Models: []worker.Model{{Name: "joytag", Kind: worker.KindTagger, Digest: "a", Ready: true}}}
	for _, name := range []string{"wd-swinv2", "animetimm-eva02", "joytag"} {
		e := worker.CatalogEntry{Name: name, Description: name + " tagger"}
		if name != "joytag" {
			e.Command = "mkdir -p '" + name + "'"
		}
		f.Catalog = append(f.Catalog, e)
	}
	w := httptest.NewServer(f)
	t.Cleanup(w.Close)
	usePool(t, tagger.WorkerDef{Name: "gpu-box", URL: w.URL, Token: "tok"})

	body := do(srv, "GET", "/settings").Body.String()
	if got := taggerOrder(body); strings.Join(got, " ") != "wd-swinv2 animetimm-eva02 joytag" {
		t.Errorf("without monloader the rows are %v", got)
	}
	wantNotIn(t, body, "tagger-rec")
	wantNotIn(t, body, "Get models in monloader")

	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
		c.Server.MonloaderURL = stub.URL
	})
	srv.ml.Refresh(context.Background())
	body = do(srv, "GET", "/settings").Body.String()
	if got := taggerOrder(body); strings.Join(got, " ") != "joytag" {
		t.Errorf("with monloader the rows are %v", got)
	}
	wantIn(t, body, `<a href="`+stub.URL+`/registry?view=taggers" target="_blank" rel="noopener" id="registry-taggers">Get models in monloader's Registry ↗</a>`)
	wantNotIn(t, body, "Get taggers in monloader")
}

func TestATaggerOnTheWorkersLegacyFilesIsMarked(t *testing.T) {
	srv := newTestServer(t)
	f := &workertest.Fake{Token: "tok", Info: worker.Info{Version: "v1.2.0", Provider: "cpu", Slots: 1, ModelsDir: "/models"},
		Models:  []worker.Model{{Name: "joytag", Kind: worker.KindTagger, Digest: "a", Ready: true}, {Name: "wd-swinv2", Kind: worker.KindTagger, Digest: "b", Ready: true}},
		Catalog: []worker.CatalogEntry{{Name: "joytag", Legacy: true}, {Name: "wd-swinv2"}}}
	w := httptest.NewServer(f)
	t.Cleanup(w.Close)
	usePool(t, tagger.WorkerDef{Name: "gpu-box", URL: w.URL, Token: "tok"})
	body := do(srv, "GET", "/settings").Body.String()
	if n := strings.Count(body, `class="status-badge status-warn tagger-legacy"`); n != 1 {
		t.Fatalf("%d legacy marks, want joytag's alone", n)
	}
	_, row, _ := strings.Cut(body, "<strong>joytag</strong>")
	if row, _, _ = strings.Cut(row, "</tr>"); !strings.Contains(row, "tagger-legacy") {
		t.Errorf("the legacy mark is not on joytag's row")
	}
	wantIn(t, body, `title="Runs on monworker's legacy copy of its files, which a later monworker drops. Update it from monloader's Registry."`)
}

func TestATaggerRowReadsEveryWorkersCopy(t *testing.T) {
	srv := newTestServer(t)
	held := func(version string, ready bool, legacy bool, desc string, size int64) *httptest.Server {
		m := worker.Model{Name: "wd-swinv2", Kind: worker.KindTagger, Digest: "b", Ready: ready}
		if !ready {
			m.Reason = "missing tags.csv"
		}
		f := &workertest.Fake{Token: "tok", Info: worker.Info{Version: version, Provider: "cpu", Slots: 1, ModelsDir: "/models"},
			Models:  []worker.Model{m},
			Catalog: []worker.CatalogEntry{{Name: "wd-swinv2", Legacy: legacy, Description: desc, Files: []worker.CatalogFile{{Filename: "model.onnx", Size: size}}}}}
		w := httptest.NewServer(f)
		t.Cleanup(w.Close)
		return w
	}
	row := func() string { return taggerRowHTML(t, do(srv, "GET", "/settings").Body.String(), "wd-swinv2") }

	usePool(t,
		tagger.WorkerDef{Name: "local", URL: held("v1.0.4", true, false, "WD14 SwinV2 (~470 MB)", 0).URL, Token: "tok"},
		tagger.WorkerDef{Name: "gpu-box", URL: held("v1.2.0", true, true, "WD14 SwinV2 tagger", 1024).URL, Token: "tok"})
	r := row()
	wantIn(t, r, `tagger-legacy" title="Runs on monworker's legacy copy of its files, which a later monworker drops. Update it from monloader's Registry.">legacy on gpu-box</span>`)
	wantIn(t, r, "WD14 SwinV2 tagger · ")
	wantIn(t, r, `<td data-label="Workers">local, gpu-box</td>`)

	usePool(t,
		tagger.WorkerDef{Name: "local", URL: held("v1.2.0", true, true, "WD14 SwinV2 tagger", 1024).URL, Token: "tok"},
		tagger.WorkerDef{Name: "proxydev", URL: held("dev", false, false, "WD14 SwinV2, newest", 1024).URL, Token: "tok"})
	r = row()
	wantIn(t, r, ">legacy on local</span>")
	wantIn(t, r, "WD14 SwinV2, newest · ")
	wantIn(t, r, `<td data-label="Workers">local, proxydev <span class="status-badge status-warn" title="missing tags.csv">cannot run</span></td>`)

	usePool(t, tagger.WorkerDef{Name: "local", URL: held("v1.2.0", true, true, "WD14 SwinV2 tagger", 1024).URL, Token: "tok"})
	wantIn(t, row(), ">legacy</span>")
}
