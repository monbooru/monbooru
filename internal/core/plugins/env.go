package plugins

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/monbooru/monwire/plugin"
)

var keptEnv = []string{"PATH", "HOME", "USERPROFILE", "TMP", "TEMP", "TMPDIR", "LANG", "SystemRoot", "ComSpec"}

// pluginEnv is what a plugin gets of the app's environment, which can hold
// secrets. Never nil: that would be the whole of it.
func pluginEnv(environ []string) []string {
	out := []string{}
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if slices.ContainsFunc(keptEnv, func(k string) bool { return sameEnv(k, name) }) || strings.HasPrefix(name, "LC_") {
			out = append(out, kv)
		}
	}
	return out
}

// LaunchEnv is what a contract 2 plugin's process is told of itself: its
// token, its name, its data folder and the contract spoken.
func LaunchEnv(token, name, dataDir string) []string {
	h := Host()
	return []string{
		h.Env(plugin.EnvToken) + "=" + token, h.Env(plugin.EnvPlugin) + "=" + name, h.Env(plugin.EnvPluginData) + "=" + dataDir,
		fmt.Sprintf("%s=%d", h.Env(plugin.EnvContract), Contract),
	}
}

// Windows spells PATH as Path, and reads either.
func sameEnv(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}
