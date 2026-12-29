package item

import "github.com/monbooru/monbooru/internal/core/db"

func ExistingImageIDs(database *db.DB, ids []int64) map[int64]bool {
	out := map[int64]bool{}
	placeholders, args := db.InPlaceholders(ids)
	if placeholders == "" {
		return out
	}
	found, _ := db.QueryIDs(database.Read, `SELECT id FROM images WHERE id IN (`+placeholders+`)`, args...)
	for _, id := range found {
		out[id] = true
	}
	return out
}
