package plugins

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// Contract is the plugin contract this monbooru speaks.
const Contract = plugin.Contract

type Manifest plugin.Manifest

func (m Manifest) launchFor(goos string) (string, []string) {
	if goos == "windows" && m.CommandWindows != "" {
		if m.ArgsWindows != nil {
			return m.CommandWindows, m.ArgsWindows
		}
		return m.CommandWindows, m.Args
	}
	return m.Command, m.Args
}

// Contract is 0 when plugin.toml could not be read.
type Refusal struct {
	Name     string
	Reason   string
	Contract int
}

var (
	warnedMu sync.Mutex
	warned   = map[string]map[string]string{}
)

// Discovery runs nothing: starting a plugin is the operator's choice.
func Discover(dir string, skip func(name string) (string, bool)) ([]Launch, []Refusal) {
	if dir == "" {
		return nil, nil
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	warnedMu.Lock()
	defer warnedMu.Unlock()
	last, reasons := warned[dir], map[string]string{}
	var out []Launch
	var refused []Refusal
	for _, it := range items {
		name := it.Name()
		folder := filepath.Join(dir, name)
		if strings.HasPrefix(name, ".") || !it.IsDir() && (it.Type()&os.ModeSymlink == 0 || !isDir(folder)) {
			continue
		}
		launch, reason, ok := inspect(folder, name, skip)
		if !ok {
			continue
		}
		if reason != "" {
			if last[name] != reason {
				logx.Warnf("plugins: skipping %s: %s", folder, reason)
			}
			reasons[name] = reason
			refused = append(refused, Refusal{Name: name, Reason: reason, Contract: launch.Manifest.Contract})
			continue
		}
		out = append(out, launch)
	}
	warned[dir] = reasons
	return out, refused
}

func inspect(folder, name string, skip func(name string) (string, bool)) (Launch, string, bool) {
	data, err := os.ReadFile(filepath.Join(folder, "plugin.toml"))
	if err != nil {
		return Launch{}, err.Error(), !os.IsNotExist(err)
	}
	m, report := readManifest(data)
	launch := Launch{Name: name, Dir: folder, Base: pluginEnv(os.Environ()), Manifest: m, Warnings: report.Warnings}
	if err := report.Err(); err != nil {
		return launch, err.Error(), true
	}
	if skip != nil {
		if reason, refused := skip(name); refused {
			return launch, reason, true
		}
	}
	command, args := Manifest(m).launchFor(runtime.GOOS)
	if command == "" {
		return launch, "plugin.toml names no command", true
	}
	launch.Command, launch.Args = resolveCommand(folder, command), args
	return launch, "", true
}

// A contract 1 file was read for its launch keys alone, so a key of its own
// that contract 2 gives a type must not refuse it.
func readManifest(data []byte) (plugin.Manifest, plugin.Report) {
	m, report := plugin.Parse(data)
	if report.Err() == nil {
		return m, report
	}
	var old struct {
		Command        string   `toml:"command"`
		Args           []string `toml:"args"`
		CommandWindows string   `toml:"command_windows"`
		ArgsWindows    []string `toml:"args_windows"`
		Contract       int      `toml:"contract"`
	}
	if _, err := toml.Decode(string(data), &old); err != nil || old.Contract != 0 && old.Contract != 1 {
		m.Contract = max(m.Contract, old.Contract)
		return m, report
	}
	return plugin.Manifest{Command: old.Command, Args: old.Args, CommandWindows: old.CommandWindows, ArgsWindows: old.ArgsWindows, Contract: 1}, plugin.Report{}
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func resolveCommand(dir, command string) string {
	if filepath.IsAbs(command) || !strings.ContainsAny(command, `/\`) {
		return command
	}
	return filepath.Join(dir, command)
}
