package search

import (
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
)

func categoryID(t *testing.T, database *db.DB, name string) int64 {
	t.Helper()
	var id int64
	if err := database.Read.QueryRow(`SELECT id FROM tag_categories WHERE name = ?`, name).Scan(&id); err != nil {
		t.Fatalf("category %q: %v", name, err)
	}
	return id
}

func insertTag(t *testing.T, database *db.DB, name string, categoryID int64, usage int) int64 {
	t.Helper()
	var id int64
	if err := database.Write.QueryRow(`INSERT INTO tags (name, category_id, usage_count) VALUES (?, ?, ?) RETURNING id`, name, categoryID, usage).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func wantNotIn(t *testing.T, haystack, unwanted string) {
	t.Helper()
	if strings.Contains(haystack, unwanted) {
		t.Errorf("unexpected %q in %q", unwanted, haystack)
	}
}

func TestPickAndDriverTag_SingleWildcard(t *testing.T) {
	database := openCountsTestDB(t)
	generalID := categoryID(t, database, "general")
	mustExec(t, database, `INSERT INTO tags (name, category_id, usage_count) VALUES ('blue_eyes', ?, 12), ('blue_hair', ?, 7), ('red_hair',  ?, 5)`, generalID, generalID, generalID)

	legs, ok := PickAndDriverTag(database, TagExpr{Tag: "blue", Wildcard: "prefix"}, false)
	if !ok {
		t.Fatal("single wildcard should engage the driver")
	}
	if len(legs) != 1 {
		t.Fatalf("legs = %d, want 1 single-leaf path", len(legs))
	}
	leaf0, ok0 := legs[0].leaf.(TagExpr)
	if !ok0 || leaf0.Tag != "blue" || leaf0.Wildcard != "prefix" {
		t.Errorf("driver leaf = %+v, want TagExpr{blue, prefix}", legs[0].leaf)
	}
	if len(legs[0].ids) != 2 {
		t.Errorf("driver canonicals = %d, want 2 (blue_eyes + blue_hair)", len(legs[0].ids))
	}
}

func TestPickAndDriverTag_SingleLiteralStillSkips(t *testing.T) {
	database := openCountsTestDB(t)
	generalID := categoryID(t, database, "general")
	mustExec(t, database, `INSERT INTO tags (name, category_id, usage_count) VALUES ('alpha',   ?, 5), ('popular', ?, ?)`, generalID, generalID, AndDriverThreshold+10)
	if _, ok := PickAndDriverTag(database, TagExpr{Tag: "alpha"}, false); ok {
		t.Error("single literal at root should not engage the driver under indexed sort")
	}
	if _, ok := PickAndDriverTag(database, TagExpr{Tag: "alpha"}, true); !ok {
		t.Error("single literal at root should engage the driver under random sort")
	}
	if _, ok := PickAndDriverTag(database, TagExpr{Tag: "popular"}, true); !ok {
		t.Error("popular single literal under random sort should still engage the driver")
	}
}

func TestPickAndDriverTag_PopularIntersect(t *testing.T) {
	database := openCountsTestDB(t)
	generalID := categoryID(t, database, "general")
	mustExec(t, database, `INSERT INTO tags (name, category_id, usage_count) VALUES ('a_pop',  ?, ?), ('b_pop',  ?, ?), ('c_pop',  ?, ?), ('d_rare', ?, 5)`, generalID, AndDriverThreshold+10, generalID, AndDriverThreshold+20, generalID, AndDriverThreshold+30, generalID)

	popular := AndExpr{
		Left: AndExpr{
			Left:  TagExpr{Tag: "a_pop"},
			Right: TagExpr{Tag: "b_pop"},
		},
		Right: TagExpr{Tag: "c_pop"},
	}
	legs, ok := PickAndDriverTag(database, popular, false)
	if !ok {
		t.Fatal("popular 3-AND should engage the driver via INTERSECT")
	}
	if len(legs) != 2 {
		t.Errorf("legs = %d, want 2 (cap at the two least-popular leaves)", len(legs))
	}
	picked := map[string]bool{}
	for _, l := range legs {
		tl, ok := l.leaf.(TagExpr)
		if !ok {
			t.Fatalf("leg leaf = %T, want TagExpr", l.leaf)
		}
		picked[tl.Tag] = true
	}
	if !picked["a_pop"] || !picked["b_pop"] {
		t.Errorf("picked = %v, want {a_pop, b_pop} (least-popular pair)", picked)
	}
	if picked["c_pop"] {
		t.Errorf("c_pop is the most popular leaf and should fall through to correlated EXISTS")
	}

	mixed := AndExpr{
		Left:  popular,
		Right: TagExpr{Tag: "d_rare"},
	}
	legs2, ok := PickAndDriverTag(database, mixed, false)
	if !ok {
		t.Fatal("rare-tag-wins shape should engage the single-leg driver")
	}
	if len(legs2) != 1 {
		t.Fatalf("legs = %d, want 1 single-leg path on the rare leaf", len(legs2))
	}
	tl2, ok2 := legs2[0].leaf.(TagExpr)
	if !ok2 || tl2.Tag != "d_rare" {
		t.Errorf("driver leaf = %+v, want TagExpr{d_rare}", legs2[0].leaf)
	}
}

func TestPickAndDriverTag_CategoryQualifiedFilterAtRoot(t *testing.T) {
	database := openCountsTestDB(t)
	charID := categoryID(t, database, "character")
	mikuID := insertTag(t, database, "miku", charID, 12)

	filt := FilterExpr{Key: "character", Val: "miku"}
	if _, ok := PickAndDriverTag(database, filt, false); ok {
		t.Error("single FilterExpr at root should not engage the driver under indexed sort")
	}
	legs, ok := PickAndDriverTag(database, filt, true)
	if !ok {
		t.Fatal("single FilterExpr at root should engage the driver under allowSingleLiteral")
	}
	if len(legs) != 1 {
		t.Fatalf("legs = %d, want 1", len(legs))
	}
	fl, isFilter := legs[0].leaf.(FilterExpr)
	if !isFilter || fl.Key != "character" || fl.Val != "miku" {
		t.Errorf("driver leaf = %+v, want FilterExpr{character:miku}", legs[0].leaf)
	}
	if len(legs[0].ids) != 1 || legs[0].ids[0] != mikuID {
		t.Errorf("driver ids = %v, want [%d]", legs[0].ids, mikuID)
	}
}

func TestApplyAndDriver_IntersectSQL(t *testing.T) {
	legs := []AndDriverLeg{
		{leaf: TagExpr{Tag: "a"}, ids: []int64{1, 2}},
		{leaf: TagExpr{Tag: "b"}, ids: []int64{3, 4, 5}},
	}
	where, args := applyAndDriver("", nil, legs)
	wantPrefix := "i.id IN (SELECT image_id FROM image_tags WHERE tag_id IN (1,2) INTERSECT SELECT image_id FROM image_tags WHERE tag_id IN (3,4,5))"
	if where != wantPrefix {
		t.Errorf("multi-leg SQL = %q, want %q", where, wantPrefix)
	}
	if len(args) != 0 {
		t.Errorf("args len = %d, want 0", len(args))
	}

	single := []AndDriverLeg{{leaf: TagExpr{Tag: "a"}, ids: []int64{1, 2}}}
	whereSingle, _ := applyAndDriver("", nil, single)
	wantNotIn(t, whereSingle, "INTERSECT")
}
