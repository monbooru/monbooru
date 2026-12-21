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

	"github.com/monbooru/monbooru/internal/shared/plugin"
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
	if fi, err := os.Stat(abs); err != nil {
		reason = "there is no folder " + abs
	} else if !fi.IsDir() {
		reason = abs + " is not a folder"
	} else if !found {
		reason = "there is no plugin.toml in " + abs
	}
	var b strings.Builder
	b.WriteString(name)
	if l.Manifest.Version != "" && l.Manifest.Contract >= 2 {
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
	if why := unrunnable(l, runtime.GOOS, os.Getenv("PATHEXT")); why != "" {
		fmt.Fprintf(&b, "warning: the command %s, Enable would fail\n", why)
	}
	if twin := caseTwin(abs); twin != "" {
		fmt.Fprintf(&b, "warning: its name is %s's but for the case, and monbooru runs one of the two\n", twin)
	}
	command := Effective{Launch: l}.CommandLine()
	if l.Manifest.Contract < 2 {
		if keys := contract2Keys(abs); len(keys) > 0 {
			fmt.Fprintf(&b, "ignored: %s: contract 1 has none, write contract = 2 for them\n", strings.Join(keys, ", "))
		}
		fmt.Fprintf(&b, "Enable asks: Run %s?\nIt then asks to pair, and shows its buttons on that request.\n", command)
		return b.String(), true
	}
	b.WriteString("Enable shows:\n")
	if d := l.Manifest.Description; d != "" {
		fmt.Fprintf(&b, "  %s\n", d)
	}
	for _, line := range ConsentFor(l.Manifest).Lines() {
		fmt.Fprintf(&b, "  %-9s  %s\n", line.Label, line.Text())
	}
	fmt.Fprintf(&b, "  %-9s  %s\n", "command", command)
	if len(l.Manifest.Settings) > 0 {
		b.WriteString("Settings shows:\n")
		for _, s := range l.Manifest.Settings {
			fmt.Fprintf(&b, "  %s\n", settingLine(s))
		}
	}
	return b.String(), true
}

func settingLine(s plugin.Setting) string {
	line := s.Label + ": " + s.Type
	if s.Default != nil && s.Type != plugin.TypeSecret {
		line += fmt.Sprintf(", %v by default", s.Default)
	}
	if s.Required {
		line += ", required"
	}
	return line
}

// caseTwin is another folder beside folder whose name is its but for the case.
func caseTwin(folder string) string {
	items, err := os.ReadDir(filepath.Dir(folder))
	if err != nil {
		return ""
	}
	name := filepath.Base(folder)
	for _, it := range items {
		other := it.Name()
		if other != name && strings.EqualFold(other, name) && isDir(filepath.Join(filepath.Dir(folder), other)) {
			return other
		}
	}
	return ""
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
// runs or that PATH holds. Windows starts only a file of the folder whose
// extension PATHEXT names, where exec.LookPath takes any that has one.
func unrunnable(l Launch, goos, pathext string) string {
	command, _ := Manifest(l.Manifest).launchFor(goos)
	if goos == "windows" && !windowsStarts(command, pathext) {
		at := command
		if !filepath.IsAbs(command) {
			at = filepath.Join(l.Dir, command)
		}
		if _, err := os.Stat(at); err == nil {
			return command + " is not executable"
		}
	}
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

func windowsStarts(command, pathext string) bool {
	name := command[strings.LastIndexAny(command, `/\`)+1:]
	dot := strings.LastIndex(name, ".")
	if dot < 0 {
		return true
	}
	if pathext == "" {
		pathext = ".com;.exe;.bat;.cmd"
	}
	return slices.ContainsFunc(strings.Split(pathext, ";"), func(ext string) bool { return strings.EqualFold(ext, name[dot:]) })
}
