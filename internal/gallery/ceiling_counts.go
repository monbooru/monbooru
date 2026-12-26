package gallery

import (
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/item"
)

func PhashMissingUnder(database *db.DB, ceiling item.RankCeiling) (int, error) {
	return files.ScalarCountUnder(database, "i.phash IS NULL AND i.is_missing = 0", ceiling)
}

// SourceLabelCountsUnderQuery counts secondary origins too, since the
// source: filter matches any of an image's sources.
func SourceLabelCountsUnderQuery(database *db.DB, limit int, ceiling item.RankCeiling) ([]SourceLabelCount, error) {
	under, args := ceiling.And("i")
	args = append(args, limit)
	return db.QueryAll(database.Read, db.ScanRow(func(c *SourceLabelCount) []any {
		return []any{&c.Source, &c.Count}
	}),
		`SELECT s.site, COUNT(DISTINCT s.image_id) c FROM image_sources s
		 WHERE s.site != '' AND EXISTS (SELECT 1 FROM images i WHERE i.id = s.image_id AND i.is_missing = 0`+under+`)
		 GROUP BY s.site ORDER BY c DESC, s.site ASC LIMIT ?`,
		args...)
}
