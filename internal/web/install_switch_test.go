package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/peer"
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
	links := []string{`id="registry-taggers"`, `id="registry-themes"`, `id="registry-plugins"`}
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
	wantIn(t, w.Body.String(), `href="`+stub.URL+`/rules/share"`)
	wantIn(t, do(srv, "GET", "/settings/tagger/wd-swinv2/config").Body.String(), `href="`+stub.URL+`/rules/share"`)
	srv.cfg.Server.MonloaderURL = ""
	wantNotIn(t, do(srv, "GET", "/settings/tagger/wd-swinv2/config").Body.String(), "Share in monloader")
}
