package peer

import (
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/plugin"
)

func pairedConfig(app string) *config.Config {
	tok, _ := apitoken.New(app+" (paired)", config.AllScopes)
	tok.Paired = app
	c := &config.Config{}
	c.Auth.Tokens = []apitoken.Token{tok}
	return c
}

func TestGrantResumesAPausedLink(t *testing.T) {
	c := &config.Config{}
	c.Monloader.Paused = true
	tok, _ := apitoken.New(monwire.AppMonloader+" (paired)", config.AllScopes)
	tok.Paired = monwire.AppMonloader

	Grant(c, link.Offer{Request: pairing.Request{App: monwire.AppMonloader, PeerToken: "peer-secret"}}, tok)
	if c.Monloader.Paused {
		t.Error("a fresh pairing left the monloader link paused")
	}
}

func TestARepairTurnsMonloadersInstallsOff(t *testing.T) {
	c := pairedConfig(monwire.AppMonloader)
	c.Monloader.AllowInstall = true
	tok, _ := apitoken.New(monwire.AppMonloader+" (paired)", config.AllScopes)
	tok.Paired = monwire.AppMonloader

	Grant(c, link.Offer{Request: pairing.Request{App: monwire.AppMonloader, PeerToken: "another-secret"}}, tok)
	if c.Monloader.AllowInstall {
		t.Error("the monloader of a re-pair may install as the one before it did")
	}
}

func TestRevokeKeepsAPIURL(t *testing.T) {
	c := pairedConfig(monwire.AppMonloader)
	c.Monloader.APIURL = "http://10.3.2.10:18081"
	c.Monloader.APIToken = "peer-secret"

	Revoke(c, monwire.AppMonloader)
	if c.Auth.Tokens.Paired(monwire.AppMonloader) != nil || c.Monloader.APIToken != "" {
		t.Error("remove should drop the pairing token and credential")
	}
	if c.Monloader.APIURL != "http://10.3.2.10:18081" {
		t.Errorf("remove dropped the configured api_url: %q", c.Monloader.APIURL)
	}
}

func TestRevokeDropsAPluginsBlock(t *testing.T) {
	c := pairedConfig("monedit")
	c.Plugins = []plugins.PluginConfig{{Name: "monedit", PeerToken: "sek"}}

	Revoke(c, "monedit")
	if c.Auth.Tokens.Paired("monedit") != nil || len(c.Plugins) != 0 {
		t.Errorf("remove left state behind: tokens=%+v plugins=%+v", c.Auth.Tokens, c.Plugins)
	}
}

func TestRevokeKeepsAPluginBlocksOperatorLines(t *testing.T) {
	c := &config.Config{}
	c.Plugins = []plugins.PluginConfig{{
		Name: "monedit", PeerToken: "sek", Version: "0.3.1", Enabled: true,
		Buttons: []plugin.Button{{Slot: plugin.SlotBatchBar, Label: "rotate", Mode: plugin.ModeRelay}},
	}}

	Revoke(c, "monedit")
	p := c.FindPlugin("monedit")
	if p == nil {
		t.Fatal("a block carrying the operator's enable must survive the unpair")
	}
	if p.PeerToken != "" || p.Version != "" || len(p.Buttons) != 0 {
		t.Errorf("paired halves not cleared: %+v", *p)
	}
	if !p.Enabled {
		t.Error("the enable was cleared with the pairing")
	}
}
