// Package checks holds the rules that tests read a layer's own source for.
package checks

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	kit  = "github.com/monbooru/moncore"
	wire = "github.com/monbooru/monwire"
)

func source(t *testing.T, roots, skip []string, visit func(fset *token.FileSet, f *ast.File)) {
	t.Helper()
	fset := token.NewFileSet()
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && slices.Contains(skip, filepath.ToSlash(p)):
				return filepath.SkipDir
			case d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go"):
				return nil
			}
			f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
			if err == nil {
				visit(fset, f)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func listed(t *testing.T, found map[string]string, names []string, wrong, unused string) {
	t.Helper()
	seen := map[string]bool{}
	for pos, name := range found {
		seen[name] = true
		if !slices.Contains(names, name) {
			t.Errorf("%s: %s %s", pos, name, wrong)
		}
	}
	for _, name := range names {
		if !seen[name] {
			t.Errorf("%s is listed but %s: drop it from the list", name, unused)
		}
	}
}

// NoWireCodeByHand refuses a literal that spells one of monwire's codes.
func NoWireCodeByHand(t *testing.T, roots []string, skip ...string) {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", wire).Output()
	if err != nil {
		t.Skipf("monwire's folder: %v", err)
	}
	codes := map[string]bool{}
	source(t, []string{strings.TrimSpace(string(out))}, nil, func(_ *token.FileSet, f *ast.File) {
		ast.Inspect(f, func(n ast.Node) bool {
			if vs, ok := n.(*ast.ValueSpec); ok {
				for i, name := range vs.Names {
					if i < len(vs.Values) && strings.HasPrefix(name.Name, "Code") {
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok {
							if v, err := strconv.Unquote(lit.Value); err == nil {
								codes[v] = true
							}
						}
					}
				}
			}
			return true
		})
	})
	if len(codes) == 0 {
		t.Fatal("no code found in monwire")
	}
	source(t, roots, skip, func(fset *token.FileSet, f *ast.File) {
		ast.Inspect(f, func(n ast.Node) bool {
			if _, ok := n.(*ast.ImportSpec); ok {
				return false
			}
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if v, err := strconv.Unquote(lit.Value); err == nil && codes[v] {
					t.Errorf("%s spells %q: read it from monwire", fset.Position(lit.Pos()), v)
				}
			}
			return true
		})
	})
}

// NoSharedWordRespelled refuses an exported const, var or type alias that
// only respells one of a shared package, unless it is in names.
func NoSharedWordRespelled(t *testing.T, names, roots []string, skip ...string) {
	t.Helper()
	found := map[string]string{}
	source(t, roots, skip, func(fset *token.FileSet, f *ast.File) {
		shared := importNames(f, func(p string) bool {
			return strings.HasPrefix(p+"/", kit+"/") || strings.HasPrefix(p+"/", wire+"/")
		})
		respells := func(e ast.Expr) bool {
			sel, ok := e.(*ast.SelectorExpr)
			if !ok {
				return false
			}
			pkg, ok := sel.X.(*ast.Ident)
			return ok && shared[pkg.Name]
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				switch s := spec.(type) {
				case *ast.ValueSpec:
					for i, v := range s.Values {
						if i < len(s.Names) && s.Names[i].IsExported() && respells(v) {
							found[fset.Position(s.Names[i].Pos()).String()] = f.Name.Name + "." + s.Names[i].Name
						}
					}
				case *ast.TypeSpec:
					if s.Assign.IsValid() && s.Name.IsExported() && respells(s.Type) {
						found[fset.Position(s.Name.Pos()).String()] = f.Name.Name + "." + s.Name.Name
					}
				}
			}
		}
	})
	listed(t, found, names, "respells a shared word: read it from its shared package instead", "no longer respells a shared word")
}

func importNames(f *ast.File, want func(path string) bool) map[string]bool {
	names := map[string]bool{}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if !want(p) {
			continue
		}
		name := filepath.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		names[name] = true
	}
	return names
}

// CallsInADoor refuses a call from dirs into packages that is not in a
// closure handed to Edit or to one of helpers, unless names has it. The check
// is lexical: a write through a func value or an unlisted helper slips past
// it.
func CallsInADoor(t *testing.T, dirs, packages, helpers, names []string) {
	t.Helper()
	found := map[string]string{}
	source(t, dirs, nil, func(fset *token.FileSet, f *ast.File) {
		pkgs := importNames(f, func(p string) bool { return slices.Contains(packages, p) })
		var stack []ast.Node
		ast.Inspect(f, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, n)
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || !pkgs[pkg.Name] || insideADoor(stack, helpers) {
				return true
			}
			found[fset.Position(call.Pos()).String()] = pkg.Name + "." + sel.Sel.Name
			return true
		})
	})
	listed(t, found, names, "is called outside gallery.Gallery.Edit: put a write behind a wrapper or Edit; list it here only if it reads", "no longer called outside a door")
}

func insideADoor(stack []ast.Node, helpers []string) bool {
	for i := len(stack) - 2; i >= 1; i-- {
		lit, ok := stack[i].(*ast.FuncLit)
		if !ok {
			continue
		}
		call, ok := stack[i-1].(*ast.CallExpr)
		if !ok || !slices.Contains(call.Args, ast.Expr(lit)) {
			continue
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Edit" || slices.Contains(helpers, sel.Sel.Name)) {
			return true
		}
	}
	return false
}
