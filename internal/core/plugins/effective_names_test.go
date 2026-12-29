package plugins

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/moncore/apitoken"
)

func folders(t *testing.T, manifest string, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "plugin.toml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestAFolderCannotTakeANameMonbooruHolds(t *testing.T) {
	names := []string{"user", "ptr", "monloader", "monworker", "automation", "PTR", "fine"}
	list := EffectiveList([]PluginConfig{{Name: "user", Enabled: true}}, folders(t, "command = \"x\"\n", names...))
	for _, e := range list {
		if want := e.Name != "fine"; (e.Refused != "") != want || e.Installed == want {
			t.Errorf("%s: installed %v, refused %q", e.Name, e.Installed, e.Refused)
		}
	}
	if e, ok := FindEffective(list, "user"); !ok || !e.Enabled {
		t.Errorf("the block named user = %+v", e)
	}
}

func TestAHeldNameIsRefusedForItsOwnReason(t *testing.T) {
	for name, want := range map[string]string{
		"monloader":     "the name belongs to the companion",
		"MonLoader":     "the name belongs to the companion",
		"monworker":     `plugin name "monworker" is one of monbooru's own tag sources`,
		"monworker:gpu": `plugin name "monworker:gpu" must match [A-Za-z0-9_-]{1,32}`,
		"user":          `plugin name "user" is one of monbooru's own tag sources`,
		"fine":          "",
	} {
		if got, refused := ReserveName(name); got != want || refused != (want != "") {
			t.Errorf("%s: %q, refused %v, want %q", name, got, refused, want)
		}
	}
}

func TestOfTwoFoldersAlikeButForTheCaseOneIsRefused(t *testing.T) {
	dir := folders(t, "command = \"x\"\n", "Quality", "quality")
	if _, err := os.Stat(filepath.Join(dir, "QUALITY")); err == nil {
		t.Skip("this disk does not tell the case apart")
	}
	refused := func(blocks ...PluginConfig) []string {
		var out []string
		for _, e := range EffectiveList(blocks, dir) {
			if e.Refused != "" && strings.Contains(e.Refused, "but for the case") {
				out = append(out, e.Name)
			}
		}
		return out
	}
	if got := refused(); !slices.Equal(got, []string{"quality"}) {
		t.Errorf("refused %v, want the second", got)
	}
	if got := refused(PluginConfig{Name: "quality", Enabled: true}); !slices.Equal(got, []string{"Quality"}) {
		t.Errorf("refused %v, want the one that came beside the plugin in use", got)
	}
}

func TestMoreComparesWithWhatWasApproved(t *testing.T) {
	now := "contract = 2\ncommand = \"x\"\ngrants = [\"read\", \"infer\"]\nmodels = [\"m\"]\n"
	one := func(block PluginConfig) Effective {
		e, _ := FindEffective(EffectiveList([]PluginConfig{block}, folders(t, now, "quality")), "quality")
		return e
	}
	for name, tc := range map[string]struct {
		block PluginConfig
		want  string
	}{
		"never enabled":           {PluginConfig{Name: "quality"}, ""},
		"on with no approval":     {PluginConfig{Name: "quality", Enabled: true}, "infer, read, m"},
		"approved for less":       {PluginConfig{Name: "quality", Contract: 2, Manifest: `{"contract":2}`}, "infer, m"},
		"approved for all":        {PluginConfig{Name: "quality", Contract: 2, Manifest: `{"contract":2,"grants":["read","infer"],"models":["m"]}`}, ""},
		"approved for more still": {PluginConfig{Name: "quality", Contract: 2, Manifest: `{"contract":2,"grants":["read","write","infer"],"models":["m","n"]}`}, ""},
	} {
		if got := Names(one(tc.block).More()); got != tc.want {
			t.Errorf("%s: more = %q, want %q", name, got, tc.want)
		}
	}
}

func TestHeardAreTheEventsOfPluginsThatAreOn(t *testing.T) {
	manifest := func(event string) string { return `{"contract":2,"events":["` + event + `"]}` }
	c := &testConf{Plugins: []PluginConfig{
		{Name: "on", Enabled: true, Contract: 2, Manifest: manifest("image.added")},
		{Name: "twin", Enabled: true, Contract: 2, Manifest: manifest("image.added")},
		{Name: "off", Contract: 2, Manifest: manifest("image.tags")},
		{Name: "self", Contract: 2, Manifest: manifest("image.moved")},
		{Name: "paused", Paused: true, Contract: 2, Manifest: manifest("image.found")},
		{Name: "old", Enabled: true},
	}}
	for _, name := range []string{"self", "paused"} {
		c.Tokens = append(c.Tokens, apitoken.Token{Paired: name, Class: apitoken.ClassPluginPaired})
	}
	if got := Heard(c); !slices.Equal(got, []string{"image.added", "image.moved"}) {
		t.Errorf("heard = %v", got)
	}
}

func ownTokenConfig(at string) *testConf {
	c := &testConf{}
	c.Tokens = apitoken.List{{Paired: "q", Class: apitoken.ClassPlugin, PeerURL: at}}
	return c
}
