package searchkeys

import (
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/search"
)

// lookup:never is visible minus looked-up: its NOT EXISTS walks the whole
// library on a gallery that never ran a lookup. The other values' EXISTS
// is already selective.
func fastCountLookup(src search.Source, e search.FilterExpr) (int, bool) {
	if strings.ToLower(e.Val) != "never" {
		return 0, false
	}
	visible, ok := src.Tallies.VisibleCount()
	if !ok {
		return 0, false
	}
	recorded, ok := search.CountRow(src,
		`SELECT COUNT(*) FROM (SELECT DISTINCT image_id FROM image_lookups) l
		 JOIN images i ON i.id = l.image_id AND i.is_missing = 0`,
	)
	if !ok {
		return 0, false
	}
	return max(visible-recorded, 0), true
}

// The LIKE-OR matches no index, so the few distinct source_type values
// are matched in Go and the count takes an IN over them.
func fastCountAI(src search.Source, e search.FilterExpr) (int, bool) {
	parts := aiParts(e.Val)
	if len(parts) < 2 {
		return 0, false
	}
	present, err := db.QueryStrings(src.DB.Read, `SELECT DISTINCT source_type FROM images`)
	if err != nil {
		return 0, false
	}
	var matching []string
	for _, s := range present {
		if slices.ContainsFunc(parts, func(p string) bool { return aiValueMatches(s, p) }) {
			matching = append(matching, s)
		}
	}
	if len(matching) == 0 {
		return 0, true
	}
	placeholders, args := db.InPlaceholders(matching)
	return search.CountRow(src,
		`SELECT COUNT(*) FROM images WHERE source_type IN (`+placeholders+`) AND is_missing = 0`,
		args...,
	)
}

// Seeks the genhash indexes instead of an EXISTS per visible image.
// UNION, not UNION ALL: an image can carry both metadata kinds.
func fastCountGenerated(src search.Source, e search.FilterExpr) (int, bool) {
	return search.CountRow(src,
		`SELECT COUNT(*) FROM (
		     SELECT sm.image_id FROM sd_metadata sm
		       JOIN images i ON i.id = sm.image_id
		       WHERE sm.generation_hash = ? AND i.is_missing = 0
		     UNION
		     SELECT cm.image_id FROM comfyui_metadata cm
		       JOIN images i ON i.id = cm.image_id
		       WHERE cm.generation_hash = ? AND i.is_missing = 0
		 )`,
		e.Val, e.Val,
	)
}
