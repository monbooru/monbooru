package tags

import (
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/core/search/keys"
	"github.com/monbooru/monwire/booru"
)

func TestRatingLevelsAgreeEverywhere(t *testing.T) {
	if got := keys.Expansions["rating"]; !slices.Equal(got, booru.RatingLevels) {
		t.Errorf("rating: offers %v, want %v", got, booru.RatingLevels)
	}
	for file, pattern := range map[string]string{
		"../appdb/schema.sql":  `\('(\w+)',\s+\(SELECT id FROM tag_categories WHERE name = 'rating'\)\)`,
		"../appdb/appsteps.go": `WHEN '(\w+)' THEN \d`,
	} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(string(src), -1) {
			names = append(names, m[1])
		}
		if !slices.Equal(names, booru.RatingLevels) {
			t.Errorf("%s spells the ratings %v, want %v", file, names, booru.RatingLevels)
		}
	}
}
