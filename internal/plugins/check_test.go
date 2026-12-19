package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/shared/plugin"
)

func TestCheckSaysWhatIsRefusedLeftOutAndShown(t *testing.T) {
	const good = `contract = 2
version = "0.3.0"
command = "./quality"
grants = ["read", "write", "infer"]
models = ["realesrgan-x4"]
events = ["image.added"%s]
[[slot]]
id = "now"
slot = "detail-actions"
label = "Rescore"
mode = "relay"
[[slot]]
id = "page"
slot = "nav"
label = "Quality"
path = "/"
`
	for name, tc := range map[string]struct {
		folder, manifest string
		ok               bool
		want             []string
	}{
		"a contract 2 folder": {"quality", strings.Replace(good, "%s", "", 1), true, []string{
			"quality 0.3.0, contract 2\n",
			"may    read the library; edit tags and fields, move and rename files; run models on your workers\n",
			"runs   realesrgan-x4\n", "hears  images added\n",
			`shows  "Rescore", button on the image page; "Quality", page in the top menu` + "\n",
			"Its pages run inside monbooru with your session.\n"}},
		"a part left out": {"quality", strings.Replace(good, "%s", `, "image.sung"`, 1), true, []string{
			"ignored: unknown event \"image.sung\" left out\n", "Enable shows:\n"}},
		"an unknown grant": {"quality", "contract = 2\ncommand = \"x\"\ngrants = [\"root\"]\n", false, []string{
			"quality, contract 2\n", "refused: unknown grant \"root\"\n"}},
		"no command":   {"quality", "contract = 2\n", false, []string{"refused: plugin.toml names no command\n"}},
		"a later one":  {"quality", "contract = 3\ncommand = \"x\"\n", false, []string{"refused: it needs plugin contract 3, this monbooru speaks 2\n"}},
		"a held name":  {"monloader", "command = \"x\"\n", false, []string{"refused: the name"}},
		"a contract 1": {"simple-edit", "command = \"x\"\n", true, []string{"simple-edit, contract 1\n", "asks to pair"}},
		"a forgotten contract": {"quality", "command = \"x\"\ngrants = [\"read\"]\n[[slot]]\nid = \"a\"\n[settings.x]\ntype = \"int\"\n", true, []string{
			"ignored: grants, settings, slot: contract 1 has none, write contract = 2 for them\n", "asks to pair"}},
		"a forgotten contract on keys that do not read": {"quality", "command = \"x\"\ncontract = 1\nevents = \"all\"\n", true, []string{
			"ignored: events: contract 1 has none"}},
		"nothing there": {"empty", "", false, []string{"refused: there is no plugin.toml in "}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), tc.folder)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.manifest != "" {
				if err := os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte(tc.manifest), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			text, ok := Check(dir)
			if ok != tc.ok {
				t.Errorf("ok = %v\n%s", ok, text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("%q is not in\n%s", want, text)
				}
			}
			if !tc.ok && strings.Contains(text, "Enable") {
				t.Errorf("a refused folder says what Enable shows:\n%s", text)
			}
		})
	}
}

func TestCheckLooksForTheCommandInTheFolder(t *testing.T) {
	const does, not = "Enable shows:", "warning: "
	for command, want := range map[string]string{
		"./run":         "",
		"./missing":     "warning: the command ./missing is not in the folder, Enable would fail\n",
		"./plugin.toml": "warning: the command ./plugin.toml is not executable, Enable would fail\n",
		"sh":            "",
		"no-such-tool":  "",
	} {
		dir := filepath.Join(t.TempDir(), "quality")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "run"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte("contract = 2\ncommand = \""+command+"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		text, ok := Check(dir)
		if !ok || !strings.Contains(text, does) || !strings.Contains(text, want) || want == "" && strings.Contains(text, not) {
			t.Errorf("%s: ok = %v, want %q in\n%s", command, ok, want, text)
		}
	}
}

func TestEachSlotGrantAndEventHasItsWords(t *testing.T) {
	for _, s := range plugin.Slots() {
		if slotWords[s] == "" {
			t.Errorf("slot %s has no words", s)
		}
	}
}
