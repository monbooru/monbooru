package search

import (
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/core/search/keys"
)

func TestEveryKeywordHasAFilterBuilder(t *testing.T) {
	var built []string
	for k := range filterKeys {
		if k != "system" {
			built = append(built, k)
		}
	}
	slices.Sort(built)
	want := slices.Sorted(slices.Values(keys.Keywords()))
	if !slices.Equal(built, want) {
		t.Errorf("filter builders %v, keywords %v", built, want)
	}
}
