package plugins

import (
	"fmt"
	"path/filepath"
	"strings"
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
	switch {
	case reason != "":
		return b.String(), false
	case l.Manifest.Contract < 2:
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
