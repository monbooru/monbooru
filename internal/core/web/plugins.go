package web

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/link"
)

func (s *Library[C]) Plugins() []plugins.PluginConfig {
	return slices.Clone(*s.conf().Plugins.PluginBlocks())
}

func (s *Library[C]) Plugin(name string) (plugins.PluginConfig, bool) {
	if p := plugins.Find(*s.conf().Plugins.PluginBlocks(), name); p != nil {
		return *p, true
	}
	return plugins.PluginConfig{}, false
}

func (s *Library[C]) PluginBase(p plugins.PluginConfig) string {
	return s.Peers.Base(s.conf().Plugins, p)
}

// pluginsOf is the plugin host's view of c.
func (s *Library[C]) pluginsOf(c *C) plugins.Conf { return s.O.Sections(c).Plugins }

func (s *Library[C]) PairedWith(app string) bool {
	return s.sharedConf().Auth.Tokens.Paired(app) != nil
}

func (s *Library[C]) CaseTwin(name string) error {
	return plugins.CaseTwin(s.conf().Plugins, name)
}

func (s *Library[C]) PluginCallbackURL() string {
	sv := s.sharedConf().Server
	return plugins.CallbackURL(sv.BindAddress, sv.BaseURL)
}

func (s *Library[C]) pluginAddress(p plugins.PluginConfig) string {
	return plugins.Address(s.conf().Plugins, p)
}

// pluginHost is what the app adds to the plugin pages: the peers it pairs
// beside the plugins, the registry's list, the workers that run models.
type PluginHost[C any] struct {
	Kinds []PeerKind[C]
	// Withdrawn says the registry withdrew the plugin.
	Withdrawn func(name string) bool
	// Infer fills in what the row of a plugin approved to run models says
	// of the workers.
	Infer func(e plugins.Effective, models []string, row *Contract2Row)
	// Models says which of the plugin's models the workers hold, where, and
	// which wait to wake; remove takes them away.
	Models func(e plugins.Effective) (held, asleep string, remove func(ctx context.Context, plugin string) error)
	// Redrawn draws again what shows the plugins beside their rows.
	Redrawn func(w http.ResponseWriter)
	// CORS applies the app's policy to the plugin's own routes, false once
	// it refused the origin.
	CORS func(w http.ResponseWriter, r *http.Request) bool
	// PairHint says what the pairing window approves.
	PairHint string
	// Version is the app's, sent with each relay.
	Version string
}

// A peerKind is a kind of peer the app pairs beside the plugins.
type PeerKind[C any] struct {
	// Owns tells its pairings by the name each is held under.
	Owns func(paired string) bool
	// Row is its line atop the plugins', nil for none.
	Row func() PluginRowView
	// Asks says on its offer what a pairing lets it do beside its scopes.
	Asks string
	// Probe asks it how it is with the plugins, nil when nothing has to.
	Probe func(ctx context.Context)
	// Pause holds or resumes it, nil when it cannot be paused.
	Pause func(c *C, paused bool)
	// Unpair takes one of its pairings out of the settings, its token
	// included; Remove ends one, telling the peer.
	Unpair func(c *C, paired string)
	Remove func(r *http.Request, paired string) (saveErr, notifyErr error)
	// Section is where its offers wait and are decided, "" for the plugins'
	// list; Decided answers there.
	Section string
	Decided func(w http.ResponseWriter, tone, msg string)
	// Revoke is how the pairing window's trace ends one of its pairings,
	// nil for a plugin's way.
	Revoke func(a link.Auto) link.Revoke
}

func (s *Library[C]) kindOf(paired string) *PeerKind[C] {
	for i, k := range s.O.Plugins.Kinds {
		if k.Owns(paired) {
			return &s.O.Plugins.Kinds[i]
		}
	}
	return nil
}

// revokePairing takes the pairing held under name out of c.
func (s *Library[C]) revokePairing(c *C, name string) {
	if k := s.kindOf(name); k != nil {
		k.Unpair(c, name)
		return
	}
	auth := s.Conf.Shared(c).Auth
	auth.Tokens = slices.DeleteFunc(auth.Tokens, func(t apitoken.Token) bool { return t.Paired == name })
	plugins.Revoke(s.pluginsOf(c), name)
}

func (s *Library[C]) RefreshPluginProbes(ctx context.Context) {
	var wg sync.WaitGroup
	for _, k := range s.O.Plugins.Kinds {
		if k.Probe != nil {
			wg.Go(func() { k.Probe(ctx) })
		}
	}
	s.Peers.Refresh(ctx, s.conf().Plugins)
	wg.Wait()
}

func (s *Library[C]) checkPlugin(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), plugins.ProbeTimeout)
	defer cancel()
	if p, ok := s.Plugin(name); ok {
		s.Peers.Check(ctx, s.conf().Plugins, p)
	}
}

func (s *Library[C]) RunPluginProbes() {
	ticker := time.NewTicker(plugins.ProbeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), plugins.ProbeTimeout)
			s.RefreshPluginProbes(ctx)
			cancel()
		case <-s.Done():
			return
		}
	}
}
