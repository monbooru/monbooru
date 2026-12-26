package tags

import "github.com/monbooru/monbooru/internal/core/db"

type TagRefTarget struct {
	Color string
	Found bool
}

type tagRefRow struct {
	name     string
	category string
	color    string
	usage    int
}

// ResolveTagRefs gives an alias its canonical row's colour, so the swatch
// matches where the link lands. A category prefix is read first, then the
// whole ref as a name in any category.
func ResolveTagRefs(database *db.DB, refs []string) map[string]TagRefTarget {
	out := make(map[string]TagRefTarget, len(refs))
	forms := make([]Form, len(refs))
	var names []string
	for i, ref := range refs {
		out[ref] = TagRefTarget{}
		names = append(names, NormalizeTagName(ref))
		if f, err := SplitForm(database, ref); err == nil && f.CategoryID != 0 && f.Name != "" {
			forms[i] = f
			names = append(names, NormalizeTagName(f.Name))
		}
	}
	placeholders, args := db.InPlaceholders(names)
	if placeholders == "" {
		return out
	}
	rows, err := db.QueryAll(database.Read, db.ScanRow(func(r *tagRefRow) []any {
		return []any{&r.name, &r.category, &r.color, &r.usage}
	}), `SELECT t.name, tc.name, COALESCE(cc.color, tc.color), COALESCE(ct.usage_count, t.usage_count)
	    FROM tags t
	    JOIN tag_categories tc ON tc.id = t.category_id
	    LEFT JOIN tags ct ON ct.id = t.canonical_tag_id
	    LEFT JOIN tag_categories cc ON cc.id = ct.category_id
	    WHERE t.name IN (`+placeholders+`)`, args...)
	if err != nil {
		return out
	}
	for i, ref := range refs {
		if f := forms[i]; f.CategoryID != 0 {
			if best, ok := pickTagRef(rows, NormalizeTagName(f.Name), f.Category); ok {
				out[ref] = best
				continue
			}
		}
		if best, ok := pickTagRef(rows, NormalizeTagName(ref), ""); ok {
			out[ref] = best
		}
	}
	return out
}

func pickTagRef(rows []tagRefRow, name, category string) (TagRefTarget, bool) {
	best, found := tagRefRow{usage: -1}, false
	for _, r := range rows {
		if r.name != name || (category != "" && r.category != category) {
			continue
		}
		if r.usage > best.usage {
			best, found = r, true
		}
	}
	return TagRefTarget{Color: best.color, Found: found}, found
}
