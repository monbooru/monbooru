package gallery

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/core/files"
)

func TestBoundary_FencesTheFolderALinkedGalleryResolvesTo(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "inner")
	mustMkdirAll(t, inner, 0o755)
	link := filepath.Join(t.TempDir(), "h")
	mustSymlink(t, inner, link)
	b := files.NewBoundary(root, []files.Fence{{Path: link, Owner: "H", Kind: files.FenceGallery}}, nil)
	if !b.Excludes(filepath.Join(inner, "a.png")) {
		t.Error("the folder a gallery reaches through a link is not fenced")
	}
}

func TestRemoveOwned_KeepsAFencedFolderAndTheWayToIt(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "sub", ".H")
	mustMkdirAll(t, filepath.Join(inner, "deep"), 0o755)
	mustMkdirAll(t, filepath.Join(root, "other"), 0o755)
	for _, p := range []string{"a.png", "sub/b.png", "other/c.png", "sub/.H/in.png", "sub/.H/deep/d.png"} {
		mustWriteFile(t, filepath.Join(root, filepath.FromSlash(p)), []byte(p), 0o644)
	}
	outside := t.TempDir()
	mustWriteFile(t, filepath.Join(outside, "o.png"), []byte("o"), 0o644)
	mustSymlink(t, outside, filepath.Join(root, "linked"))
	b := files.NewBoundary(root, []files.Fence{{Path: inner, Owner: "H", Kind: files.FenceGallery}}, nil)

	kept, err := files.RemoveOwned(b)
	if err != nil {
		t.Fatalf("RemoveOwned: %v", err)
	}
	if want := []string{"sub/.H"}; !slices.Equal(kept, want) {
		t.Errorf("kept %v, want %v", kept, want)
	}
	for _, p := range []string{"a.png", "sub/b.png", "other", "linked"} {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Errorf("%s survived the wipe", p)
		}
	}
	for _, p := range []string{"sub/.H/in.png", "sub/.H/deep/d.png"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			t.Errorf("fenced %s went: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "o.png")); err != nil {
		t.Errorf("the link was followed: %v", err)
	}
}

func TestRemoveOwnedKeepsAFolderItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses directory permissions")
	}
	root := t.TempDir()
	lost := filepath.Join(root, "lost+found")
	mustMkdirAll(t, lost, 0o755)
	for _, p := range []string{"a.png", "lost+found/inside.png", "z.png"} {
		mustWriteFile(t, filepath.Join(root, filepath.FromSlash(p)), []byte(p), 0o644)
	}
	if err := os.Chmod(lost, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lost, 0o755) })

	kept, err := files.RemoveOwned(files.NewBoundary(root, nil, nil))

	if err != nil {
		t.Fatalf("RemoveOwned: %v", err)
	}
	if want := []string{"lost+found"}; !slices.Equal(kept, want) {
		t.Errorf("kept %v, want %v", kept, want)
	}
	for _, p := range []string{"a.png", "z.png"} {
		if _, err := os.Lstat(filepath.Join(root, p)); !os.IsNotExist(err) {
			t.Errorf("%s survived the wipe", p)
		}
	}
	if err := os.Chmod(lost, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(lost, "inside.png")); err != nil {
		t.Errorf("the unreadable folder lost its file: %v", err)
	}
}

func TestBoundary_CheckSaysWhyAPathIsNotThisGallerys(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, ".H")
	mustMkdirAll(t, inner, 0o755)
	stock := t.TempDir()
	mustSymlink(t, stock, filepath.Join(root, "stock"))
	mustSymlink(t, inner, filepath.Join(root, "l"))
	shared := t.TempDir()
	mustSymlink(t, shared, filepath.Join(root, "shared"))
	b := files.NewBoundary(root, []files.Fence{
		{Path: inner, Owner: "H", Kind: files.FenceGallery},
		{Path: stock, Owner: "stock", Kind: files.FenceGallery},
		{Path: filepath.Join(root, ".monbooru"), Kind: files.FenceData},
	}, nil)

	for _, c := range []struct{ path, want string }{
		{filepath.Join(inner, "a.png"), `".H" belongs to gallery H`},
		{filepath.Join(root, "stock", "new", "a.png"), `"stock" leads into gallery stock`},
		{filepath.Join(root, "l", "a.png"), `"l" leads into gallery H`},
		{filepath.Join(root, ".monbooru", "thumbs"), `".monbooru" is monbooru's data folder`},
	} {
		err := b.Check(c.path)
		if err == nil || err.Error() != c.want {
			t.Errorf("Check(%s) = %v, want %q", c.path, err, c.want)
		}
		if !errors.As(err, new(files.Exclusion)) {
			t.Errorf("Check(%s) answered %T, not an Exclusion", c.path, err)
		}
	}
	for _, p := range []string{filepath.Join(root, "shared", "a.png"), filepath.Join(root, "new", "a.png")} {
		if err := b.Check(p); err != nil {
			t.Errorf("Check(%s) = %v, want nil", p, err)
		}
	}
}

func TestBoundary_IgnoredEntriesAreSkippedAndKept(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"a.png", "._a.png", "trip/@eaDir/t.jpg", "trip/b.png", "photos/drafts/d.png", "photos/e.png"} {
		mustMkdirAll(t, filepath.Join(root, filepath.Dir(filepath.FromSlash(p))), 0o755)
		mustWriteFile(t, filepath.Join(root, filepath.FromSlash(p)), []byte(p), 0o644)
	}
	b := files.NewBoundary(root, nil, []string{"@eaDir", "._*", "photos/drafts"})

	if got, want := walkedFilesIn(t, b), []string{"a.png", "photos/e.png", "trip/b.png"}; !slices.Equal(got, want) {
		t.Errorf("walked %v, want %v", got, want)
	}
	kept, err := files.RemoveOwned(b)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(kept)
	if want := []string{"._a.png", "photos/drafts", "trip/@eaDir"}; !slices.Equal(kept, want) {
		t.Errorf("kept %v, want %v", kept, want)
	}
}

func TestSameFolder(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	mustMkdirAll(t, real, 0o755)
	link := filepath.Join(root, "link")
	mustSymlink(t, real, link)
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{real, real + "/", true},
		{real, link, true},
		{real, filepath.Join(real, "sub"), false},
		{real, root, false},
	} {
		if got := files.SameFolder(c.a, c.b); got != c.want {
			t.Errorf("SameFolder(%s, %s) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
