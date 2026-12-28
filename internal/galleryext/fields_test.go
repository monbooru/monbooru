package galleryext

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monwire/loader"
)

func TestFieldWrites_DropTheCachedSearches(t *testing.T) {
	cx := openTestGallery(t)
	id := seedRow(t, cx, "a.png", []byte("a"), false)
	q := search.Query{Cached: true, Text: "fav:true", Sort: "newest", Order: "desc"}
	for name, write := range map[string]func() error{
		"ToggleFlag":         func() error { _, err := cx.ToggleFlag(id, item.FlagFavorited); return err },
		"ToggleFlags":        func() error { return cx.ToggleFlags([]int64{id}, item.FlagInbox) },
		"SetFlag":            func() error { return cx.SetFlag([]int64{id}, item.FlagFavorited, true) },
		"SetScheduledLookup": func() error { return SetScheduledLookup(cx, []int64{id}, []string{loader.LookupPTR}, false) },
		"SetDimensions":      func() error { return SetDimensions(context.Background(), cx, id, 4, 3) },
	} {
		cx.Cache.Seed(q, []int64{id})
		if err := write(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, cached := search.PageOf(cx.Source(), q, id, 1); cached {
			t.Errorf("%s left the gallery's cached searches in place", name)
		}
	}
}

func TestStoreMD5_DropsTheCachesOnlyWhenItStored(t *testing.T) {
	cx := openTestGallery(t)
	stored := seedRow(t, cx, "a.png", []byte("a"), false)
	unreadable := seedRow(t, cx, "gone.png", nil, false)
	q := search.Query{Cached: true, Text: "-md5:", Sort: "newest", Order: "desc"}
	for id, wantDropped := range map[int64]bool{unreadable: false, stored: true} {
		cx.Cache.Seed(q, []int64{stored, unreadable})
		_, err := cx.StoreMD5(context.Background(), id)
		if (err == nil) != wantDropped {
			t.Fatalf("image %d: StoreMD5 err = %v", id, err)
		}
		if _, cached := search.PageOf(cx.Source(), q, id, 1); cached == wantDropped {
			t.Errorf("image %d: cached searches kept = %v, want %v", id, cached, !wantDropped)
		}
	}
}

func TestEdit_DropsTheCachesWhateverTheWriteReturned(t *testing.T) {
	cx := openTestGallery(t)
	id := seedRow(t, cx, "a.png", []byte("a"), false)
	q := search.Query{Cached: true, Sort: "newest", Order: "desc"}
	failed := errors.New("failed half-way")
	for _, want := range []error{nil, failed} {
		cx.Cache.Seed(q, []int64{id})
		if err := cx.Edit(func(*db.DB) error { return want }); err != want {
			t.Fatalf("Edit returned %v, want %v", err, want)
		}
		if _, cached := search.PageOf(cx.Source(), q, id, 1); cached {
			t.Errorf("an edit returning %v left the cached searches in place", want)
		}
	}
}

func TestPlaceImage_RefreshesTheFolderTree(t *testing.T) {
	cx := openTestGallery(t)
	id := seedRow(t, cx, "a.png", []byte("a"), false)
	if _, err := cx.FolderTree(); err != nil {
		t.Fatal(err)
	}
	folder := "sub"
	if _, err := cx.PlaceImage(id, &folder, nil); err != nil {
		t.Fatal(err)
	}
	tree, err := cx.FolderTree()
	if err != nil {
		t.Fatal(err)
	}
	if len(tree) != 1 || !slices.ContainsFunc(tree[0].Children, func(n files.FolderNode) bool { return n.Path == folder }) {
		t.Errorf("the folder tree %+v lacks the folder the image moved to", tree)
	}
}

func TestInvalidatePhashMissing_KeepsTheFolderTree(t *testing.T) {
	cx := openTestGallery(t)
	seedRow(t, cx, "a.png", []byte("a"), false)
	if _, err := cx.FolderTree(); err != nil {
		t.Fatal(err)
	}
	before := cx.FolderTreeAll.Load()
	invalidatePhashMissing(cx)
	if _, err := cx.FolderTree(); err != nil {
		t.Fatal(err)
	}
	if cx.FolderTreeAll.Load() != before {
		t.Error("the phash drop rebuilt the folder tree")
	}
}

func TestWarmCaches_LeavesTheFolderTreeUnread(t *testing.T) {
	cx := openTestGallery(t)
	seedRow(t, cx, "a.png", []byte("a"), false)
	cx.WarmCaches()
	if cx.FolderTreeAll.Load() != nil {
		t.Error("warming the caches read the folder tree")
	}
}

func TestRecomputePhash_FeedsTheTreeAndTheMissingCount(t *testing.T) {
	cx := openTestGallery(t)
	res, err := land(t, cx, "a.png", pngBytes(t, 70), gallery.LandSpec{Origin: "upload"})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Image.ID
	mustExec(t, cx.DB.Write, `UPDATE images SET phash = NULL WHERE id = ?`, id)
	invalidatePhashMissing(cx)
	if n, err := PhashMissingUnder(cx, nil); err != nil || n != 1 {
		t.Fatalf("test premise broken: %d missing (%v), want 1", n, err)
	}
	if err := own(cx).bkTree.EnsureBuilt(cx.DB); err != nil {
		t.Fatal(err)
	}
	h, err := RecomputePhash(context.Background(), cx, id)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := PhashMissingUnder(cx, nil); err != nil || n != 0 {
		t.Errorf("missing after the recompute = %d (%v), want 0", n, err)
	}
	if ids, _ := own(cx).bkTree.SearchWithinDistance(h, 0); !slices.Contains(ids, id) {
		t.Errorf("the built tree lacks image %d: %v", id, ids)
	}
}

func TestRecomputePhash_DropsCachedSearches(t *testing.T) {
	cx := openTestGallery(t)
	res, err := land(t, cx, "a.png", pngBytes(t, 75), gallery.LandSpec{Origin: "upload"})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Image.ID
	mustExec(t, cx.DB.Write, `UPDATE images SET phash = NULL WHERE id = ?`, id)
	q := search.Query{Cached: true, Text: "-phash:", Sort: "newest", Order: "desc"}
	cx.Cache.Seed(q, []int64{id})

	if _, err := RecomputePhash(context.Background(), cx, id); err != nil {
		t.Fatal(err)
	}
	if _, cached := search.PageOf(cx.Source(), q, id, 1); cached {
		t.Error("the recompute left the gallery's cached searches in place")
	}
}

func TestBackfillPhashes_DropsTheMissingCountAndTheBuiltTree(t *testing.T) {
	cx := openTestGallery(t)
	res, err := land(t, cx, "a.png", pngBytes(t, 80), gallery.LandSpec{Origin: "upload"})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, cx.DB.Write, `UPDATE images SET phash = NULL WHERE id = ?`, res.Image.ID)
	invalidatePhashMissing(cx)
	if n, err := PhashMissingUnder(cx, nil); err != nil || n != 1 {
		t.Fatalf("test premise broken: %d missing (%v), want 1", n, err)
	}
	if err := own(cx).bkTree.EnsureBuilt(cx.DB); err != nil {
		t.Fatal(err)
	}
	if _, updated, err := BackfillPhashes(context.Background(), cx, nil); err != nil || updated != 1 {
		t.Fatalf("backfill updated %d (%v), want 1", updated, err)
	}
	if n, err := PhashMissingUnder(cx, nil); err != nil || n != 0 {
		t.Errorf("missing after the backfill = %d (%v), want 0", n, err)
	}
	if own(cx).bkTree.Built() {
		t.Error("the tree built before the backfill was kept")
	}
}

func TestSetPluginData_DropsTheCachesOncePerCall(t *testing.T) {
	cx := openTestGallery(t)
	values := map[int64]item.DataValue{}
	for i := range 1000 {
		score := float64(i)
		mustExec(t, cx.DB.Write, `INSERT INTO images (id, sha256, canonical_path, file_type, file_size) VALUES (?, ?, ?, 'png', 1)`, i+1, i, i)
		values[int64(i+1)] = item.DataValue{Num: &score}
	}
	before := cx.CacheGen.Load()
	if n, err := cx.SetPluginData("quality", "score", values); n != 1000 || err != nil {
		t.Fatalf("SetPluginData = %d, %v", n, err)
	}
	if got := cx.CacheGen.Load() - before; got != 1 {
		t.Errorf("1000 values dropped the caches %d times, want once", got)
	}
}
