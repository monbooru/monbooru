package gallery

import (
	"database/sql"
	"sort"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
)

// images.series and series_order mirror one "home" membership so the
// order sort and the adjacency cursor can ride scalar columns:
// series != '' iff the image has a membership, and then names one of them.

func CollectionCBZMembers(database *db.DB, name string) ([]CBZMember, error) {
	type memberRow struct {
		CBZMember
		pos sql.NullInt64
	}
	rows, err := db.QueryAll(database.Read, db.ScanRow(func(r *memberRow) []any {
		return []any{&r.Path, &r.FileType, &r.filename, &r.pos}
	}), `SELECT i.canonical_path, i.file_type, basename(i.canonical_path), c.position
		 FROM image_collections c CROSS JOIN images i ON i.id = c.image_id
		 WHERE c.name = ? AND i.is_missing = 0
		 ORDER BY c.position IS NULL, c.position, c.image_id`, name)
	if err != nil {
		return nil, err
	}
	var out, unordered []CBZMember
	for _, r := range rows {
		if r.pos.Valid {
			out = append(out, r.CBZMember)
		} else {
			unordered = append(unordered, r.CBZMember)
		}
	}
	sort.SliceStable(unordered, func(i, j int) bool {
		return item.NaturalLess(strings.ToLower(unordered[i].filename), strings.ToLower(unordered[j].filename))
	})
	return append(out, unordered...), nil
}
