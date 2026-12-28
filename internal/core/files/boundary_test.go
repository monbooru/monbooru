package files

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestBoundary_ExcludesANestedGallerysFolder(t *testing.T) {
	root := t.TempDir()
	b := NewBoundary(root, []Fence{{Path: filepath.Join(root, ".H"), Owner: "H", Kind: FenceGallery}}, nil)
	for path, want := range map[string]bool{
		filepath.Join(root, ".H"):             true,
		filepath.Join(root, ".H", "a.txt"):    true,
		filepath.Join(root, ".Hx", "a.txt"):   false,
		filepath.Join(root, ".nsfw", "a.txt"): false,
		filepath.Join(root, "a.txt"):          false,
	} {
		if got := b.Excludes(path); got != want {
			t.Errorf("Excludes(%s) = %v, want %v", path, got, want)
		}
	}
}

func TestBoundary_AFenceHoldingTheRootDoesNotApply(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, ".H")
	b := NewBoundary(root, []Fence{
		{Path: outer, Owner: "main", Kind: FenceGallery},
		{Path: root, Owner: "twin", Kind: FenceGallery},
		{Path: outer, Kind: FenceData},
	}, nil)
	if b.Excludes(filepath.Join(root, "a.txt")) {
		t.Error("a fence around the root cut into it")
	}
}

func TestEncloses(t *testing.T) {
	root := t.TempDir()
	for _, c := range []struct {
		outer, inner string
		want         bool
	}{
		{root, filepath.Join(root, "a"), true},
		{root, root, false},
		{filepath.Join(root, "a"), root, false},
		{filepath.Join(root, "a"), filepath.Join(root, "ab"), false},
	} {
		if got := Encloses(c.outer, c.inner); got != c.want {
			t.Errorf("Encloses(%s, %s) = %v, want %v", c.outer, c.inner, got, c.want)
		}
	}
}

func TestBoundary_IgnoreList(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".H")
	b := NewBoundary(root, nil, []string{"@eaDir", ".Trash-*", "._*", "notes/drafts", "/wip", "2024/*/raw", "$RECYCLE.BIN", ".*x"})
	for rel, want := range map[string]bool{
		"@eaDir":             true,
		"2024/trip/@EADIR/a": true,
		".Trash-1000/a.txt":  true,
		"._IMG_0001.doc":     true,
		"a/._x.txt":          true,
		"notes/drafts/a.txt": true,
		"old/notes/drafts/a": false,
		"wip/a.txt":          true,
		"2024/wip/a.txt":     false,
		"2024/05/raw/a.txt":  true,
		"2024/raw/a.txt":     false,
		"$Recycle.Bin/a.txt": true,
		"Trash/a.txt":        false,
		"a.txt":              false,
		".nsfw/a.txt":        false,
		"..drafts/@eaDir/a":  true,
		"..drafts/a.txt":     false,
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if got := b.Excludes(p); got != want {
			t.Errorf("Excludes(%s) = %v, want %v", rel, got, want)
		}
	}
	if b.Excludes(root) {
		t.Error("the root was matched by its own name")
	}
	err := b.Check(filepath.Join(root, ".Trash-1000", "a.txt"))
	if err == nil || err.Error() != `".Trash-1000" is on the ignore list (.Trash-*)` {
		t.Errorf("Check = %v", err)
	}
	if err := b.Check(filepath.Join(root, "x", "@eaDir")); err == nil || err.Error() != `"x/@eaDir" is on the ignore list` {
		t.Errorf("Check = %v", err)
	}
}

func TestBoundary_FencedListsTheOutermostFencesUnderTheRoot(t *testing.T) {
	root := t.TempDir()
	b := NewBoundary(root, []Fence{
		{Path: filepath.Join(root, "b", ".H"), Owner: "H", Kind: FenceGallery},
		{Path: filepath.Join(root, "b", ".H", "deeper"), Owner: "D", Kind: FenceGallery},
		{Path: filepath.Join(root, "a", ".data"), Kind: FenceData},
		{Path: filepath.Dir(root), Owner: "outer", Kind: FenceGallery},
		{Path: t.TempDir(), Owner: "stock", Kind: FenceGallery},
	}, nil)
	var got []string
	for _, e := range b.Fenced() {
		got = append(got, e.Rel+" ("+e.OwnerName()+")")
	}
	if want := []string{"a/.data (textapp's data folder)", "b/.H (gallery H)"}; !slices.Equal(got, want) {
		t.Errorf("Fenced = %q, want %q", got, want)
	}
}
