package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPluginCheckPrintsExitsAndLeavesItsAnswer(t *testing.T) {
	for manifest, want := range map[string]int{
		"contract = 2\ncommand = \"./q\"\n":                      0,
		"contract = 2\ncommand = \"./q\"\ngrants = [\"root\"]\n": 1,
	} {
		dir := filepath.Join(t.TempDir(), "quality")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errs bytes.Buffer
		if got := runPlugin([]string{"check", dir}, &out, &errs); got != want || errs.Len() > 0 {
			t.Errorf("exit %d, want %d (%s)", got, want, errs.String())
		}
		kept, err := os.ReadFile(filepath.Join(dir, "plugin-check.txt"))
		if err != nil || out.Len() == 0 || string(kept) != out.String() {
			t.Errorf("plugin-check.txt = %q, %v\nprinted %q", kept, err, out.String())
		}
	}
	var out, errs bytes.Buffer
	if got := runPlugin([]string{"chek", "."}, &out, &errs); got != 2 || errs.Len() == 0 {
		t.Errorf("an unknown command exits %d, says %q", got, errs.String())
	}
}
