package plugins

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/plugins/plugintest"
	"github.com/monbooru/monwire/plugin"
)

func TestAPluginGetsTheShortEnvironmentAndTheLocalWorkerAllOfIt(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("the names are spelled the Unix way")
	}
	dir, other := t.TempDir(), t.TempDir()
	t.Setenv(Host().Env("AUTH_PASSWORD_HASH"), "hash")
	t.Setenv(Host().Env("MONLOADER_API_TOKEN"), "secret")
	t.Setenv("LD_LIBRARY_PATH", "/opt/cuda")
	for _, name := range append([]string{"LC_ALL", "LC_TIME"}, keptEnv...) {
		if os.Getenv(name) == "" {
			t.Setenv(name, "set")
		}
	}

	folder := plugintest.Write(t, dir, "edit", "")
	found, refused := Discover(dir, nil)
	if len(found) != 1 || len(refused) != 0 {
		t.Fatalf("found %+v, refused %+v", found, refused)
	}
	s, _ := newTestSupervisor(t)
	t.Cleanup(s.StopAll)
	s.Start(found[0])
	want := map[string]string{Host().Env(plugin.EnvURL): "http://127.0.0.1:0"}
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if slices.Contains(keptEnv, name) || strings.HasPrefix(name, "LC_") {
			want[name] = value
		}
	}
	if got := plugintest.WaitRun(t, folder, 1).Env; !maps.Equal(got, want) {
		t.Errorf("a plugin's environment = %v\nwant %v", got, want)
	}

	worker := plugintest.Write(t, other, "worker", "")
	l := Launch{Name: "local:worker", Command: found[0].Command, Args: found[0].Args, Dir: worker, Env: []string{"MONWORKER_TOKEN=w"}}
	s.Start(l)
	got := plugintest.WaitRun(t, worker, 1).Env
	for _, name := range []string{Host().Env("AUTH_PASSWORD_HASH"), "LD_LIBRARY_PATH", "MONWORKER_TOKEN", Host().Env(plugin.EnvURL)} {
		if got[name] == "" {
			t.Errorf("the local worker lacks %s", name)
		}
	}
}

func TestAnEmptyEnvironmentIsNotTheWholeOne(t *testing.T) {
	if got := pluginEnv([]string{Host().Env("X") + "=1", "=C:=C:\\"}); got == nil || len(got) != 0 {
		t.Errorf("env = %#v, want an empty list", got)
	}
}
