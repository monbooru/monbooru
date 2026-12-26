package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/monbooru/monbooru/internal/core/plugins"
)

const pluginCheckFile = "plugin-check.txt"

// A Windows build has no console to print on.
var noConsole = runtime.GOOS == "windows"

func runPlugin(argv []string, stdout, stderr io.Writer) int {
	if len(argv) != 2 || argv[0] != "check" {
		fmt.Fprintln(stderr, "usage: monbooru plugin check <folder>")
		return 2
	}
	text, ok := plugins.Check(argv[1])
	fmt.Fprint(stdout, text)
	if _, err := os.Stat(filepath.Join(argv[1], "plugin.toml")); noConsole && err == nil {
		if err := os.WriteFile(filepath.Join(argv[1], pluginCheckFile), []byte(text), 0o644); err != nil {
			fmt.Fprintf(stderr, "%s not written: %v\n", pluginCheckFile, err)
		}
	}
	if !ok {
		return 1
	}
	return 0
}
