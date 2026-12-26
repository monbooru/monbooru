package plugins

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire/plugin"
)

// App is what the app hosting the plugins says of itself.
type App struct {
	// Host is the app's plugin vocabulary; its name is one no plugin may
	// take.
	Host plugin.Host
	// Companion tells a pairing held by a peer that is no plugin, by the
	// name it is held under.
	Companion func(paired string) bool
}

var host *App

// Wire hands the host's part to the plugins, once, at start.
func Wire(a App) {
	if host != nil {
		panic("plugins: wired twice")
	}
	if a.Host.Name == "" || a.Companion == nil {
		panic("plugins: the app lacks its vocabulary or its companions")
	}
	host = &a
}

func wired() *App {
	if host == nil {
		panic("plugins: not wired: the app calls plugins.Wire at start")
	}
	return host
}

// Host is the vocabulary the app wired.
func Host() plugin.Host { return wired().Host }

// Conf is what the plugins read and write of the app's settings.
type Conf interface {
	PluginBlocks() *[]PluginConfig
	APITokens() apitoken.List
	// KeepPluginSteps drops the schedule steps of the plugin keep refuses.
	KeepPluginSteps(name string, keep func(slotID string) bool)
}

// PluginConfig never names a program: a plugin the app launches is a
// folder under <configdir>/plugins/ carrying its own manifest.
type PluginConfig struct {
	Name      string `toml:"name"`
	Version   string `toml:"version,omitempty"`
	APIURL    string `toml:"api_url,omitempty"`
	PeerToken string `toml:"peer_token,omitempty"`
	Paused    bool   `toml:"paused,omitempty"`
	// Boot-start switch for a plugin found under the plugins folder.
	Enabled bool `toml:"enabled,omitempty"`
	// Contract and Manifest are what was approved for a contract 2 plugin,
	// the manifest as its JSON; a contract 1 block holds neither.
	Contract int             `toml:"contract,omitzero"`
	Manifest string          `toml:"manifest,omitempty"`
	Buttons  []plugin.Button `toml:"button,omitempty"`
	// Settings is replaced whole, never written into: snapshots share it.
	Settings map[string]any `toml:"settings,omitempty"`
	// Workers keeps its infer calls to these workers, which may then be
	// started on demand; none is any worker but one on demand.
	Workers []string `toml:"workers,omitempty"`
}

// Approved is the approved copy of the manifest. Load drops one that no
// longer reads, so false is a plugin nobody approved yet.
func (p PluginConfig) Approved() (plugin.Manifest, bool) {
	if p.Contract < 2 || p.Manifest == "" {
		return plugin.Manifest{}, false
	}
	m, r := Host().ParseJSON([]byte(p.Manifest))
	return m, r.Err() == nil
}

func ValidatePluginName(name string) error {
	if !pairing.ValidApp(name) {
		return fmt.Errorf("plugin name %q must match [A-Za-z0-9_-]{1,32}", name)
	}
	if slices.Contains([]string{Host().Name, "api", "default"}, strings.ToLower(name)) {
		return fmt.Errorf("plugin name %q is reserved", name)
	}
	return nil
}

// ValidateOffer checks what a plugin's pairing offer says of itself.
func ValidateOffer(app, version string, buttons []plugin.Button) error {
	if err := ValidatePluginName(app); err != nil {
		return err
	}
	if utf8.RuneCountInString(version) > plugin.MaxVersion {
		return fmt.Errorf("version must be at most %d characters", plugin.MaxVersion)
	}
	return Host().ValidateButtons(buttons)
}

func Find(blocks []PluginConfig, name string) *PluginConfig {
	i := slices.IndexFunc(blocks, func(p PluginConfig) bool { return p.Name == name })
	if i < 0 {
		return nil
	}
	return &blocks[i]
}

func find(c Conf, name string) *PluginConfig { return Find(*c.PluginBlocks(), name) }

// DropInvalid takes out the blocks a load cannot keep, and of the others
// what no longer reads.
func DropInvalid(blocks []PluginConfig) []PluginConfig {
	blocks = slices.DeleteFunc(blocks, func(p PluginConfig) bool {
		if err := ValidatePluginName(p.Name); err != nil {
			logx.Warnf("config: dropping a [[plugin]] block: %v", err)
			return true
		}
		return false
	})
	for i := range blocks {
		p := &blocks[i]
		if p.Contract >= 2 {
			p.Buttons = nil
			if _, ok := p.Approved(); !ok {
				if p.Manifest != "" {
					logx.Warnf("config: the approval of plugin %q cannot be read: it has to be approved again", p.Name)
				}
				p.Manifest = ""
			}
			continue
		}
		p.Buttons = slices.DeleteFunc(p.Buttons, func(b plugin.Button) bool {
			if err := Host().ValidateButton(b); err != nil {
				logx.Warnf("config: dropping a button on plugin %q: %v", p.Name, err)
				return true
			}
			return false
		})
	}
	return blocks
}
