package searchkeys

import (
	"testing"

	"github.com/monbooru/monbooru/internal/core/search"
)

func TestSavedSearches_RoundTripAndRefuseATakenName(t *testing.T) {
	database, _ := setupSearchDB(t)
	for _, name := range []string{"zeta", "alpha"} {
		if err := search.SaveSearch(database, search.SavedSearch{Name: name, Query: "tag", Sort: "newest", Order: "desc", Seed: "7"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := search.SaveSearch(database, search.SavedSearch{Name: "alpha", Query: "other"}); err == nil {
		t.Error("a taken name overwrote its saved search")
	}
	got, err := search.SavedSearches(database)
	if err != nil || len(got) != 2 || got[0].Name != "alpha" || got[0].Seed != "7" || got[1].Name != "zeta" {
		t.Fatalf("saved searches = %+v (%v), want alpha then zeta", got, err)
	}
	if err := search.DeleteSavedSearch(database, got[0].ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := search.SavedSearches(database); len(left) != 1 || left[0].Name != "zeta" {
		t.Errorf("after the delete = %+v, want only zeta", left)
	}
}
