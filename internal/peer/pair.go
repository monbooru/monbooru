// Package peer writes a pairing to the config and takes it out again, for
// each kind of peer: monloader, a worker, a plugin. It also holds the API
// version this side speaks.
package peer

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/plugin"
)

func ValidateOffer(app, version string, buttons []plugin.Button) error {
	if err := config.ValidatePluginName(app); err != nil {
		return err
	}
	if utf8.RuneCountInString(version) > plugin.MaxVersion {
		return fmt.Errorf("version must be at most %d characters", plugin.MaxVersion)
	}
	return plugin.ValidateButtons(buttons)
}

func Repoint(c *config.Config, app, url string) {
	if t := c.Auth.Tokens.Paired(app); t != nil {
		t.PeerURL = url
	}
	if name, ok := WorkerLabel(app); ok {
		if w := FindWorker(c, name); w != nil {
			w.URL = url
		}
	}
}

// Grant stores tok, minted for req, and the peer's own credential.
func Grant(c *config.Config, req link.Offer, tok apitoken.Token) {
	// A re-pair replaces the credentials: the copy that held the old
	// token is gone.
	c.Auth.Tokens = slices.DeleteFunc(c.Auth.Tokens, func(t apitoken.Token) bool { return t.Paired == tok.Paired })
	c.Auth.Tokens = append(c.Auth.Tokens, tok)
	if req.App == monwire.AppMonworker {
		grantWorker(c, req, tok.PeerURL)
		return
	}
	if req.App == monwire.AppMonloader {
		if c.EnvPinned("monloader.api_token") == "" {
			c.Monloader.APIToken = req.PeerToken
		}
		c.Monloader.Paused, c.Monloader.AllowInstall = false, false
		return
	}
	p := c.FindPlugin(req.App)
	if p == nil {
		c.Plugins = append(c.Plugins, config.PluginConfig{Name: req.App})
		p = &c.Plugins[len(c.Plugins)-1]
	}
	p.Version, p.PeerToken, p.Buttons, p.Paused = req.Version, req.PeerToken, req.Buttons, false
	p.Contract, p.Manifest = 0, req.Manifest
	if req.Manifest != "" {
		p.Contract = plugin.Contract
	}
}

func SetPaused(c *config.Config, app string, paused bool) {
	if app == monwire.AppMonloader {
		c.Monloader.Paused = paused
		return
	}
	if p := c.FindPlugin(app); p != nil {
		p.Paused = paused
	}
}

// Keeps the configured api_url so an operator's URL survives an unpair
// and re-pair.
func Revoke(c *config.Config, app string) {
	c.Auth.Tokens = slices.DeleteFunc(c.Auth.Tokens, func(t apitoken.Token) bool { return t.Paired == app })
	if name, ok := WorkerLabel(app); ok {
		c.Workers = slices.DeleteFunc(c.Workers, func(w config.WorkerConfig) bool { return w.Name == name })
		c.DropWorkerRefs(name)
		return
	}
	if app == monwire.AppMonloader {
		if c.EnvPinned("monloader.api_token") == "" {
			c.Monloader.APIToken = ""
		}
		c.Monloader.AllowInstall = false
		return
	}
	if p := c.FindPlugin(app); p != nil {
		p.PeerToken, p.Version, p.Buttons = "", "", nil
	}
	// A block with lines written by hand stays: config.Save re-encodes the
	// whole file. So does an enabled one, whose plugin runs, and a contract
	// 2 one: its tags, data and settings go from its row alone.
	c.Plugins = slices.DeleteFunc(c.Plugins, func(p config.PluginConfig) bool {
		return p.Name == app && p.APIURL == "" && !p.Enabled && p.Contract < 2
	})
}

func OverrideURL(c *config.Config, app string) string {
	if app == monwire.AppMonloader {
		return strings.TrimSpace(c.Monloader.APIURL)
	}
	if p := c.FindPlugin(app); p != nil {
		return strings.TrimSpace(p.APIURL)
	}
	return ""
}
