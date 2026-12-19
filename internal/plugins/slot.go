package plugins

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// Place is what the page a slot is drawn on is about: the values its paths
// can take, by variable, and the type of its file, "" without one.
type Place struct {
	Values   map[string]string
	FileType string
}

type SlotButton struct {
	// Key names the button to the relay: its index in a contract 1 block,
	// its slot id in a contract 2 manifest.
	Key, Label, Mode, Href string
}

// SlotPanel is a box the page asks the plugin for once it is drawn.
type SlotPanel struct{ ID, Label string }

// Off peers still render their buttons, disabled, with Why saying why.
type SlotPeer struct {
	Name, OffState string
	Buttons        []SlotButton
	Panels         []SlotPanel
}

func (p SlotPeer) Off() bool { return p.OffState != "" }

func (p SlotPeer) Why() string { return p.Name + " is " + p.OffState }

// Slots are the peers that show something in one of the slots, in the order
// of their rows in Settings, with each open button's href through mount.
func (p *Peers) Slots(c *config.Config, at Place, mount func(name string) string, slots ...string) []SlotPeer {
	var out []SlotPeer
	for _, pc := range inRowOrder(c.Plugins) {
		why, shown := p.Standing(c, pc)
		if !shown {
			continue
		}
		sp := SlotPeer{Name: pc.Name, OffState: why}
		if m, ok := pc.Approved(); ok {
			sp.declared(m, at, mount(pc.Name), slots)
		} else {
			sp.offered(pc.Buttons, at, mount(pc.Name), slots)
		}
		if len(sp.Buttons)+len(sp.Panels) > 0 {
			out = append(out, sp)
		}
	}
	return out
}

func (p *SlotPeer) offered(buttons []config.PluginButton, at Place, mount string, slots []string) {
	for i, b := range buttons {
		if !slices.Contains(slots, b.Slot) || at.FileType != "" && !b.AppliesTo(at.FileType) {
			continue
		}
		v := SlotButton{Key: strconv.Itoa(i), Label: b.Label, Mode: b.Mode}
		if b.Mode == config.ModeOpen {
			// Through monbooru's mount, not the paired address: that
			// one is reachable from the server, not the browser.
			v.Href = SubstituteVars(mount+b.Path, at.Values)
		}
		p.Buttons = append(p.Buttons, v)
	}
}

func (p *SlotPeer) declared(m plugin.Manifest, at Place, mount string, slots []string) {
	for _, s := range m.Slots {
		if !slices.Contains(slots, s.Slot) || at.FileType != "" && !s.AppliesTo(models.MediaKind(at.FileType)) {
			continue
		}
		if IsPanel(s.Slot) {
			p.Panels = append(p.Panels, SlotPanel{ID: s.ID, Label: s.Label})
			continue
		}
		v := SlotButton{Key: s.ID, Label: s.Label, Mode: s.Mode}
		if s.Mode == plugin.ModeOpen {
			v.Href = mount + plugin.Substitute(s.Path, at.Values)
		}
		p.Buttons = append(p.Buttons, v)
	}
}

// Declared is one slot of a contract 2 plugin, Why saying why it cannot be
// used now.
type Declared struct {
	Plugin config.PluginConfig
	Slot   plugin.Slot
	Why    string
}

// Declared are the slots of that name the plugins on a page have, in the
// order of Slots.
func (p *Peers) Declared(c *config.Config, slot string) []Declared {
	var out []Declared
	for _, pc := range inRowOrder(c.Plugins) {
		m, _ := pc.Approved()
		for _, s := range m.In(slot) {
			if why, shown := p.Standing(c, pc); shown {
				out = append(out, Declared{Plugin: pc, Slot: s, Why: why})
			}
		}
	}
	return out
}

func IsPanel(slot string) bool {
	return slot == plugin.SlotDetailPanel || slot == plugin.SlotTagPanel || slot == plugin.SlotRelationsPanel
}

// Starting is the standing of a plugin monbooru waits a hello from.
const Starting = "starting"

// Standing says whether a plugin shows on a page, and why what it shows
// there cannot be used now, "" when it can.
func (p *Peers) Standing(c *config.Config, pc config.PluginConfig) (why string, shown bool) {
	if pc.Contract >= 2 {
		t := c.Auth.Tokens.Paired(pc.Name)
		if t == nil {
			return "", false
		}
		if t.Class == apitoken.ClassPlugin && !p.Hello(pc.Name) {
			return Starting, true
		}
	} else if Address(c, pc) == "" {
		// The address, not the base: a paused peer renders inert rather
		// than vanishing, so a pause reads as a pause.
		return "", false
	}
	switch {
	case pc.Paused:
		return "paused", true
	case !p.Usable(pc):
		return "not responding", true
	}
	return "", true
}

// Ready are the plugins whose buttons work now.
func (p *Peers) Ready(c *config.Config) []string {
	var out []string
	for _, pc := range c.Plugins {
		if why, shown := p.Standing(c, pc); shown && why == "" {
			out = append(out, pc.Name)
		}
	}
	return out
}

// inRowOrder puts the plugins monbooru runs first, each part by name.
func inRowOrder(blocks []config.PluginConfig) []config.PluginConfig {
	out := slices.Clone(blocks)
	slices.SortFunc(out, func(a, b config.PluginConfig) int {
		if a.Enabled != b.Enabled {
			return map[bool]int{true: -1, false: 1}[a.Enabled]
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

// Walks config.PluginVars, the list a button's path is validated
// against, so no declared variable reaches the browser unsubstituted.
func SubstituteVars(target string, values map[string]string) string {
	pairs := make([]string, 0, 2*len(config.PluginVars))
	for _, v := range config.PluginVars {
		pairs = append(pairs, v, url.QueryEscape(values[v]))
	}
	return strings.NewReplacer(pairs...).Replace(target)
}
