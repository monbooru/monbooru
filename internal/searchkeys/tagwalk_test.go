package searchkeys

import (
	"context"
	"fmt"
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
