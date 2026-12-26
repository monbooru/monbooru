// Package peer writes a pairing to the config and takes it out again, for
// each kind of peer: monloader, a worker, a plugin. It also holds the API
// version this side speaks.
package peer

import (
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/plugin"
)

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
		c.Plugins = append(c.Plugins, plugins.PluginConfig{Name: req.App})
		p = &c.Plugins[len(c.Plugins)-1]
	}
	offered := plugins.KeptOf(req)
	p.Version, p.PeerToken, p.Buttons, p.Paused = req.Version, req.PeerToken, offered.Buttons, false
	p.Contract, p.Manifest = 0, offered.Manifest
	if offered.Manifest != "" {
		p.Contract = plugin.Contract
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
	plugins.Revoke(c, app)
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
