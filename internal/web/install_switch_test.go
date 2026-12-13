package web

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/peer"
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
