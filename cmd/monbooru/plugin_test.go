package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPluginCheckPrintsItsAnswerAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Windows build has no console")
	}
	dir := filepath.Join(t.TempDir(), "quality")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte("contract = 2\ncommand = \"./q\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	if got := runPlugin([]string{"check", dir}, &out, &errs); got != 0 || out.Len() == 0 || errs.Len() > 0 {
		t.Errorf("exit %d, printed %q, %q", got, out.String(), errs.String())
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Errorf("the folder holds %v, %v, want plugin.toml alone", files, err)
	}
}

func TestTheHelpNamesPluginCheck(t *testing.T) {
	var out bytes.Buffer
	flag.CommandLine.SetOutput(&out)
	t.Cleanup(func() { flag.CommandLine.SetOutput(nil) })
	describe().Usage()
	if !strings.Contains(out.String(), "monbooru plugin check <folder>") {
		t.Errorf("-h prints %q", out.String())
	}
}

func TestPluginCheckWithoutAConsoleLeavesItsAnswer(t *testing.T) {
	was := noConsole
	noConsole = true
	t.Cleanup(func() { noConsole = was })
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
	empty := t.TempDir()
	var none bytes.Buffer
	if got := runPlugin([]string{"check", empty}, &none, &none); got != 1 {
		t.Errorf("an empty folder exits %d", got)
	}
	if files, err := os.ReadDir(empty); err != nil || len(files) != 0 {
		t.Errorf("a folder with no plugin.toml was written to: %v, %v", files, err)
	}
	var out, errs bytes.Buffer
	if got := runPlugin([]string{"chek", "."}, &out, &errs); got != 2 || errs.Len() == 0 {
		t.Errorf("an unknown command exits %d, says %q", got, errs.String())
	}
}
