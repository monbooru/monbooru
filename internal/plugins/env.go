package plugins

import (
	"runtime"
	"slices"
	"strings"
)

var keptEnv = []string{"PATH", "HOME", "USERPROFILE", "TMP", "TEMP", "TMPDIR", "LANG", "SystemRoot", "ComSpec"}

// pluginEnv is what a plugin gets of monbooru's environment, which can hold
// the operator's secrets. Never nil: that would be the whole of it.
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

// Windows spells PATH as Path, and reads either.
func sameEnv(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}
