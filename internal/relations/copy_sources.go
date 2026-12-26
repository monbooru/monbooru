package relations

import (
	"database/sql"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monwire/loader"
)

// SourcePhash names the pairs the phash walk queues.
const SourcePhash = "phash"

// App names the phash walk's pairs, checks a duplicate's own sources
// before it is merged, and reads a pair's pixel size.
func App() relations.App {
	return relations.App{Detector: SourcePhash, UniqueSources: hasSourcesToCopy,
		PairCols: pairPictureColumns, PairRow: func() item.RowExt { return &PairPicture{} }}
}

func hasSourcesToCopy(read *sql.DB, ids []int64, original int64) (has bool, err error) {
	placeholders, args := db.InPlaceholders(ids)
	err = read.QueryRow(`SELECT EXISTS (SELECT 1 FROM image_sources s
		WHERE s.image_id IN (`+placeholders+`)
		  AND `+copyableSourceRule("?")+`)`,
		append(args, original, original)...).Scan(&has)
	return has, err
}

func copyableSourceRule(originalColOrPlaceholder string) string {
	return `lower(s.site) != '` + loader.SourcePTR + `'
	  AND NOT EXISTS (SELECT 1 FROM image_sources o
	                  WHERE o.image_id = ` + originalColOrPlaceholder + ` AND o.site = s.site AND o.post_id = s.post_id)
	  AND (s.url = '' OR NOT EXISTS (SELECT 1 FROM image_sources o
	                                 WHERE o.image_id = ` + originalColOrPlaceholder + ` AND o.url = s.url))`
}

// A source the original already carries, by post or by url, is left alone:
// its own row is the one a re-pull keeps up to date. A PTR origin is a
// match for the duplicate's own file, so it stays there.
var sourcesToCopyFrom = `
	FROM image_sources s
	JOIN dup_group_members m ON m.image_id = s.image_id
	JOIN dup_groups g ON g.id = m.group_id
	WHERE m.image_id != g.original_image_id
	  AND ` + copyableSourceRule("g.original_image_id")

// SourceToCopy names a duplicate's origin and the member it comes from.
type SourceToCopy struct {
	ImageID int64
	Site    string
	PostID  string
	URL     string
}

// Two members can carry the same post; the first one's row is copied.
func sourcesToCopy(q db.Querier, groupID int64) ([]SourceToCopy, error) {
	rows, err := db.QueryAll(q, db.ScanRow(func(s *SourceToCopy) []any {
		return []any{&s.ImageID, &s.Site, &s.PostID, &s.URL}
	}), `SELECT s.image_id, s.site, s.post_id, s.url`+sourcesToCopyFrom+` AND g.id = ? ORDER BY s.image_id, s.rowid`, groupID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := rows[:0]
	for _, r := range rows {
		post := "p\x00" + strings.ToLower(r.Site) + "\x00" + r.PostID
		url := "u\x00" + r.URL
		if seen[post] || (r.URL != "" && seen[url]) {
			continue
		}
		seen[post] = true
		if r.URL != "" {
			seen[url] = true
		}
		out = append(out, r)
	}
	return out, nil
}

// SourcesToCopy is what a copy to the group's original would add.
func SourcesToCopy(s *relations.Service, groupID int64) ([]SourceToCopy, error) {
	return sourcesToCopy(s.Db.Read, groupID)
}

func GroupsWithSourcesToCopy(s *relations.Service, groupIDs []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(groupIDs) == 0 {
		return out, nil
	}
	placeholders, args := db.InPlaceholders(groupIDs)
	err := db.QueryIDsFunc(s.Db.Read, func(id int64) bool { out[id] = true; return true },
		`SELECT DISTINCT g.id`+sourcesToCopyFrom+` AND g.id IN (`+placeholders+`)`, args...)
	return out, err
}

func CopySourcesFromDuplicatesToOriginal(s *relations.Service, groupID int64) (int, error) {
	var added int
	err := s.InWriteTx(func(tx *sql.Tx) error {
		original, err := relations.GroupOriginal(tx, groupID)
		if err != nil {
			return err
		}
		rows, err := sourcesToCopy(tx, groupID)
		if err != nil || len(rows) == 0 {
			return err
		}
		refs := make([]gallery.SourceRef, len(rows))
		for i, r := range rows {
			refs[i] = gallery.SourceRef{ImageID: r.ImageID, Site: r.Site, PostID: r.PostID}
		}
		added, err = gallery.CopySourcesTx(tx, original, refs)
		return err
	})
	return added, err
}
