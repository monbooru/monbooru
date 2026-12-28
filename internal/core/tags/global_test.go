package tags

import (
	"slices"
	"testing"
)

func TestGlobalTagsInTheListingAndTheCleanup(t *testing.T) {
	database, svc := setupTestDB(t)
	shared, err := svc.GetOrCreateTag("animation", svc.generalCatID)
	if err != nil {
		t.Fatal(err)
	}
	local, err := svc.GetOrCreateTag("watercolor", svc.generalCatID)
	if err != nil {
		t.Fatal(err)
	}
	alias, err := svc.CreateAlias("anime", svc.generalCatID, shared.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Write.Exec(`UPDATE tags SET is_global = 1 WHERE id = ?`, shared.ID); err != nil {
		t.Fatal(err)
	}

	ids := func(scope string) []int64 {
		t.Helper()
		got, err := svc.ListTagIDs(TagFilter{Scope: scope, Type: "all", ShowZero: true, CategoryID: &svc.generalCatID})
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		return got
	}
	if got, want := ids("global"), []int64{shared.ID, alias.ID}; !slices.Equal(got, want) {
		t.Errorf("global scope = %v, want the tag and its alias %v", got, want)
	}
	if got, want := ids("local"), []int64{local.ID}; !slices.Equal(got, want) {
		t.Errorf("local scope = %v, want %v", got, want)
	}

	for id, want := range map[int64]bool{shared.ID: true, alias.ID: true, local.ID: false} {
		got, err := svc.GetTag(id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Global != want {
			t.Errorf("tag %s Global = %v, want %v", got.Name, got.Global, want)
		}
	}

	if _, err := database.Write.Exec(`DELETE FROM tags WHERE id = ?`, alias.ID); err != nil {
		t.Fatal(err)
	}
	plain, kept, err := svc.UnusedTags()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(kept, shared.ID) || slices.Contains(plain, shared.ID) {
		t.Errorf("an unused global tag: plain %v, kept %v; want it kept", plain, kept)
	}
	if !slices.Contains(plain, local.ID) {
		t.Errorf("an unused local tag is not in plain %v", plain)
	}
}

func TestTagResetScope_LeavesOutWhatGlobalTagsHold(t *testing.T) {
	database, svc := setupTestDB(t)
	_, _, _, aliases0, implications0, err := svc.TagResetScope()
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name string) int64 {
		t.Helper()
		tag, err := svc.GetOrCreateTag(name, svc.generalCatID)
		if err != nil {
			t.Fatal(err)
		}
		return tag.ID
	}
	shared, also, local := mk("animation"), mk("cartoon"), mk("watercolor")
	for name, canon := range map[string]int64{"anime": shared, "aquarelle": local} {
		if _, err := svc.CreateAlias(name, svc.generalCatID, canon); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]int64{{shared, also}, {shared, local}, {local, also}} {
		if _, err := svc.AddImplication(pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.Write.Exec(`UPDATE tags SET is_global = 1 WHERE id IN (?, ?)`, shared, also); err != nil {
		t.Fatal(err)
	}

	_, _, global, aliases, implications, err := svc.TagResetScope()
	if err != nil {
		t.Fatal(err)
	}
	if len(global) != 2 {
		t.Errorf("global tags = %v, want the two", global)
	}
	if got := aliases - aliases0; got != 1 {
		t.Errorf("aliases to delete = %d, want 1: the one on a global tag stays", got)
	}
	if got := implications - implications0; got != 2 {
		t.Errorf("implications to delete = %d, want 2: the one between two global tags stays", got)
	}
}
