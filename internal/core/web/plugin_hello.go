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

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/plugin"
)

// pluginAuth admits a current token of the given classes, whatever its
// scopes: these routes are the plugin's own side of the contract.
func (s *Library[C]) PluginAuth(next http.HandlerFunc, classes ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.O.Plugins.CORS(w, r) {
			return
		}
		secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		tok := s.sharedConf().Auth.Tokens.ByHash(apitoken.Hash(secret))
		if !ok || tok == nil {
			httpx.WriteError(w, http.StatusUnauthorized, monwire.CodeUnauthorized, "missing or invalid bearer token")
			return
		}
		if !slices.Contains(classes, tok.Class) {
			httpx.WriteError(w, http.StatusForbidden, "no_plugin", "only the token of a contract 2 plugin opens this")
			return
		}
		next(w, apitoken.WithToken(r, tok))
	}
}

type HelloAnswer struct {
	plugins.Offer
	Settings map[string]any `json:"settings"`
}

var errHelloTaken = errors.New("another hello came first")

const helloProbe = 2 * time.Second

func (s *Library[C]) PluginHello(w http.ResponseWriter, r *http.Request) {
	tok := apitoken.Of(r)
	name := tok.Paired
	var body struct {
		Base      string `json:"base"`
		PeerToken string `json:"peer_token"`
		Version   string `json:"version"`
	}
	if !httpx.DecodeJSON(w, r, &body, 1<<16) {
		return
	}
	base, err := helloBase(body.Base, session.ClientIP(r))
	switch {
	case err != nil:
	case body.PeerToken == "" || len(body.PeerToken) > plugin.MaxValue:
		err = errors.New("peer_token is the secret " + s.App() + " calls the plugin with, and is needed")
	case utf8.RuneCountInString(body.Version) > plugin.MaxVersion:
		err = fmt.Errorf("version is %d characters at most", plugin.MaxVersion)
	}
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, err.Error())
		return
	}
	taken := func() {
		httpx.WriteError(w, http.StatusConflict, "already_running", name+" already answers at the address it gave")
	}
	if tok.PeerURL != "" && s.Peers.Hello(name) {
		ctx, cancel := context.WithTimeout(r.Context(), helloProbe)
		p, _ := s.Plugin(name)
		answers := link.ReachableWith(ctx, tok.PeerURL, p.PeerToken)
		cancel()
		if answers {
			taken()
			return
		}
	}
	var settings map[string]any
	err = s.WithConfig(func(c *C) error {
		t, p := s.Conf.Shared(c).Auth.Tokens.ByID(tok.ID), plugins.Find(*s.pluginsOf(c).PluginBlocks(), name)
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
		httpx.WriteError(w, http.StatusUnauthorized, monwire.CodeUnauthorized, "missing or invalid bearer token")
		return
	case err != nil:
		httpx.WriteError(w, http.StatusInternalServerError, monwire.CodeInternal, "could not save: "+err.Error())
		return
	}
	s.Peers.SaidHello(name)
	s.Peers.SetProbe(name, plugins.Probe{Conn: link.ConnOK, Version: body.Version, CheckedAt: time.Now()})
	logx.Infof("plugin %s: hello from %s", name, base)
	go s.SendSettings(name)
	go s.askStatuses(name)
	go s.checkPlugin(name)
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, HelloAnswer{Offer: plugins.Offered(), Settings: settings})
}

var errNoPluginToken = errors.New("the token was revoked")

// helloBase is where the app calls the plugin back: the loopback address it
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
		return link.CallbackURL(u.String(), source), nil
	}
	return u.String(), nil
}
