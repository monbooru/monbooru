package web

import (
	"html/template"
	"io/fs"
	"maps"
	"regexp"
	"strings"
	"testing"
	"text/template/parse"

	"github.com/monbooru/monbooru/internal/core/web"
	webFS "github.com/monbooru/monbooru/web"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/webui"
)

func TestTemplatesAddToTheLibraryThroughItsSlots(t *testing.T) {
	funcs := web.TemplateFuncs()
	maps.Copy(funcs, appFuncs())
	maps.Copy(funcs, webui.Funcs(assetVersion))
	maps.Copy(funcs, link.Funcs)
	library, err := shell.Parse(funcs, shell.Layer{FS: link.Templates, Patterns: []string{"*.html"}}, web.Pages)
	if err != nil {
		t.Fatal(err)
	}
	places := map[string]bool{}
	for _, def := range library.Templates() {
		if def.Tree == nil {
			continue
		}
		for _, m := range regexp.MustCompile(`"(slot/[^"]+)"`).FindAllStringSubmatch(def.Tree.Root.String(), -1) {
			places[m[1]] = true
		}
	}

	filled := 0
	for _, layer := range []shell.Layer{webFS.Pages, webFS.Slots} {
		own, err := template.New("").Funcs(funcs).Funcs(template.FuncMap{"render": func() string { return "" }}).ParseFS(layer.FS, layer.Patterns...)
		if err != nil {
			t.Fatal(err)
		}
		for _, def := range own.Templates() {
			name := def.Name()
			if strings.HasPrefix(name, "slot/") {
				filled++
				if !places[name] {
					t.Errorf("%s fills no place of the library's pages", name)
				}
				continue
			}
			if def.Tree != nil && !parse.IsEmptyTree(def.Tree.Root) && library.Lookup(name) != nil {
				t.Errorf("%s replaces the library's template: fill a slot/* place instead", name)
			}
		}
	}
	if len(places) == 0 || filled == 0 {
		t.Fatalf("%d places, %d filled", len(places), filled)
	}
}

func TestScriptsShareNoGlobal(t *testing.T) {
	read := func(fsys fs.FS, name string) string {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatal(err)
		}
		return regexp.MustCompile(`(?m)^\s*//.*$`).ReplaceAllString(string(b), "")
	}
	declared := regexp.MustCompile(`(?m)^(?:(?:async )?function|var|let|const|class) (\w+)|^window\.(\w+)\s*=[^=]`)
	globals := func(name, js string) map[string]bool {
		names := map[string]bool{}
		for _, m := range declared.FindAllStringSubmatch(js, -1) {
			names[m[1]+m[2]] = true
		}
		if len(names) == 0 {
			t.Fatalf("%s declares no global", name)
		}
		return names
	}

	own := globals("monbooru.js", read(webFS.FS, "static/monbooru.js"))
	mainJS := read(web.Static, "main.js")
	for name, js := range map[string]string{
		"base.js": read(webui.Static, "base.js"), "shell.js": read(shell.Static, "shell.js"), "main.js": mainJS,
	} {
		for g := range globals(name, js) {
			if own[g] {
				t.Errorf("%s declares %s, and so does monbooru.js", name, g)
				delete(own, g)
			}
		}
	}
	for g := range own {
		if regexp.MustCompile(`\b` + g + `\b`).MatchString(mainJS) {
			t.Errorf("main.js reads %s, a global of monbooru.js: go through a hook list", g)
		}
	}
}
