package galleryext

import (
	"context"
	"fmt"
	"testing"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/jobs"
)

func seedCollection(t *testing.T, cx *gallery.Gallery, name string, n int) (ids []int64, collection int64) {
	t.Helper()
	for i := range n {
		file := fmt.Sprintf("%s%d.png", name, i)
		ids = append(ids, seedRow(t, cx, file, []byte(file), false))
	}
	if err := collections.AddCollectionToImages(cx.DB, ids, name); err != nil {
		t.Fatal(err)
	}
	return ids, collectionID(t, cx, name)
}

func collectionID(t *testing.T, cx *gallery.Gallery, name string) int64 {
	t.Helper()
	var id int64
	if err := cx.DB.Read.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM collections WHERE name = ?`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRenameCollection_KeepsTheID(t *testing.T) {
	cx := openTestGallery(t)
	ids, id := seedCollection(t, cx, "Old", 3)
	n, cancelled, err := cx.RenameCollection(context.Background(), nil, ids, "Old", "New")
	if n != 3 || cancelled || err != nil {
		t.Fatalf("rename = %d, %v, %v", n, cancelled, err)
	}
	if got := collectionID(t, cx, "New"); got != id {
		t.Errorf("New has id %d, want %d", got, id)
	}
	if got := collectionID(t, cx, "Old"); got != 0 {
		t.Errorf("Old is still there as %d", got)
	}
	if _, _, err := cx.RenameCollection(context.Background(), nil, ids, "New", "NEW"); err != nil {
		t.Fatal(err)
	}
	list, err := collections.ListCollections(cx.DB, "", "", 10, 0, item.RankCeiling{})
	if err != nil || len(list) != 1 || list[0].ID != id || list[0].Name != "NEW" || list[0].Count != 3 {
		t.Errorf("after a recase the list = %+v, %v", list, err)
	}
}

func TestRenameCollection_AMergeKeepsTheTargetsID(t *testing.T) {
	cx := openTestGallery(t)
	ids, _ := seedCollection(t, cx, "Old", 2)
	_, target := seedCollection(t, cx, "Target", 1)
	if _, _, err := cx.RenameCollection(context.Background(), nil, ids, "Old", "target"); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, cx.DB, "collections"); got != 1 || collectionID(t, cx, "Target") != target {
		t.Errorf("%d collections, Target as %d; want one, as %d", got, collectionID(t, cx, "Target"), target)
	}
}

func TestRenameCollection_ACancelSplits(t *testing.T) {
	cx := openTestGallery(t)
	ids, id := seedCollection(t, cx, "Old", gallery.CollectionChunk+1)

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if n, cancelled, err := cx.RenameCollection(gone, nil, ids, "Old", "New"); n != 0 || !cancelled || err != nil {
		t.Fatalf("rename = %d, %v, %v", n, cancelled, err)
	}
	if collectionID(t, cx, "Old") != id || collectionID(t, cx, "New") != 0 {
		t.Error("a rename cancelled before its first member did not leave the collection as it was")
	}

	half := &afterFirstChunk{Context: context.Background()}
	if n, cancelled, err := cx.RenameCollection(half, jobs.NewManager(), ids, "Old", "New"); n != gallery.CollectionChunk || !cancelled || err != nil {
		t.Fatalf("rename = %d, %v, %v", n, cancelled, err)
	}
	if got := collectionID(t, cx, "New"); got != id {
		t.Errorf("New has id %d, want %d", got, id)
	}
	if got := collectionID(t, cx, "Old"); got == 0 || got == id {
		t.Errorf("the member left behind is in %d, want a new id", got)
	}
}

type afterFirstChunk struct {
	context.Context
	asked int
}

func (c *afterFirstChunk) Err() error {
	if c.asked++; c.asked > 1 {
		return context.Canceled
	}
	return nil
}

func TestDissolveCollection_EndsTheID(t *testing.T) {
	cx := openTestGallery(t)
	ids, _ := seedCollection(t, cx, "Gone", 2)
	if _, _, err := cx.DissolveCollection(context.Background(), nil, ids, "Gone"); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, cx.DB, "collections"); got != 0 {
		t.Errorf("%d collections left", got)
	}
}
