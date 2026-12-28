package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var galleryCodePackages = []string{core + "/item", core + "/collections", core + "/files"}

var doorFolders = []string{"api", "plugins", "web"}

var galleryDoorHelpers = []string{"ApplyImageEdit", "SourceMembershipAction"}

var galleryCallsOutsideADoor = []string{
	"collections.CollectionByID",
	"collections.CollectionCeilingHidden",
	"collections.CollectionHiddenOrderedIDs",
	"collections.CollectionMemberIDs",
	"collections.CollectionMembers",
	"collections.CollectionNavs",
	"collections.CollectionSamples",
	"collections.CountCollections",
	"collections.ListCollections",

	"files.CanonicalGone",
	"files.FileTypes",
	"files.FindFolder",
	"files.FolderPath",
	"files.Follows",
	"files.ImageSHAAndType",
	"files.IngestNaming",
	"files.MediumArtifacts",
	"files.NamedInside",
	"files.NewBoundary",
	"files.NewZipNamer",
	"files.ParseBatchRenameTemplate",
	"files.ParseNameTemplate",
	"files.PlannedPath",
	"files.PruneOrphanThumbnails",
	"files.ReceivedNaming",
	"files.RemoveEmptyDirs",
	"files.RewrittenBy",
	"files.SameFolder",
	"files.ScanEmptyDirs",
	"files.SearchFolders",
	"files.SuppressesIngest",
	"files.TruncateFilename",

	"item.ExistingImageIDs",
	"item.ImageRowColumns",
	"item.MediaKind",
	"item.NaturalLess",
	"item.ScanImageRow",
	"item.SetNote",
	"item.SupportedMIMETypes",
}

func TestGalleryCallsOutsideADoor(t *testing.T) {
	allowed := map[string]bool{}
	for _, name := range galleryCallsOutsideADoor {
		allowed[name] = true
	}
	seen := map[string]bool{}
	for _, dir := range doorFolders {
		for pos, name := range packageCallsOutsideADoor(t, dir) {
			seen[name] = true
			if !allowed[name] {
				t.Errorf("%s: %s is called outside gallery.Gallery.Edit: put a write behind a wrapper or Edit; list it here only if it reads", pos, name)
			}
		}
	}
	for _, name := range galleryCallsOutsideADoor {
		if !seen[name] {
			t.Errorf("%s is listed but no longer called outside a door: drop it from the list", name)
		}
	}
}

func packageCallsOutsideADoor(t *testing.T, dir string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	out := map[string]string{}
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		pkgs := map[string]bool{}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !slices.Contains(galleryCodePackages, p) {
				continue
			}
			name := filepath.Base(p)
			if imp.Name != nil {
				name = imp.Name.Name
			}
			pkgs[name] = true
		}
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
			if !ok || !pkgs[pkg.Name] || insideADoor(stack) {
				return true
			}
			out[fset.Position(call.Pos()).String()] = pkg.Name + "." + sel.Sel.Name
			return true
		})
	}
	return out
}

func insideADoor(stack []ast.Node) bool {
	for i := len(stack) - 2; i >= 1; i-- {
		lit, ok := stack[i].(*ast.FuncLit)
		if !ok {
			continue
		}
		call, ok := stack[i-1].(*ast.CallExpr)
		if !ok || !slices.Contains(call.Args, ast.Expr(lit)) {
			continue
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Edit" || slices.Contains(galleryDoorHelpers, sel.Sel.Name)) {
			return true
		}
	}
	return false
}
