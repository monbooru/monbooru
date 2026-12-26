package web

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

var galleryCodePackages = []string{"internal/gallery", "internal/lookup", "internal/core/item", "internal/core/collections", "internal/core/files"}

var galleryDoorHelpers = []string{"applyImageEdit", "sourceMembershipAction", "setSourceText"}

var galleryCallsOutsideADoor = []string{
	"collections.CollectionByID",
	"collections.CollectionCeilingHidden",
	"collections.CollectionHiddenOrderedIDs",
	"collections.CollectionMemberIDs",
	"collections.CollectionMembers",
	"collections.CollectionNavs",
	"collections.CollectionSamples",
	"collections.CollectionsForImage",
	"collections.CountCollections",
	"collections.ListCollections",
	"corecollections.CollectionsForImage",
	"corefiles.ReceivedNaming",
	"corefiles.SanitizeReceivedName",
	"files.CanonicalGone",
	"files.ContentDispositionFor",
	"files.DetectFileType",
	"files.FileTypes",
	"files.FindFolder",
	"files.FolderPath",
	"files.Follows",
	"files.HashFile",
	"files.ImageIDBySHA",
	"files.ImageSHAAndType",
	"files.IngestNaming",
	"files.Md5File",
	"files.NamedInside",
	"files.NewBoundary",
	"files.NewZipNamer",
	"files.ParseBatchRenameTemplate",
	"files.ParseNameTemplate",
	"files.PlannedPath",
	"files.PresentFileTypes",
	"files.PruneOrphanThumbnails",
	"files.ReceivedNaming",
	"files.RemoveEmptyDirs",
	"files.RewrittenBy",
	"files.RootReadable",
	"files.SameFolder",
	"files.SanitizeReceivedName",
	"files.ScanEmptyDirs",
	"files.SearchFolders",
	"files.SuppressesIngest",
	"files.TruncateFilename",
	"gallery.AnnotationsForImage",
	"gallery.ChildIDsByParentURL",
	"gallery.CollectionCBZMembers",
	"gallery.CoverOrientation",
	"gallery.DisplayDimensions",
	"gallery.EnsureMangaPage",
	"gallery.EnsureMangaPageView",
	"gallery.EnsureMidRendition",
	"gallery.ExtractGenerationMeta",
	"gallery.ImageIDBySourceURL",
	"gallery.ImageIDsBySourceURL",
	"gallery.IsFFmpegStill",
	"gallery.IsVideoType",
	"gallery.MagicFileType",
	"gallery.MidRenditionSize",
	"gallery.NeedsMidRendition",
	"gallery.NeedsViewRendition",
	"gallery.NormalizeImage",
	"gallery.PreviewRefusal",
	"gallery.ProbeDurationSeconds",
	"gallery.ProbeVideoDimensions",
	"gallery.ReadComicInfo",
	"gallery.Rebuild",
	"gallery.RenderStillFrame",
	"gallery.ResolveCategoryTag",
	"gallery.SilentVideos",
	"gallery.SourcesForImage",
	"gallery.SourceSimilarityMatched",
	"gallery.ThumbSize",
	"gallery.ThumbnailPath",
	"gallery.ValidExternalURL",
	"gallery.ViewRenditionFor",
	"gallery.ViewRenditionSize",
	"gallery.WriteCollectionCBZ",
	"item.ExistingImageIDs",
	"item.ExtFileType",
	"item.ImageRowColumns",
	"item.LookupFileType",
	"item.MediaKind",
	"item.MIMEForFileType",
	"item.NaturalLess",
	"item.PluginDataForImages",
	"item.ScanImageRow",
	"item.SupportedMIMETypes",
	"item.ValidDataKey",
	"lookup.Backends",
	"lookup.Due",
	"lookup.DueCount",
	"lookup.DueIDs",
	"lookup.ForImage",
	"lookup.SourcedIDs",
	"lookup.StandingOf",
	"lookup.Waiting",

	"gallery.ApplyMetaTags",
	"gallery.BackfillMetaTags",
	"gallery.RemoveMetaTags",
	"gallery.ResolveTagNames",

	"item.SetNote",
	"item.SetReadPage",
}

func TestGalleryCallsOutsideADoor(t *testing.T) {
	allowed := map[string]bool{}
	for _, name := range galleryCallsOutsideADoor {
		allowed[name] = true
	}
	seen := map[string]bool{}
	for _, dir := range []string{".", "../api", "../monloader"} {
		for pos, name := range packageCallsOutsideADoor(t, dir) {
			seen[name] = true
			if !allowed[name] {
				t.Errorf("%s: %s is called outside library.Gallery.Edit: put a write behind a wrapper or Edit; list it here only if it reads", pos, name)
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
			if !slices.Contains(galleryCodePackages, strings.TrimPrefix(p, "github.com/monbooru/monbooru/")) {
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
