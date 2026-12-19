package plugins

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Check reads a plugin's folder as discovery does and says what this
// monbooru refuses in it, what it leaves out and what Enable shows.
func Check(folder string) (text string, ok bool) {
	abs, err := filepath.Abs(folder)
	if err != nil {
		return fmt.Sprintf("refused: %v\n", err), false
	}
	name := filepath.Base(abs)
	l, reason, found := inspect(abs, name, ReserveName)
	if !found {
		reason = "there is no plugin.toml in " + abs
	}
	var b strings.Builder
	b.WriteString(name)
	if l.Manifest.Version != "" {
		b.WriteString(" " + l.Manifest.Version)
	}
	if l.Manifest.Contract > 0 {
		fmt.Fprintf(&b, ", contract %d", l.Manifest.Contract)
	}
	b.WriteString("\n")
	if reason != "" {
		fmt.Fprintf(&b, "refused: %s\n", reason)
	}
	for _, w := range l.Warnings {
		fmt.Fprintf(&b, "ignored: %s\n", w)
	}
	if reason != "" {
		return b.String(), false
	}
	if why := unrunnable(l); why != "" {
		fmt.Fprintf(&b, "warning: the command %s, Enable would fail\n", why)
	}
	if l.Manifest.Contract < 2 {
		if keys := contract2Keys(abs); len(keys) > 0 {
			fmt.Fprintf(&b, "ignored: %s: contract 1 has none, write contract = 2 for them\n", strings.Join(keys, ", "))
		}
		b.WriteString("Enable runs it; it then asks to pair, and shows its buttons on that request.\n")
		return b.String(), true
	}
	c := ConsentFor(l.Manifest)
	b.WriteString("Enable shows:\n")
	for _, line := range c.Lines() {
		fmt.Fprintf(&b, "  %-5s  %s\n", line.Label, line.Text())
	}
	if c.Session {
		fmt.Fprintf(&b, "  %s\n", c.SessionNote())
	}
	return b.String(), true
}

// contract2Keys are the keys of the folder's manifest that contract 1 does not
// read.
func contract2Keys(folder string) []string {
	var file map[string]any
	if _, err := toml.DecodeFile(filepath.Join(folder, "plugin.toml"), &file); err != nil {
		return nil
	}
	return slices.DeleteFunc(slices.Sorted(maps.Keys(file)), func(key string) bool {
		return !slices.Contains([]string{"description", "events", "grants", "models", "settings", "slot", "version"}, key)
	})
}

// unrunnable says what is wrong with a command that is a path, "" for one that
// runs or that PATH holds.
func unrunnable(l Launch) string {
	command, _ := Manifest(l.Manifest).launchFor(runtime.GOOS)
	if l.Command == command {
		return ""
	}
	if _, err := exec.LookPath(l.Command); err == nil {
		return ""
	}
	if _, err := os.Stat(l.Command); err != nil {
		return command + " is not in the folder"
	}
	return command + " is not executable"
}
