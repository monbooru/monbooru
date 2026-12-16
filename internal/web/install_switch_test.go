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
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
)

func TestTheInstallSwitchIsSetOnTheRowAndGoesWithThePairing(t *testing.T) {
	srv := newTestServer(t)
	if w := postForm(t, srv, "/settings/plugins/monloader/install", url.Values{"allow_install": {"1"}}); w.Code != http.StatusConflict {
		t.Errorf("unpaired: %d, want 409", w.Code)
	}
	pairPeer(srv, "monloader")
	w := postForm(t, srv, "/settings/plugins/monloader/install", url.Values{"allow_install": {"1"}})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), `id="monloader-allow-install" checked`)
	if !srv.cfg.Monloader.AllowInstall {
		t.Fatal("the switch is not saved")
	}
	pairPeer(srv, "monloader")
	if !srv.cfg.Monloader.AllowInstall {
		t.Error("pairing again over a standing pairing cleared the switch")
	}
	if err := srv.withConfig(func(c *config.Config) error {
		peer.Revoke(c, "monloader")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if srv.cfg.Monloader.AllowInstall {
		t.Error("removing the pairing kept the switch")
	}
}

func TestSettingsLinksToMonloadersRegistryOnlyWhenItCanAnswer(t *testing.T) {
	stub := rulesStubAt(t, "v1.16.0", `{"category_kept":true,"sites":[]}`)
	srv := newTestServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"smile"}})
	links := []string{`id="registry-taggers"`, `id="registry-themes"`, `id="registry-plugins"`, `class="tagger-install-registry"`}
	page := do(srv, "GET", "/settings").Body.String()
	for _, l := range append(links, "Put a plugin folder", "To add a theme", "More taggers", `id="tagger-registry"`) {
		wantNotIn(t, page, l)
	}
	pairPeer(srv, "monloader")
	srv.cfg.Monloader.APIURL = stub.URL
	srv.cfg.Monloader.APIToken = "tok"
	srv.cfg.Server.MonloaderURL = stub.URL
	srv.ml.Refresh(context.Background())
	page = do(srv, "GET", "/settings").Body.String()
	for _, l := range links {
		wantIn(t, page, l)
	}
	wantIn(t, page, `href="`+stub.URL+`/registry?view=themes"`)
	srv.cfg.Server.MonloaderURL = ""
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), links[0])
	old := rulesStubAt(t, "v1.15.1", `{"category_kept":true,"sites":[]}`)
	srv.cfg.Monloader.APIURL, srv.cfg.Server.MonloaderURL = old.URL, old.URL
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
	srv.cfg.Monloader.APIURL = stub.URL
	srv.cfg.Monloader.APIToken = "tok"
	srv.cfg.Server.MonloaderURL = stub.URL
	srv.ml.Refresh(context.Background())
	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, `href="`+stub.URL+`/registry?view=taggers"`)
	wantIn(t, page, `id="registry-plugins"`)

	w := postForm(t, srv, "/settings/tagger/wd-swinv2/mapping", url.Values{"rule_source": {"smile"}, "rule_category": {"meta"}})
	wantIn(t, w.Body.String(), `href="`+stub.URL+`/rules/share?from=monbooru"`)
	wantIn(t, do(srv, "GET", "/settings/tagger/wd-swinv2/config").Body.String(), `href="`+stub.URL+`/rules/share?from=monbooru"`)
	srv.cfg.Server.MonloaderURL = ""
	wantNotIn(t, do(srv, "GET", "/settings/tagger/wd-swinv2/config").Body.String(), "Share in monloader")
}

func TestTheInstallDialogsLinkToMonloadersRegistry(t *testing.T) {
	stub := rulesStubAt(t, "v1.16.0", `{"category_kept":true,"sites":[]}`)
	for _, desktop := range []bool{false, true} {
		srv := newTestServer(t)
		if desktop {
			isolateDesktopHome(t)
			srv.desktop = true
			srv.cfg.SetupDone = true
			isolateDesktopApp(t, srv)
		}
		w := taggertest.Use(t, nil)
		w.Fake().Mu.Lock()
		w.Fake().Catalog = []worker.CatalogEntry{{
			Name: "camie-v2", Description: "Anime tagger",
			Files:   []worker.CatalogFile{{URL: "https://example.invalid/camie.onnx", Filename: "camie.onnx"}},
			Command: "curl -L -o 'camie-v2/camie.onnx' 'https://example.invalid/camie.onnx'",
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
			dialog = `id="tagger-get-camie-v2"`
		}
		link := `<a href="` + stub.URL + `/registry?view=taggers" target="_blank" rel="noopener" class="tagger-install-registry">Install it in monloader's Registry ↗</a>`
		body := page()
		wantIn(t, body, dialog)
		wantNotIn(t, body, link)
		pairPeer(srv, "monloader")
		srv.cfg.Monloader.APIURL = stub.URL
		srv.cfg.Monloader.APIToken = "tok"
		srv.cfg.Server.MonloaderURL = stub.URL
		srv.ml.Refresh(context.Background())
		body = page()
		if i := strings.Index(body, dialog); i < 0 || !strings.Contains(body[i:], link) {
			t.Errorf("desktop %v: the Install dialog has no Registry link", desktop)
		}
	}
}

func TestALinkToATaggerNotHereSaysToInstallIt(t *testing.T) {
	stub := rulesStubAt(t, "v1.16.0", `{"category_kept":true,"sites":[]}`)
	srv := newTestServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"smile"}})
	const flash = "No tagger named joytag here. Install it from "
	wantNotIn(t, do(srv, "GET", "/settings?tagger=wd-swinv2&panel=mappings&q=smile").Body.String(), "No tagger named")
	body := do(srv, "GET", "/settings?tagger=joytag&panel=mappings&q=smile").Body.String()
	wantIn(t, body, flash+"monloader's Registry.")
	if i, j := strings.Index(body, `id="flash-tagger"`), strings.Index(body, flash); i < 0 || j < i || strings.Contains(body[i:j], "</div>") {
		t.Error("the flash is not in the Auto-Tagger section's flash slot")
	}
	pairPeer(srv, "monloader")
	srv.cfg.Monloader.APIURL = stub.URL
	srv.cfg.Monloader.APIToken = "tok"
	srv.cfg.Server.MonloaderURL = stub.URL
	srv.ml.Refresh(context.Background())
	body = do(srv, "GET", "/settings?tagger=joytag&panel=mappings&q=smile").Body.String()
	wantIn(t, body, flash+`<a href="`+stub.URL+`/registry?view=taggers" target="_blank" rel="noopener">monloader's Registry ↗</a>.`)
}

func TestTheInstallSwitchWaitsForAMonloaderWithItsRegistry(t *testing.T) {
	srv := newTestServer(t)
	tok := pairPeer(srv, "monloader")
	srv.cfg.Monloader.APIToken = "tok"
	old := rulesStubAt(t, "v1.15.1", `{"category_kept":true,"sites":[]}`)
	srv.cfg.Monloader.APIURL = old.URL
	srv.ml.Refresh(context.Background())
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), `id="monloader-allow-install"`)

	stub := rulesStubAt(t, "v1.16.0", `{"category_kept":true,"sites":[]}`)
	srv.cfg.Monloader.APIURL = stub.URL
	srv.ml.Cache.Store(srv.ml.Probe(context.Background()))
	for i := range srv.cfg.Auth.Tokens {
		if srv.cfg.Auth.Tokens[i].ID == tok.ID {
			srv.cfg.Auth.Tokens[i].PeerURL = "http://192.168.1.20:8456"
		}
	}
	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, `id="monloader-allow-install"`)
	wantIn(t, page, `href="http://192.168.1.20:8456/registry?view=themes"`)
}
