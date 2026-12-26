package web

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/link"
)

func (s *Server) plugins() []plugins.PluginConfig {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return slices.Clone(s.cfg.Plugins)
}

func (s *Server) plugin(name string) (plugins.PluginConfig, bool) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	if p := s.cfg.FindPlugin(name); p != nil {
		return *p, true
	}
	return plugins.PluginConfig{}, false
}

func (s *Server) pluginBase(p plugins.PluginConfig) string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.peers.Base(s.cfg, p)
}

func (s *Server) pluginCallbackURL() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return plugins.CallbackURL(s.cfg.Server.BindAddress, s.cfg.Server.BaseURL)
}

func (s *Server) pluginAddress(p plugins.PluginConfig) string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return plugins.Address(s.cfg, p)
}

// pluginHost is what the app adds to the plugin pages: the peers it pairs
// beside the plugins, the registry's list, the workers that run models.
type pluginHost struct {
	Kinds []peerKind
	// Withdrawn says the registry withdrew the plugin.
	Withdrawn func(name string) bool
	// Infer fills in what the row of a plugin approved to run models says
	// of the workers.
	Infer func(e plugins.Effective, models []string, row *contract2Row)
	// Models says which of the plugin's models the workers hold, where, and
	// which wait to wake; remove takes them away.
	Models func(e plugins.Effective) (held, asleep string, remove func(ctx context.Context, plugin string) error)
	// Redrawn draws again what shows the plugins beside their rows.
	Redrawn func(w http.ResponseWriter)
	// PairHint says what the pairing window approves.
	PairHint string
}

// A peerKind is a kind of peer the app pairs beside the plugins.
type peerKind struct {
	// Owns tells its pairings by the name each is held under.
	Owns func(paired string) bool
	// Row is its line atop the plugins', nil for none.
	Row func() pluginRowView
	// Probe asks it how it is with the plugins, nil when nothing has to.
	Probe func(ctx context.Context)
	// Pause holds or resumes it, nil when it cannot be paused.
	Pause func(c *config.Config, paused bool)
	// Unpair takes one of its pairings out of the settings, its token
	// included; Remove ends one, telling the peer.
	Unpair func(c *config.Config, paired string)
	Remove func(r *http.Request, paired string) (saveErr, notifyErr error)
	// Section is where its offers wait and are decided, "" for the plugins'
	// list; Decided answers there.
	Section string
	Decided func(w http.ResponseWriter, tone, msg string)
	// Revoke is how the pairing window's trace ends one of its pairings,
	// nil for a plugin's way.
	Revoke func(a link.Auto) link.Revoke
}

func (s *Server) kindOf(paired string) *peerKind {
	for i, k := range s.host.Kinds {
		if k.Owns(paired) {
			return &s.host.Kinds[i]
		}
	}
	return nil
}

// revokePairing takes the pairing held under name out of c.
func (s *Server) revokePairing(c *config.Config, name string) {
	if k := s.kindOf(name); k != nil {
		k.Unpair(c, name)
		return
	}
	c.Auth.Tokens = slices.DeleteFunc(c.Auth.Tokens, func(t apitoken.Token) bool { return t.Paired == name })
	plugins.Revoke(c, name)
}

func (s *Server) refreshPluginProbes(ctx context.Context) {
	var wg sync.WaitGroup
	for _, k := range s.host.Kinds {
		if k.Probe != nil {
			wg.Go(func() { k.Probe(ctx) })
		}
	}
	s.peers.Refresh(ctx, s.cfgSnapshot())
	wg.Wait()
}

func (s *Server) checkPlugin(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), plugins.ProbeTimeout)
	defer cancel()
	if p, ok := s.plugin(name); ok {
		s.peers.Check(ctx, s.cfgSnapshot(), p)
	}
}

func (s *Server) runPluginProbes() {
	ticker := time.NewTicker(plugins.ProbeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), plugins.ProbeTimeout)
			s.refreshPluginProbes(ctx)
			cancel()
		case <-s.Done():
			return
		}
	}
}
