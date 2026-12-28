package galleryext

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/monwire/plugin"
)

func loggedGallery(t *testing.T) *gallery.Gallery {
	t.Helper()
	cx := openTestGallery(t)
	for i := range 3 {
		name := fmt.Sprintf("%d.png", i)
		seedRow(t, cx, name, []byte(name), false)
	}
	if err := cx.DB.SetEventTypes(plugin.Monbooru.Events); err != nil {
		t.Fatal(err)
	}
	return cx
}

func wantEvents(t *testing.T, cx *gallery.Gallery, what string, want ...string) {
	t.Helper()
	got, err := db.QueryStrings(cx.DB.Read, `SELECT type || ' ' || COALESCE(image_id, '-') || ' ' || COALESCE(source, '-') || ' ' || data FROM events ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, cx.DB.Write, `DELETE FROM events`)
	if !slices.Equal(got, want) {
		t.Errorf("%s wrote\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestEvents_OfCollections(t *testing.T) {
	cx := loggedGallery(t)
	as := cx.As("ci")
	must(t, as.Edit(func(d *db.DB) error { return collections.AddCollectionToImages(d, []int64{1, 2}, "Old") }))
	wantEvents(t, cx, "a new collection",
		`collection.created - ci {"id":1,"name":"Old"}`,
		`collection.members - ci {"id":1,"name":"Old","ids":[1]}`,
		`collection.members - ci {"id":1,"name":"Old","ids":[2]}`)

	_, _, err := as.RenameCollection(context.Background(), nil, []int64{1, 2}, "Old", "New")
	must(t, err)
	wantEvents(t, cx, "a rename", `collection.renamed - ci {"id":1,"name":"New","from":"Old"}`)
	_, _, err = cx.RenameCollection(context.Background(), nil, []int64{1, 2}, "New", "new")
	must(t, err)
	wantEvents(t, cx, "a recase", `collection.renamed - - {"id":1,"name":"new","from":"New"}`)

	must(t, collections.RenameCollectionMembership(cx.DB, 2, "new", "Part", nil))
	wantEvents(t, cx, "a split",
		`collection.members - - {"id":1,"name":"new","ids":[2],"removed":true}`,
		`collection.created - - {"id":2,"name":"Part"}`,
		`collection.members - - {"id":2,"name":"Part","ids":[2]}`)

	_, _, err = cx.RenameCollection(context.Background(), nil, []int64{2}, "Part", "new")
	must(t, err)
	wantEvents(t, cx, "a merge",
		`collection.members - - {"id":2,"name":"Part","ids":[2],"removed":true}`,
		`collection.members - - {"id":1,"name":"new","ids":[2]}`,
		`collection.dissolved - - {"id":2,"name":"Part"}`)

	_, _, err = cx.DissolveCollection(context.Background(), nil, []int64{1, 2}, "new")
	must(t, err)
	wantEvents(t, cx, "a dissolve",
		`collection.members - - {"id":1,"name":"new","ids":[1],"removed":true}`,
		`collection.members - - {"id":1,"name":"new","ids":[2],"removed":true}`,
		`collection.dissolved - - {"id":1,"name":"new"}`)
}

func TestEvents_OfACancelledCollectionRename(t *testing.T) {
	cx := openTestGallery(t)
	ids, id := seedCollection(t, cx, "Old", gallery.CollectionChunk+1)
	must(t, cx.DB.SetEventTypes([]string{plugin.EventCollectionCreated, plugin.EventCollectionRenamed, plugin.EventCollectionMembers}))
	_, cancelled, err := cx.RenameCollection(&afterFirstChunk{Context: context.Background()}, jobs.NewManager(), ids, "Old", "New")
	if !cancelled || err != nil {
		t.Fatalf("rename = %v, %v", cancelled, err)
	}
	wantEvents(t, cx, "a rename cut short",
		fmt.Sprintf(`collection.renamed - - {"id":%d,"name":"New","from":"Old"}`, id),
		fmt.Sprintf(`collection.created - - {"id":%d,"name":"Old"}`, id+1))
}

func TestEvents_OfTagOperationsAreOneEach(t *testing.T) {
	cx := loggedGallery(t)
	tag := func(name string) int64 {
		t.Helper()
		got, err := cx.TagSvc.GetOrCreateTag(name, cx.GeneralCategoryID)
		must(t, err)
		return got.ID
	}
	cat, kitty, animal := tag("cat"), tag("kitty"), tag("animal")
	for _, id := range []int64{1, 2} {
		_, err := cx.TagSvc.AddTagsToOneImage(id, []int64{kitty}, "")
		must(t, err)
	}
	wantEvents(t, cx, "two adds",
		`image.tags 1 - {"tag":"kitty","category":"general","added":true}`,
		`image.tags 2 - {"tag":"kitty","category":"general","added":true}`)

	as := cx.As("ci").TagSvc
	must(t, as.MergeTags(kitty, cat))
	wantEvents(t, cx, "a merge", fmt.Sprintf(`tag.merged - ci {"id":%d,"name":"cat","category":"general","merged":{"id":%d,"name":"kitty","category":"general"},"count":2}`, cat, kitty))

	_, err := as.AddImplication(cat, animal)
	must(t, err)
	_, err = as.PropagateImplication(context.Background(), cat, nil)
	must(t, err)
	wantEvents(t, cx, "an implication", fmt.Sprintf(`tag.implied - ci {"id":%d,"name":"cat","category":"general","implied":{"id":%d,"name":"animal","category":"general"}}`, cat, animal))
	must(t, as.RemoveImplication(cat, animal))
	_, err = as.SweepImplicationRemoval(context.Background(), cat, []int64{animal}, nil)
	must(t, err)
	wantEvents(t, cx, "its removal", fmt.Sprintf(`tag.implied - ci {"id":%d,"name":"cat","category":"general","implied":{"id":%d,"name":"animal","category":"general"},"removed":true}`, cat, animal))

	must(t, cx.TagSvc.RenameTag(cat, "felis"))
	must(t, cx.TagSvc.RenameTag(cat, "felis"))
	wantEvents(t, cx, "a rename", fmt.Sprintf(`tag.renamed - - {"id":%d,"name":"felis","category":"general","from":{"name":"cat","category":"general"}}`, cat))
	artist, _, err := tags.CategoryIDByName(cx.DB, "artist")
	must(t, err)
	must(t, cx.TagSvc.ChangeTagCategory(cat, artist))
	wantEvents(t, cx, "a move to a category", fmt.Sprintf(`tag.renamed - - {"id":%d,"name":"felis","category":"artist","from":{"name":"felis","category":"general"}}`, cat))

	alias, err := cx.TagSvc.CreateAlias("puss", cx.GeneralCategoryID, cat)
	must(t, err)
	wantEvents(t, cx, "an alias", fmt.Sprintf(`tag.aliased - - {"id":%d,"name":"felis","category":"artist","alias":{"id":%d,"name":"puss","category":"general"}}`, cat, alias.ID))

	must(t, cx.TagSvc.DeleteTag(cat))
	wantEvents(t, cx, "a delete", fmt.Sprintf(`tag.deleted - - {"id":%d,"name":"felis","category":"artist","count":2}`, cat))
}

func TestEvents_OfRelations(t *testing.T) {
	cx := loggedGallery(t)
	rel := cx.As("ci").RelationsSvc
	must(t, rel.AddDuplicate(1, 2))
	wantEvents(t, cx, "a pair of duplicates", `relation.changed - ci {"kind":"duplicate","ids":[2,1]}`)
	must(t, rel.AddDuplicate(1, 3))
	wantEvents(t, cx, "a third", `relation.changed - ci {"kind":"duplicate","ids":[3,1,2]}`)
	must(t, rel.RemoveDupMember(3))
	wantEvents(t, cx, "the third leaving", `relation.changed - ci {"kind":"duplicate","ids":[3,1,2],"removed":true}`)
	must(t, rel.RemoveDupMember(2))
	wantEvents(t, cx, "the pair dissolved", `relation.changed - ci {"kind":"duplicate","ids":[1,2],"removed":true}`)

	for _, tc := range []struct {
		kind        string
		add, remove func() error
		ids         string
	}{
		{"alternate", func() error { return rel.AddAlternate(1, 2) }, func() error { return rel.RemoveAltMember(1) }, ""},
		{"version", func() error { return rel.AddVersionEdge(1, 2) }, func() error { return rel.RemoveVersionEdge(1, 2) }, "[1,2]"},
		{"derivative", func() error { return rel.AddDerivativeEdge(1, 2) }, func() error { return rel.RemoveDerivativeEdge(1, 2) }, "[1,2]"},
		{"not_related", func() error { return rel.AddNotRelated(2, 1) }, func() error { return rel.RemoveNotRelated(1, 2) }, "[1,2]"},
	} {
		added, removed := tc.ids, tc.ids
		if tc.ids == "" {
			added, removed = "[2,1]", "[1,2]"
		}
		must(t, tc.add())
		wantEvents(t, cx, tc.kind, `relation.changed - ci {"kind":"`+tc.kind+`","ids":`+added+`}`)
		must(t, tc.remove())
		wantEvents(t, cx, "no more "+tc.kind, `relation.changed - ci {"kind":"`+tc.kind+`","ids":`+removed+`,"removed":true}`)
	}

	must(t, rel.AddVersionEdge(1, 2))
	must(t, collections.AddCollectionToImages(cx.DB, []int64{2, 3}, "Set"))
	mustExec(t, cx.DB.Write, `DELETE FROM events`)
	mustDelete(t, cx, []int64{2}, gallery.DeleteOptions{})
	var sha string
	must(t, cx.DB.Read.QueryRow(`SELECT COALESCE(MAX(json_extract(data, '$.sha256')), '') FROM events WHERE type = 'image.deleted'`).Scan(&sha))
	wantEvents(t, cx, "an image deleted", `image.deleted 2 - {"path":"`+cx.GalleryPath+`/1.png","sha256":"`+sha+`"}`)
}
