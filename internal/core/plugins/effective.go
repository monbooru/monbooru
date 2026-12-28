package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/plugin"
)

// The launch line stays off PluginConfig and out of the settings file, so a
// web-writable exec line cannot exist.
type Effective struct {
	PluginConfig
	Launch    Launch
	Installed bool
	Refused   string
	// Dir is the plugin's folder, "" without one, and Folder the contract its
	// plugin.toml names, 0 when that could not be read.
	Dir    string
	Folder int
}

// Seeds nothing: an example here would be executable code.
func EnsureDir(dir string) {
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logx.Warnf("plugins: could not create %s: %v", dir, err)
	}
}

// ReserveName refuses the names a folder cannot take. A block that already
// has one is kept: only discovery and Enable ask.
func ReserveName(name string) (string, bool) {
	lower := strings.ToLower(name)
	if lower == monwire.AppMonloader {
		return "the name belongs to the companion", true
	}
	if err := ValidatePluginName(name); err != nil {
		return err.Error(), true
	}
	if Host().ReservedName(lower) {
		return fmt.Sprintf("plugin name %q is one of %s's own tag sources", name, Host().Name), true
	}
	return "", false
}

// oneCase keeps one folder of those whose names differ by case alone: the one
// that has a block, else the first. A search reads their tag sources as one.
func oneCase(found []Launch, blocks map[string]int) ([]Launch, []Refusal) {
	first := map[string]string{}
	for _, l := range found {
		lower := strings.ToLower(l.Name)
		_, held := blocks[l.Name]
		if _, ok := first[lower]; !ok || held {
			first[lower] = l.Name
		}
	}
	var refused []Refusal
	kept := slices.DeleteFunc(found, func(l Launch) bool {
		other := first[strings.ToLower(l.Name)]
		if other == l.Name {
			return false
		}
		refused = append(refused, Refusal{Name: l.Name, Reason: "its name is " + other + "'s but for the case", Contract: l.Manifest.Contract})
		return true
	})
	return kept, refused
}

// CaseTwin is the error of a name another block or pairing has but for the
// case.
func CaseTwin(c Conf, name string) error {
	var held []string
	for _, p := range *c.PluginBlocks() {
		held = append(held, p.Name)
	}
	for _, t := range c.APITokens() {
		held = append(held, t.Paired)
	}
	for _, other := range held {
		if other != name && strings.EqualFold(other, name) {
			return fmt.Errorf("its name is %s's but for the case: remove %s first, or name it otherwise", other, other)
		}
	}
	return nil
}

func EffectiveList(blocks []PluginConfig, dir string) []Effective {
	out := make([]Effective, 0, len(blocks))
	byName := make(map[string]int, len(blocks))
	for _, p := range blocks {
		byName[p.Name] = len(out)
		out = append(out, Effective{PluginConfig: p})
	}
	found, refused := Discover(dir, ReserveName)
	found, twins := oneCase(found, byName)
	refused = append(refused, twins...)
	at := func(name string) *Effective {
		i, ok := byName[name]
		if !ok {
			i = len(out)
			out = append(out, Effective{PluginConfig: PluginConfig{Name: name}})
		}
		out[i].Dir = filepath.Join(dir, name)
		return &out[i]
	}
	for _, ins := range found {
		e := at(ins.Name)
		e.Launch, e.Installed, e.Folder = ins, true, ins.Manifest.Contract
	}
	for _, r := range refused {
		e := at(r.Name)
		e.Refused, e.Folder = r.Reason, r.Contract
	}
	return out
}

func FindEffective(list []Effective, name string) (Effective, bool) {
	i := slices.IndexFunc(list, func(p Effective) bool { return p.Name == name })
	if i < 0 {
		return Effective{}, false
	}
	return list[i], true
}

func (e Effective) CommandLine() string {
	return strings.TrimSpace(e.Launch.Command + " " + strings.Join(e.Launch.Args, " "))
}

// Contract2 is a folder the app runs on a token of its own making.
func (e Effective) Contract2() bool { return e.Installed && e.Folder >= 2 }

// InstalledList names, in a folder the registry filled, the sha256 of its last
// archive, after ArchiveSum, then that archive's files, one a line.
const (
	InstalledList = ".installed"
	ArchiveSum    = "sha256:"
)

func (e Effective) FromRegistry() bool {
	if e.Dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(e.Dir, InstalledList))
	return err == nil
}

// Archive is the sha256 of the archive the folder was installed from, empty
// for one put there by hand.
func (e Effective) Archive() string {
	if e.Dir == "" {
		return ""
	}
	list, err := os.ReadFile(filepath.Join(e.Dir, InstalledList))
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(string(list), "\n")
	sum, ok := strings.CutPrefix(first, ArchiveSum)
	if !ok {
		return ""
	}
	return sum
}

// More is what the folder asks beyond what was approved. Only an approved
// plugin, or one still marked to run, has something to compare with: a new
// folder asks for everything at its first Enable.
func (e Effective) More() Asks {
	if !e.Contract2() {
		return Asks{}
	}
	approved, ok := e.Approved()
	if !ok && !e.Enabled {
		return Asks{}
	}
	return AsksOf(e.Launch.Manifest).Beyond(AsksOf(approved))
}

// Seen names what was shown before an Enable, so that a folder that changed
// behind the dialog is not approved unread.
func (e Effective) Seen() string {
	data, err := json.Marshal(e.Launch.Manifest)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append(data, e.CommandLine()...))
	return hex.EncodeToString(sum[:16])
}

// Approve keeps the folder's manifest as the approved one, and of the
// plugin's settings and schedule ticks those the manifest still has.
func Approve(c Conf, e Effective) error {
	data, err := json.Marshal(e.Launch.Manifest)
	if err != nil {
		return err
	}
	if p := find(c, e.Name); p != nil {
		before, _ := p.Approved()
		p.Contract, p.Manifest = e.Folder, string(data)
		p.Settings = KeptSettings(before, e.Launch.Manifest, p.Settings)
		c.KeepPluginSteps(e.Name, func(slotID string) bool {
			s, ok := e.Launch.Manifest.Slot(slotID)
			return ok && s.Slot == plugin.SlotSchedule
		})
		if !slices.Contains(e.Launch.Manifest.Grants, plugin.GrantInfer) {
			p.Workers = nil
		}
	}
	return nil
}

// Heard are the event types a plugin that is on was approved to hear.
func Heard(c Conf) []string {
	var out []string
	for _, p := range *c.PluginBlocks() {
		t := c.APITokens().Paired(p.Name)
		on := p.Enabled || t != nil && t.Class == apitoken.ClassPluginPaired && !p.Paused
		if m, ok := p.Approved(); ok && on {
			out = append(out, m.Events...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// HeardBy are the event types the plugin was approved to hear, never nil.
func HeardBy(c Conf, name string) []string {
	if p := find(c, name); p != nil {
		if m, ok := p.Approved(); ok {
			return append([]string{}, m.Events...)
		}
	}
	return []string{}
}

func SetEnabled(c Conf, name string, enabled bool) {
	if p := find(c, name); p != nil {
		p.Enabled = enabled
	} else if enabled {
		blocks := c.PluginBlocks()
		*blocks = append(*blocks, PluginConfig{Name: name, Enabled: true})
	}
}

func SetPaused(c Conf, name string, paused bool) {
	if p := find(c, name); p != nil {
		p.Paused = paused
	}
}

// Revoke forgets what the plugin's pairing left in its block.
func Revoke(c Conf, name string) {
	if p := find(c, name); p != nil {
		p.PeerToken, p.Version, p.Buttons = "", "", nil
	}
	// A block with lines written by hand stays: the save re-encodes the
	// whole file. So does an enabled one, whose plugin runs, and a contract
	// 2 one: its tags, data and settings go from its row alone.
	blocks := c.PluginBlocks()
	*blocks = slices.DeleteFunc(*blocks, func(p PluginConfig) bool {
		return p.Name == name && p.APIURL == "" && !p.Enabled && p.Contract < 2
	})
}
