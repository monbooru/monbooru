package tags

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/monbooru/monwire/booru"
)

func TestTheSchemaSeedsTheBuiltinCategories(t *testing.T) {
	schema, err := os.ReadFile(filepath.Join("..", "appdb", "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	var seeded []string
	for _, m := range regexp.MustCompile(`\('(\w+)',\s+'#[0-9a-f]{6}', 1\)`).FindAllStringSubmatch(string(schema), -1) {
		seeded = append(seeded, m[1])
	}
	if !slices.Equal(seeded, booru.BuiltinCategories) {
		t.Errorf("schema.sql seeds %v, booru.BuiltinCategories is %v", seeded, booru.BuiltinCategories)
	}
}
