package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/monbooru/monbooru/internal/plugins"
)

// The answer is also left in the folder: a Windows build has no console to
// print it on.
const pluginCheckFile = "plugin-check.txt"

func runPlugin(argv []string, stdout, stderr io.Writer) int {
	if len(argv) != 2 || argv[0] != "check" {
		fmt.Fprintln(stderr, "usage: monbooru plugin check <folder>")
		return 2
	}
	text, ok := plugins.Check(argv[1])
	fmt.Fprint(stdout, text)
	if err := os.WriteFile(filepath.Join(argv[1], pluginCheckFile), []byte(text), 0o644); err != nil {
		fmt.Fprintf(stderr, "%s not written: %v\n", pluginCheckFile, err)
	}
	if !ok {
		return 1
	}
	return 0
}
