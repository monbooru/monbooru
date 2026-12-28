package picture

import "github.com/monbooru/monbooru/internal/core/db"

func ImageIDsBySourceURL(database *db.DB, urls []string) map[string]int64 {
	out := map[string]int64{}
	placeholders, args := db.InPlaceholders(urls)
	if placeholders == "" {
		return out
	}
	type hit struct {
		url string
		id  int64
	}
	hits, err := db.QueryAll(database.Read, db.ScanRow(func(h *hit) []any {
		return []any{&h.url, &h.id}
	}), `SELECT url, MIN(image_id) FROM image_sources WHERE url IN (`+placeholders+`) GROUP BY url`, args...)
	if err != nil {
		return out
	}
	for _, h := range hits {
		out[h.url] = h.id
	}
	return out
}
