package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
	"github.com/monbooru/monbooru/internal/shared/session"
)

// pluginAuth admits a current token of the given classes, whatever its
// scopes: these routes are the plugin's own side of the contract.
func (s *Server) pluginAuth(next http.HandlerFunc, classes ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg := s.cfgSnapshot()
		if !api.CORSOK(w, r, cfg) {
			return
		}
		secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		tok := cfg.Auth.Tokens.ByHash(apitoken.Hash(secret))
		if !ok || tok == nil {
			contract.WriteError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid bearer token")
			return
		}
		if !slices.Contains(classes, tok.Class) {
			contract.WriteError(w, http.StatusForbidden, "no_plugin", "only the token of a contract 2 plugin opens this")
			return
		}
		next(w, plugins.WithToken(r, tok))
	}
}

type helloAnswer struct {
	Contract  int            `json:"contract"`
	Settings  map[string]any `json:"settings"`
	Slots     []string       `json:"slots"`
	Blocks    []string       `json:"blocks"`
	Events    []string       `json:"events"`
	Providers []string       `json:"providers"`
}

var errHelloTaken = errors.New("another hello came first")

const helloProbe = 2 * time.Second

func (s *Server) pluginHello(w http.ResponseWriter, r *http.Request) {
	tok := plugins.TokenOf(r)
	name := tok.Paired
	var body struct {
		Base      string `json:"base"`
		PeerToken string `json:"peer_token"`
		Version   string `json:"version"`
	}
	if !contract.DecodeJSON(w, r, &body, 1<<16) {
		return
	}
	base, err := helloBase(body.Base, session.ClientIP(r))
	switch {
	case err != nil:
	case body.PeerToken == "" || len(body.PeerToken) > plugin.MaxValue:
		err = errors.New("peer_token is the secret monbooru calls the plugin with, and is needed")
	case utf8.RuneCountInString(body.Version) > config.MaxPluginVersion:
		err = fmt.Errorf("version is %d characters at most", config.MaxPluginVersion)
	}
	if err != nil {
		contract.WriteError(w, http.StatusBadRequest, contract.CodeInvalidRequest, err.Error())
		return
	}
	taken := func() {
		contract.WriteError(w, http.StatusConflict, "already_running", name+" already answers at the address it gave")
	}
	if tok.PeerURL != "" && s.peers.Hello(name) {
		ctx, cancel := context.WithTimeout(r.Context(), helloProbe)
		answers := peer.Reachable(ctx, tok.PeerURL)
		cancel()
		if answers {
			taken()
			return
		}
	}
	var settings map[string]any
	err = s.withConfig(func(c *config.Config) error {
		t, p := c.Auth.Tokens.ByID(tok.ID), c.FindPlugin(name)
		if t == nil || p == nil {
			return errNoPluginToken
		}
		if t.PeerURL != tok.PeerURL {
			return errHelloTaken
		}
		t.PeerURL, p.PeerToken = base, body.PeerToken
		if body.Version != "" {
			p.Version = body.Version
		}
		m, _ := p.Approved()
		settings = plugins.Values(m, p.Settings)
		return nil
	})
	switch {
	case errors.Is(err, errHelloTaken):
		taken()
		return
	case errors.Is(err, errNoPluginToken):
		contract.WriteError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid bearer token")
		return
	case err != nil:
		contract.WriteError(w, http.StatusInternalServerError, "internal_error", "could not save: "+err.Error())
		return
	}
	s.peers.SaidHello(name)
	s.peers.SetProbe(name, plugins.Probe{Conn: peer.ConnOK, Version: body.Version, CheckedAt: time.Now()})
	logx.Infof("plugin %s: hello from %s", name, base)
	go s.sendSettings(name)
	w.Header().Set("Cache-Control", "no-store")
	contract.WriteJSON(w, http.StatusOK, helloAnswer{Contract: plugins.Contract, Settings: settings,
		Slots: plugin.Slots(), Blocks: plugins.Blocks, Events: plugin.Events, Providers: plugins.Providers})
}

var errNoPluginToken = errors.New("the token was revoked")

// helloBase is where monbooru calls the plugin back: the loopback address it
// gives, on the one its hello came from. A listener bound to one LAN address
// sees the plugin come from there, where a loopback server does not answer.
func helloBase(base, source string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(base), "/"))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("base is the address the plugin serves on, http://127.0.0.1:PORT")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", errors.New("base must be an address of this machine, http://127.0.0.1:PORT")
	}
	if from := net.ParseIP(source); from != nil && from.IsLoopback() {
		return peer.CallbackURL(u.String(), source), nil
	}
	return u.String(), nil
}
