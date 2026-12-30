package searchkeys

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/search"
)

func seedWalkFixture(t *testing.T, database *db.DB) {
	t.Helper()
	tx, err := database.Write.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	tag := func(name, category string) int64 {
		var id int64
		if err := tx.QueryRow(
			`INSERT INTO tags (name, category_id) SELECT ?, id FROM tag_categories WHERE name = ? RETURNING id`, name, category,
		).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b, c, x := tag("walk_a", "general"), tag("walk_b", "general"), tag("walk_c", "general"), tag("walk_x", "character")
	if _, err := tx.Exec(`INSERT INTO tags (name, category_id, is_alias, canonical_tag_id) SELECT 'walk_d', category_id, 1, id FROM tags WHERE id = ?`, a); err != nil {
		t.Fatal(err)
	}
	var general, explicit int64
	for name, id := range map[string]*int64{"general": &general, "explicit": &explicit} {
		if err := tx.QueryRow(`SELECT t.id FROM tags t JOIN tag_categories tc ON tc.id = t.category_id WHERE tc.name = 'rating' AND t.name = ?`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 90; i++ {
		var imgID int64
		if err := tx.QueryRow(
			`INSERT INTO images (sha256, canonical_path, file_type, file_size, width, is_missing) VALUES (?, ?, 'png', 100, ?, ?) RETURNING id`,
			fmt.Sprintf("walk%03d", i), fmt.Sprintf("/gallery/walk%03d.png", i), 10+i%20, i%17 == 0,
		).Scan(&imgID); err != nil {
			t.Fatal(err)
		}
		rating := general
		if i%6 == 0 {
			rating = explicit
		}
		on := []int64{rating}
		for _, s := range []struct {
			every int
			tag   int64
		}{{2, a}, {3, b}, {5, c}, {4, x}} {
			if i%s.every == 0 {
				on = append(on, s.tag)
			}
		}
		for _, tagID := range on {
			if _, err := tx.Exec(`INSERT INTO image_tags (image_id, tag_id, is_auto) VALUES (?, ?, 0)`, imgID, tagID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func sqlOrderIDs(t *testing.T, database *db.DB, q search.Query) []int64 {
	t.Helper()
	where, args, _, _ := search.VisibleWhere(testSource(database), q.Expr, nil)
	ids, err := db.QueryIDsContext(context.Background(), database.Read,
		"SELECT i.id FROM images i WHERE "+where+" "+search.BuildOrder(q.Sort, q.Order, 0), args...)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestExecuteAdjacent_TheTagWalkStepsAsTheSortIndexDoes(t *testing.T) {
	database, _ := setupSearchDB(t)
	seedWalkFixture(t, database)
	for _, expr := range []search.Expr{search.Parse("walk_a walk_b"), search.Parse("( walk_b OR walk_c ) -walk_a"), search.ApplyCeiling(search.Parse("character:walk_x"), "general")} {
		for _, order := range []string{"desc", "asc"} {
			q := search.Query{Expr: expr, Sort: "newest", Order: order}
			assertAdjacencyChain(t, database, q, sqlOrderIDs(t, database, q))
		}
	}
}

var walkSetFilters = []string{
	"prompt:walk", "prompt:nosuch", "model:ckpt", "sampler:euler",
	"source:danbooru", "source:none", "source:any", "-source:danbooru",
	"sourceurl:walk.example/user_a", "sourceurl:*user_a*",
	`collection:"walk set"`, "data:walk.score", "data:walk.score:>4", "data:walk.score:4", "data:walk.verdict:blurry",
	"( prompt:walk OR source:danbooru )",
}

func seedWalkSets(t *testing.T, database *db.DB) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO sd_metadata (image_id, prompt, model, sampler) SELECT id, 'a Walk', 'ckpt', 'Euler a' FROM images WHERE id % 5 < 2`,
		`INSERT INTO comfyui_metadata (image_id, prompt, model_checkpoint, sampler) SELECT id, 'walk', 'other', 'euler' FROM images WHERE id % 7 = 0`,
		`INSERT INTO image_sources (image_id, site, post_id, url) SELECT id, 'Danbooru', id, 'https://walk.example/user_a/' || id FROM images WHERE id % 3 = 0`,
		`INSERT INTO image_sources (image_id, site, post_id, url) SELECT id, 'pixiv', id, 'https://other.example/' || id FROM images WHERE id % 4 = 0`,
		`INSERT INTO image_collections (image_id, name) SELECT id, 'Walk set' FROM images WHERE id % 3 = 1`,
		`INSERT INTO image_plugin_data (image_id, plugin, key, num) SELECT id, 'walk', 'score', id % 9 FROM images WHERE id % 2 = 0`,
		`INSERT INTO image_plugin_data (image_id, plugin, key, text) SELECT id, 'walk', 'verdict', 'Blurry' FROM images WHERE id % 5 = 0`,
	} {
		mustExec(t, database.Write, q)
	}
}

func TestTheTagWalkFiltersAsTheSortIndexDoes(t *testing.T) {
	for name, untagged := range map[string]int{"small sets": 0, "large sets": 12000} {
		t.Run(name, func(t *testing.T) {
			database, _ := setupSearchDB(t)
			seedWalkFixture(t, database)
			seedVisibleRows(t, database, untagged)
			seedWalkSets(t, database)
			assertWalkFilters(t, database)
		})
	}
}

func assertWalkFilters(t *testing.T, database *db.DB) {
	t.Helper()
	for _, filter := range walkSetFilters {
		for _, tag := range []string{"walk_a", "( walk_b OR walk_c )"} {
			for _, order := range []string{"desc", "asc"} {
				q := search.Query{Expr: search.Parse(tag + " " + filter), Sort: "newest", Order: order, Page: 1, Limit: 5, SkipCount: true}
				want := sqlOrderIDs(t, database, q)
				if got := pageIDs(mustExecute(t, database, q)); !slices.Equal(got, want[:min(5, len(want))]) {
					t.Errorf("%s %s = %v, want the start of %v", q.Expr, order, got, want)
				}
				assertAdjacencyChain(t, database, q, want)
			}
		}
	}
}

func TestBuildWherePerRow_ReadsNoWholeSet(t *testing.T) {
	database, _ := setupSearchDB(t)
	seedVisibleRows(t, database, 12000)
	seedWalkSets(t, database)
	for _, filter := range walkSetFilters {
		where, args := search.BuildWherePerRow(search.Parse(filter), testSource(database))
		plan := strings.Join(explainPlan(t, database, "SELECT i.id FROM images i WHERE i.id IN (1, 2) AND "+where, args), "\n")
		if strings.Contains(plan, "LIST SUBQUERY") || strings.Contains(plan, "SCAN") {
			t.Errorf("%s reads a set for each batch:\n%s", filter, plan)
		}
	}
}
