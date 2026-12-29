package core

import (
	"bytes"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	module = "github.com/monbooru/monbooru"
	core   = module + "/internal/core"
	wire   = "github.com/monbooru/monwire"
	kit    = "github.com/monbooru/moncore"
)

var wireAllowed = []string{wire, wire + "/plugin", wire + "/tagname", wire + "/loader"}

var kitAllowed = []string{kit + "/desktop", kit + "/fsx", kit + "/logx", kit + "/webui", kit + "/markup"}

var folderAllowed = map[string][]string{
	"api":     {kit + "/httpx", kit + "/apitoken"},
	"plugins": {kit + "/apitoken", kit + "/pairing", kit + "/app/link"},
	"web": {kit + "/app/shell", kit + "/app/link", kit + "/app/config", kit + "/session", kit + "/httpx", kit + "/apitoken",
		wire + "/install", wire + "/pair"},
	"textapp": {kit + "/app/shell", kit + "/app/link", kit + "/app/config", kit + "/apitoken", kit + "/theme"},
}

var wiredToMonbooru = map[string]string{
	"db":      module + "/internal/wiring/wired",
	"search":  module + "/internal/wiring/wired",
	"tags":    module + "/internal/wiring/wired",
	"plugins": module + "/internal/wiring",
}

func TestCoreImportsNothingOfMonbooru(t *testing.T) {
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != "." && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		test := strings.HasSuffix(p, "_test.go")
		if path.Dir(filepath.ToSlash(p)) == "." && !test {
			t.Errorf("%s: internal/core's root holds tests only", p)
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range f.Imports {
			imp, _ := strconv.Unquote(spec.Path.Value)
			if why := refused(path.Dir(filepath.ToSlash(p)), imp, test); why != "" {
				t.Errorf("%s imports %s: %s", p, imp, why)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func refused(dir, imp string, test bool) string {
	switch {
	case imp == core || strings.HasPrefix(imp, core+"/"):
		return ""
	case imp == module || strings.HasPrefix(imp, module+"/"):
		if test && imp == wiredToMonbooru[dir] {
			return ""
		}
		return "the core imports nothing of monbooru outside internal/core"
	case imp == wire || strings.HasPrefix(imp, wire+"/"):
		if slices.Contains(wireAllowed, imp) || slices.Contains(folderAllowed[strings.SplitN(dir, "/", 2)[0]], imp) {
			return ""
		}
		return "the core reads only the monwire packages wireAllowed or folderAllowed lists"
	case imp == kit || strings.HasPrefix(imp, kit+"/"):
		if slices.Contains(kitAllowed, imp) || slices.Contains(folderAllowed[strings.SplitN(dir, "/", 2)[0]], imp) {
			return ""
		}
		return "the core reads only the moncore kit packages kitAllowed or folderAllowed lists"
	}
	return ""
}

var partWire = regexp.MustCompile(`\b(db|item|files|corefiles|gallery|galleryio|coregalleryio|tags|coretags|relations|search|keys)\.Wire\(`)

func TestOnlyTheLibraryWiresTheCoreParts(t *testing.T) {
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
				return err
			}
			dir := filepath.ToSlash(filepath.Dir(p))
			if strings.HasSuffix(dir, "/core/library") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if !strings.HasSuffix(p, "_test.go") && bytes.Contains(b, []byte(`/wired"`)) {
				t.Errorf("%s imports a wired package: only a test does", filepath.ToSlash(p))
			}
			for _, m := range partWire.FindAllStringSubmatch(string(b), -1) {
				if m[1] == "keys" && strings.HasSuffix(dir, "/core/search") {
					continue
				}
				t.Errorf("%s calls %s.Wire: an app's parts go to the core through library.Wire", filepath.ToSlash(p), m[1])
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
