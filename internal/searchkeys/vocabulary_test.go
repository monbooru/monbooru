package searchkeys

import (
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/search/keys"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monwire/booru"
	"github.com/monbooru/monwire/loader"
)

func TestMimeOffersEveryFileType(t *testing.T) {
	var names []string
	for _, ft := range models.FileTypes {
		names = append(names, ft.Name)
	}
	if got := keys.Expansions["mime"]; !slices.Equal(got, names) {
		t.Errorf("mime: offers %v, the file types are %v", got, names)
	}
}

func TestOrdinalKeysAreTheOnesOfferingARange(t *testing.T) {
	for key, vals := range keys.Expansions {
		if got := slices.Contains(vals, ".."); got != keys.IsOrdinal(key) {
			t.Errorf("%s: offers a range %v, ordinal %v", key, got, keys.IsOrdinal(key))
		}
	}
}

func TestEveryOfferedValueBuildsAPredicate(t *testing.T) {
	operators := []string{">=", "<=", ">", "<", "=", ".."}
	for key, vals := range keys.Expansions {
		for _, val := range vals {
			if slices.Contains(operators, val) {
				continue
			}
			b := &search.WhereBuilder{
				RelPresence:         search.RelationPresence{Dup: true, Alt: true, Version: true, Derivative: true, Series: true},
				RelPresenceResolved: true,
				RatingIDs:           map[string]int64{},
				RatingUsage:         map[string]int64{},
				RatingResolved:      true,
				Ext:                 AppExt{LookupBackends: []string{loader.LookupPTR, loader.LookupBooru}},
			}
			for i, level := range booru.RatingLevels {
				b.RatingIDs[level] = int64(i + 1)
				b.RatingUsage[level] = 1
			}
			if got := b.BuildFilterExpr(search.FilterExpr{Key: key, Val: val}); strings.Contains(got, "1=0") {
				t.Errorf("%s:%s is offered but builds %q", key, val, got)
			}
		}
	}
}
