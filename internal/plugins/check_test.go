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
		"no command":    {"quality", "contract = 2\n", false, []string{"refused: plugin.toml names no command\n"}},
		"a later one":   {"quality", "contract = 3\ncommand = \"x\"\n", false, []string{"refused: it needs plugin contract 3, this monbooru speaks 2\n"}},
		"a held name":   {"monloader", "command = \"x\"\n", false, []string{"refused: the name"}},
		"a contract 1":  {"simple-edit", "command = \"x\"\n", true, []string{"simple-edit, contract 1\n", "asks to pair"}},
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

func TestEachSlotGrantAndEventHasItsWords(t *testing.T) {
	for _, s := range plugin.Slots() {
		if slotWords[s] == "" {
			t.Errorf("slot %s has no words", s)
		}
	}
	for _, g := range plugin.Grants {
		if grantWords[g] == "" {
			t.Errorf("grant %s has no words", g)
		}
	}
	for _, e := range plugin.Events {
		if eventWords[e] == "" {
			t.Errorf("event %s has no words", e)
		}
	}
}

func TestAContract1ManifestKeepsKeysOfItsOwn(t *testing.T) {
	m, r := readManifest([]byte("command = \"./x\"\nversion = 3\nsettings = \"mine\"\n"))
	if r.Err() != nil || m.Command != "./x" || m.Contract != 1 {
		t.Errorf("manifest = %+v, report = %+v", m, r)
	}
	if _, r := readManifest([]byte("contract = 2\ncommand = \"./x\"\nversion = 3\n")); r.Err() == nil {
		t.Error("a contract 2 version that is a number passes")
	}
}
