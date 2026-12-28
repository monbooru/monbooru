package tags

import (
	"database/sql"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
)

// A tag on more images than this adds noise, and pulling in its carriers
// makes the candidate GROUP BY slow on a large library.
const relatedMaxTagUsage = 10000

// sameKindPredicate keeps an archive's related images archives, and any
// other file's anything but an archive.
func sameKindPredicate(fileType string) string {
	archives := item.TypesOfKind("archive")
	in := slices.Contains(archives, fileType)
	switch {
	case len(archives) == 0:
		return "1"
	case len(archives) == 1 && in:
		return "i.file_type = '" + archives[0] + "'"
	case len(archives) == 1:
		return "i.file_type != '" + archives[0] + "'"
	case in:
		return "i.file_type IN ('" + strings.Join(archives, "', '") + "')"
	}
	return "i.file_type NOT IN ('" + strings.Join(archives, "', '") + "')"
}

// Candidates are ranked from image_tags alone under an inner LIMIT;
// images is joined last, so the is_missing filter only sees that buffer.
func (s *Service) RelatedImages(imageID int64, limit int, excluded []int64) ([]item.Image, error) {
	var sourceFileType string
	if err := s.db.Read.QueryRow(`SELECT file_type FROM images WHERE id = ?`, imageID).Scan(&sourceFileType); err != nil {
		return nil, err
	}
	typePredicate := sameKindPredicate(sourceFileType)

	candidatesExtra := ""
	args := []any{imageID, relatedMaxTagUsage, relatedGeneralTagsCap, imageID}
	if len(excluded) > 0 {
		placeholders, excludedArgs := db.InPlaceholders(excluded)
		candidatesExtra = ` AND NOT EXISTS (
		         SELECT 1 FROM image_tags x
		         WHERE x.image_id = theirs.image_id
		           AND x.tag_id IN (` + placeholders + `)
		     )`
		args = append(args, excludedArgs...)
	}
	args = append(args, limit*2+5, limit)

	return db.QueryAll(s.db.Read, db.ScanRow(func(img *item.Image) []any { return []any{&img.ID, &img.FileType, &img.PageCount} }),
		`WITH my_tags AS (
		     SELECT tag_id FROM (
		         SELECT it.tag_id, tc.name AS cat_name,
		                ROW_NUMBER() OVER (PARTITION BY tc.name
		                                   ORDER BY t.usage_count ASC, t.id ASC) AS rn
		         FROM image_tags it
		         JOIN tags t ON t.id = it.tag_id
		         JOIN tag_categories tc ON tc.id = t.category_id
		         WHERE it.image_id = ? AND tc.name != 'meta'
		           AND t.usage_count <= ?
		     )
		     WHERE cat_name != 'general' OR rn <= ?
		 ),
		 candidates AS (
		     SELECT theirs.image_id, COUNT(*) AS shared
		     FROM image_tags theirs
		     WHERE theirs.tag_id IN (SELECT tag_id FROM my_tags)
		       AND theirs.image_id != ?`+candidatesExtra+`
		     GROUP BY theirs.image_id
		     ORDER BY shared DESC, theirs.image_id DESC
		     LIMIT ?
		 )
		 SELECT i.id, i.file_type, i.page_count
		 FROM candidates c
		 JOIN images i ON i.id = c.image_id
		 WHERE i.is_missing = 0 AND `+typePredicate+`
		 ORDER BY c.shared DESC, c.image_id DESC
		 LIMIT ?`,
		args...,
	)
}

type SuggestOptions struct {
	Limit       int
	HideAliases bool
}

// categoryName narrows the suggestions to one category; "" takes every one.
func (s *Service) SuggestTags(prefix, categoryName string, limit int) ([]Tag, error) {
	return SuggestUsageRanked(s.db, prefix, categoryName, false, SuggestOptions{Limit: limit})
}

// Only a real category splits the word: "nier:automata" is one tag name.
// A failed category read is an error, not a whole-word search.
func (s *Service) SuggestTyped(typed string, opts SuggestOptions) ([]Tag, string, error) {
	f, err := SplitForm(s.db, typed)
	if err != nil {
		return nil, "", err
	}
	category, name := "", f.Name
	if f.CategoryID != 0 {
		category = f.Category
	}
	ts, err := SuggestUsageRanked(s.db, name, category, false, opts)
	return ts, category, err
}

// A general name in spellOut is written out in full, for an input that
// reads a bare name in every category.
func QualifySuggestions(ts []Tag, typedCategory string, spellOut map[string]bool) {
	for i := range ts {
		t := &ts[i]
		switch {
		case typedCategory != "" && t.ViaAlias == "":
			t.Name = typedCategory + ":" + t.Name
		case t.CategoryName != "" && (t.CategoryName != "general" || spellOut[t.Name]):
			t.Name = t.CategoryName + ":" + t.Name
		}
	}
}

const AliasMatchFrom = `tags a INDEXED BY idx_tags_alias_canonical
	CROSS JOIN tags c ON c.id = a.canonical_tag_id`

func SuggestUsageRanked(database *db.DB, prefix, categoryName string, requireUsage bool, opts SuggestOptions) ([]Tag, error) {
	candidates := opts.Candidates(categoryName, requireUsage)
	return SuggestTwoPass(db.EscapeLike(NormalizeTagName(prefix)), opts.Limit, func(pat, notLike string, n int) ([]Tag, error) {
		cand, args := candidates(pat, notLike, n)
		// Ranked on tags alone so idx_tags_active_usage can stop at the
		// limit; with the category join the planner drives from
		// tag_categories and temp-sorts every tag.
		return db.QueryAll(database.Read, ScanSuggestion, `SELECT t.id, t.name, tc.name, tc.color, t.usage_count, t.via_alias
			FROM (`+cand+`) t
			JOIN tag_categories tc ON tc.id = t.category_id
			ORDER BY t.usage_count DESC, t.name ASC`, args...)
	})
}

func (opts SuggestOptions) Candidates(categoryName string, requireUsage bool) func(pat, notLike string, n int) (string, []any) {
	usage, aliasUsage := "", ""
	if requireUsage {
		usage, aliasUsage = " AND usage_count > 0", " AND c.usage_count > 0"
	}
	cat, aliasCat := "", ""
	var catArgs []any
	if categoryName != "" {
		cat = " AND category_id = (SELECT id FROM tag_categories WHERE name = ?)"
		aliasCat = " AND a.category_id = (SELECT id FROM tag_categories WHERE name = ?)"
		catArgs = []any{categoryName}
	}
	return func(pat, notLike string, n int) (string, []any) {
		own, alias := cat, aliasCat
		leg := slices.Concat([]any{pat}, catArgs)
		if notLike != "" {
			own += ` AND name NOT LIKE ? ESCAPE '\'`
			alias += ` AND a.name NOT LIKE ? ESCAPE '\'`
			leg = append(leg, notLike)
		}
		leg = append(leg, n)
		direct := `SELECT id, name, category_id, usage_count, 1 AS own, '' AS via_alias
			FROM tags
			WHERE is_alias = 0 AND rejected = 0` + usage + `
			  AND name LIKE ? ESCAPE '\'` + own + `
			ORDER BY usage_count DESC, name ASC
			LIMIT ?`
		if opts.HideAliases {
			return direct, leg
		}
		return `SELECT id, name, category_id, usage_count,
			       CASE WHEN MAX(own) = 1 THEN '' ELSE MIN(via_alias) END AS via_alias
			FROM (SELECT * FROM (` + direct + `)
			      UNION ALL
			      SELECT * FROM (
			          SELECT c.id, c.name, c.category_id, c.usage_count, 0 AS own, MIN(a.name) AS via_alias
			          FROM ` + AliasMatchFrom + `
			          WHERE a.is_alias = 1 AND c.is_alias = 0 AND c.rejected = 0` + aliasUsage + `
			            AND a.name LIKE ? ESCAPE '\'` + alias + `
			          GROUP BY c.id
			          ORDER BY c.usage_count DESC, c.name ASC
			          LIMIT ?))
			GROUP BY id
			ORDER BY usage_count DESC, name ASC
			LIMIT ?`, slices.Concat(leg, leg, []any{n})
	}
}

// SuggestTwoPass fills limit with names starting with the LIKE-escaped
// likePrefix, then tops it up with names containing it. A failed second
// pass returns the first pass's names with the error.
func SuggestTwoPass(likePrefix string, limit int, query func(pat, notLike string, n int) ([]Tag, error)) ([]Tag, error) {
	out, err := query(likePrefix+"%", "", limit)
	if err != nil {
		return nil, err
	}
	if len(out) < limit {
		more, err := query("%"+likePrefix+"%", likePrefix+"%", limit)
		if err != nil {
			return out, err
		}
		for _, m := range more {
			if len(out) == limit {
				break
			}
			if !slices.ContainsFunc(out, func(t Tag) bool { return t.ID == m.ID }) {
				out = append(out, m)
			}
		}
	}
	return out, nil
}

func ScanSuggestion(rows *sql.Rows) (Tag, error) {
	var t Tag
	err := rows.Scan(&t.ID, &t.Name, &t.CategoryName, &t.CategoryColor, &t.UsageCount, &t.ViaAlias)
	return t, err
}

func ScanTag(rows *sql.Rows) (Tag, error) {
	var t Tag
	err := rows.Scan(&t.ID, &t.Name, &t.CategoryName, &t.CategoryColor, &t.UsageCount)
	return t, err
}
