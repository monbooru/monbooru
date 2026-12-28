package web

import (
	"cmp"
	"database/sql"
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/search/keys"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

const TagSuggestRoute = "/internal/tags/suggest"

func tagSuggestItems(ts []tags.Tag) []webui.SuggestItem {
	items := make([]webui.SuggestItem, len(ts))
	for i, t := range ts {
		items[i] = webui.SuggestItem{Name: t.Name, Alias: t.ViaAlias, Color: t.CategoryColor, UsageCount: t.UsageCount, ShowCount: true}
	}
	return items
}

// attr and onclick become HTMLAttr unescaped: only ever pass constants.
func (s *Library[C]) renderSuggestList(w http.ResponseWriter, attr, onclick string, items []webui.SuggestItem) {
	s.RenderTemplate(w, "webui/suggest_list", webui.SuggestList{
		Attr:    template.HTMLAttr(attr),
		OnClick: template.HTMLAttr(onclick),
		Items:   items,
	})
}

func (s *Library[C]) renderSearchSuggest(w http.ResponseWriter, rows []webui.SuggestItem) {
	s.renderSuggestList(w, `data-tag-name`, `onclick="applySearchSuggest(this.dataset.tagName)"`, rows)
}

func (s *Library[C]) SuggestLabels(q db.Querier, logLabel, query string, args ...any) []string {
	out, err := db.QueryStrings(q, query, args...)
	if err != nil {
		logx.Warnf("%s suggest: %v", logLabel, err)
		return nil
	}
	return slices.DeleteFunc(out, func(v string) bool { return v == "" })
}

func (s *Library[C]) CollectionSuggest(w http.ResponseWriter, r *http.Request) {
	s.RenderLabelSuggest(w, r, s.queryCollectionLabels)
}

// RenderLabelSuggest answers the labels query finds for the typed prefix.
func (s *Library[C]) RenderLabelSuggest(w http.ResponseWriter, r *http.Request, query func(string, int) []string) {
	labels := query(strings.TrimSpace(r.URL.Query().Get("prefix")), 10)
	if len(labels) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	items := make([]webui.SuggestItem, len(labels))
	for i, lbl := range labels {
		items[i] = webui.SuggestItem{Name: lbl}
	}
	s.renderSuggestList(w, `data-series`, `onclick="applyLabelSuggest(this, 'series')"`, items)
}

// col must be declared NOCASE: the lowered range bounds rely on it.
func (s *Library[C]) DistinctLabels(table, col, prefix string, limit int, logLabel string) []string {
	if prefix == "" {
		return s.SuggestLabels(s.Db().Read, logLabel,
			`SELECT DISTINCT `+col+` FROM `+table+` WHERE `+col+` != ''
			 ORDER BY `+col+` LIMIT ?`, limit)
	}
	lo, hi := nocasePrefixRange(prefix)
	return s.SuggestLabels(s.Db().Read, logLabel,
		`SELECT DISTINCT `+col+` FROM `+table+`
		 WHERE `+col+` >= ? AND `+col+` < ?
		 ORDER BY `+col+` LIMIT ?`, lo, hi, limit)
}

// Deduped case-blind: the filters match NOCASE, so Foo and foo are one row.
func MatchLabelPrefix(labels []string, prefix string, limit int) []string {
	low := strings.ToLower(prefix)
	seen := make(map[string]struct{}, len(labels))
	out := make([]string, 0, limit)
	for _, l := range labels {
		folded := strings.ToLower(l)
		if l == "" || !strings.HasPrefix(folded, low) {
			continue
		}
		if _, dup := seen[folded]; dup {
			continue
		}
		seen[folded] = struct{}{}
		out = append(out, l)
		if len(out) == limit {
			break
		}
	}
	return out
}

func (s *Library[C]) queryCollectionLabels(prefix string, limit int) []string {
	return s.DistinctLabels("image_collections", "name", prefix, limit, "collection")
}

// Prefix-only, unlike the name: filter, so it seeks the basename_lower
// index instead of scanning the library.
func (s *Library[C]) queryNameBasenames(prefix string, limit int) []string {
	d := s.Db()
	if d == nil || prefix == "" {
		return nil
	}
	low := db.ASCIILower(prefix)
	return s.SuggestLabels(d.Read, "name",
		`SELECT DISTINCT basename_lower FROM images INDEXED BY idx_images_basename_lower_visible
		 WHERE is_missing = 0 AND basename_lower != ''
		   AND basename_lower >= ? AND basename_lower < ?
		 ORDER BY basename_lower LIMIT ?`,
		low, NextPrefix(low), limit)
}

func (s *Library[C]) ambiguousGeneralNames(suggestions []tags.Tag) map[string]bool {
	var names []string
	for _, t := range suggestions {
		if t.CategoryName == "general" {
			names = append(names, t.Name)
		}
	}
	out := map[string]bool{}
	if len(names) == 0 {
		return out
	}
	placeholders, args := db.InPlaceholders(names)
	shared, err := db.QueryStrings(s.Db().Read,
		`SELECT name FROM tags WHERE name IN (`+placeholders+`)
		 GROUP BY name HAVING COUNT(DISTINCT COALESCE(canonical_tag_id, id)) > 1`, args...)
	if err != nil {
		logx.Warnf("tag suggest: %v", err)
	}
	for _, name := range shared {
		out[name] = true
	}
	return out
}

func (s *Library[C]) tagSuggestions() tags.SuggestOptions {
	return tags.SuggestOptions{Limit: 10, HideAliases: s.conf().UI.HideAliasSuggestions}
}

func (s *Library[C]) TagSuggest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// Inputs submit under their own names; the batch-imply one uses target.
	prefix := cmp.Or(q.Get("q"), q.Get("tag"), q.Get("canonical_id"), q.Get("target"), q.Get("name"))
	if prefix == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	suggestions, catName, err := s.TagSvc().SuggestTyped(prefix, s.tagSuggestions())
	if err != nil {
		logx.Warnf("tag suggest: %v", err)
	}
	if q.Has("name") {
		suggestions = slices.DeleteFunc(suggestions, func(t tags.Tag) bool {
			return t.CategoryName == "rating" || t.ViaAlias != ""
		})
	}

	// A canonical input reads a bare name in every category, so a general
	// name that another tag shares is written out in full.
	var ambiguous map[string]bool
	if q.Has("canonical_id") || q.Has("target") {
		ambiguous = s.ambiguousGeneralNames(suggestions)
	}
	tags.QualifySuggestions(suggestions, catName, ambiguous)

	s.RenderTemplate(w, "webui/suggest_list", webui.TagSuggestList(tagSuggestItems(suggestions)))
}

// Beyond this the id list outgrows what a batch POST can usefully carry.
var SearchIDsCap = 5000

var errSearchIDsFull = errors.New("search ids: cap reached")

// With ids, the answer is no longer than the ask, so the cap does not apply.
func (s *Library[C]) SearchIDs(w http.ResponseWriter, r *http.Request) {
	sc := search.NewScope(search.Parse(r.FormValue("q")), s.ReadRatingCookie(r))
	picks := parseIDList(r.Form["ids"])
	if len(picks) > 0 {
		sc = sc.Among(picks)
	}
	ids := []int64{}
	err := sc.Stream(s.Source(), func(id int64) error {
		ids = append(ids, id)
		if len(picks) == 0 && len(ids) >= SearchIDsCap {
			return errSearchIDsFull
		}
		return nil
	})
	truncated := errors.Is(err, errSearchIDsFull)
	if err != nil && !truncated {
		logx.Errorf("search ids: %v", err)
		http.Error(w, "Search error.", http.StatusInternalServerError)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, struct {
		IDs       []int64 `json:"ids"`
		Truncated bool    `json:"truncated,omitempty"`
	}{IDs: ids, Truncated: truncated})
}

func (s *Library[C]) SearchSuggest(w http.ResponseWriter, r *http.Request) {
	// htmx can resolve the input's target to the form's #gallery-grid when a
	// grid refresh races the request; pin the dropdown's target here.
	w.Header().Set("HX-Retarget", "#search-suggest")
	w.Header().Set("HX-Reswap", "innerHTML")

	input := r.URL.Query().Get("q")
	words := strings.Fields(input)
	prefix := ""
	var catFilter string
	var contextTokens []string
	if len(words) > 0 {
		last := words[len(words)-1]
		contextTokens = words[:len(words)-1]
		last = strings.TrimPrefix(last, "-")
		if rest, ok := strings.CutPrefix(last, "system:"); ok {
			s.renderSystemSuggest(w, rest)
			return
		}
		if colonIdx := strings.IndexByte(last, ':'); colonIdx >= 0 {
			key := strings.ToLower(last[:colonIdx])
			val := last[colonIdx+1:]
			if keys.IsKeyword(key) {
				rows := s.systemSuggestLevel2(key, suggestValuePrefix(key, val))
				if len(rows) == 0 {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				s.renderSearchSuggest(w, rows)
				return
			}
			if colonIdx > 0 && s.categoryExists(key) {
				catFilter = key
				prefix = val
			} else {
				prefix = last
			}
		} else {
			prefix = last
		}
	}
	if prefix == "" && catFilter == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	contextExpr := search.SuggestContext(strings.Join(contextTokens, " "))

	suggestions, _ := search.SuggestTagsWithFilter(s.Source(), contextExpr, prefix, catFilter, s.tagSuggestions())

	qualifySearchSuggestions(suggestions, catFilter)

	if alreadyTyped := alreadyTypedTags(contextTokens); len(alreadyTyped) > 0 {
		out := suggestions[:0]
		for _, sug := range suggestions {
			if _, ok := alreadyTyped[sug.Name]; ok {
				continue
			}
			out = append(out, sug)
		}
		suggestions = out
	}

	s.renderSearchSuggest(w, tagSuggestItems(suggestions))
}

func qualifySearchSuggestions(ts []tags.Tag, typedCategory string) {
	bare := make([]string, len(ts))
	for i := range ts {
		bare[i] = ts[i].Name
	}
	tags.QualifySuggestions(ts, typedCategory, nil)
	for i := range ts {
		if ts[i].Name == bare[i] {
			ts[i].Name = search.QuoteTag(bare[i])
		}
	}
}

// Free-text values keep their case for the range scans.
func suggestValuePrefix(key, val string) string {
	switch key {
	case "collection", "source", "name", "prompt", "model", "sampler", "comfyui":
		return strings.TrimPrefix(val, `"`)
	case "tagged", "autotagged":
		// expansionRows compares case-sensitively; keep the fold.
		return strings.TrimPrefix(strings.ToLower(val), `"`)
	}
	return strings.ToLower(val)
}

func (s *Library[C]) renderSystemSuggest(w http.ResponseWriter, rest string) {
	var rows []webui.SuggestItem
	if colonIdx := strings.IndexByte(rest, ':'); colonIdx >= 0 {
		key := strings.ToLower(rest[:colonIdx])
		rows = s.systemSuggestLevel2(key, suggestValuePrefix(key, rest[colonIdx+1:]))
	} else {
		rows = s.systemSuggestLevel1(strings.ToLower(rest))
	}
	if len(rows) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.renderSearchSuggest(w, rows)
}

func (s *Library[C]) systemSuggestLevel1(prefix string) []webui.SuggestItem {
	var rows []webui.SuggestItem
	for _, kw := range keys.Keywords() {
		if !strings.HasPrefix(kw, prefix) {
			continue
		}
		rows = append(rows, webui.SuggestItem{
			Name:        kw + ":",
			Description: keys.Descriptions[kw],
		})
	}
	for _, cat := range s.systemCategoryRows() {
		if keys.IsKeyword(cat.Name) {
			continue
		}
		if !strings.HasPrefix(cat.Name, prefix) {
			continue
		}
		rows = append(rows, webui.SuggestItem{
			Name:        cat.Name + ":",
			Color:       cat.Color,
			Description: "tag category",
		})
	}
	return rows
}

func ExpansionRows(key, valPrefix string) []webui.SuggestItem {
	descs := keys.ExpansionDescriptions[key]
	var rows []webui.SuggestItem
	for _, exp := range keys.Expansions[key] {
		if !strings.HasPrefix(exp, valPrefix) {
			continue
		}
		rows = append(rows, webui.SuggestItem{
			Name:        key + ":" + exp,
			Description: descs[exp],
		})
	}
	return rows
}

// Quoted so a multi-word label stays one parser token.
func QuotedSDLabelRows(key string, labels []string) []webui.SuggestItem {
	rows := make([]webui.SuggestItem, 0, len(labels))
	for _, lbl := range labels {
		rows = append(rows, webui.SuggestItem{
			Name: key + `:"` + search.QuoteValue(lbl) + `"`,
		})
	}
	return rows
}

func (s *Library[C]) systemSuggestLevel2(key, valPrefix string) []webui.SuggestItem {
	if s.O.Suggest != nil {
		if rows, ok := s.O.Suggest(key, valPrefix); ok {
			return rows
		}
	}
	switch key {
	case "cat":
		return s.categoryValueRows(valPrefix, func(cat systemCategoryRow) webui.SuggestItem {
			return webui.SuggestItem{Name: "cat:" + cat.Name, Color: cat.Color}
		})
	case "tagcount":
		return append(ExpansionRows(key, valPrefix), s.categoryValueRows(valPrefix, func(cat systemCategoryRow) webui.SuggestItem {
			return webui.SuggestItem{Name: "tagcount:" + cat.Name + "=", Color: cat.Color, Description: "number of " + cat.Name + " tags"}
		})...)
	case "collection":
		return QuotedSDLabelRows("collection", s.queryCollectionLabels(valPrefix, 10))
	case "name":
		if valPrefix == "" {
			return nil
		}
		return QuotedSDLabelRows("name", s.queryNameBasenames(valPrefix, 10))
	}
	if _, ok := keys.Expansions[key]; ok {
		return ExpansionRows(key, valPrefix)
	}
	if keys.IsKeyword(key) {
		return nil
	}
	if s.categoryExists(key) {
		suggestions, _ := search.SuggestTagsWithFilter(s.Source(), nil, valPrefix, key, s.tagSuggestions())
		qualifySearchSuggestions(suggestions, key)
		return tagSuggestItems(suggestions)
	}
	return nil
}

type systemCategoryRow struct {
	Name  string
	Color string
}

func (s *Library[C]) categoryValueRows(prefix string, row func(systemCategoryRow) webui.SuggestItem) []webui.SuggestItem {
	var rows []webui.SuggestItem
	for _, cat := range s.systemCategoryRows() {
		if strings.HasPrefix(cat.Name, prefix) {
			rows = append(rows, row(cat))
		}
	}
	return rows
}

// A small table: filtering in Go spares a LIKE and escaping its underscores.
func (s *Library[C]) systemCategoryRows() []systemCategoryRow {
	d := s.Db()
	if d == nil {
		return nil
	}
	out, err := db.QueryAll(d.Read, func(rows *sql.Rows) (systemCategoryRow, error) {
		var name, color string
		err := rows.Scan(&name, &color)
		return systemCategoryRow{Name: name, Color: tags.SafeCategoryColor(color)}, err
	}, `SELECT name, color FROM tag_categories ORDER BY position, id`)
	if err != nil {
		logx.Warnf("system category rows: %v", err)
	}
	return out
}

func alreadyTypedTags(contextTokens []string) map[string]struct{} {
	set := make(map[string]struct{}, len(contextTokens))
	for _, tok := range contextTokens {
		t := strings.TrimPrefix(tok, "-")
		if t == "" {
			continue
		}
		if colonIdx := strings.IndexByte(t, ':'); colonIdx > 0 {
			if keys.IsKeyword(strings.ToLower(t[:colonIdx])) {
				continue
			}
		}
		set[t] = struct{}{}
	}
	return set
}

// Exclusive upper bound of prefix's BINARY range, for a >=, < scan in
// place of LIKE 'prefix%'.
func NextPrefix(prefix string) string {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xFF {
			b[i]++
			return string(b[:i+1])
		}
	}
	return prefix + "\xff"
}

// Lowercased first: NOCASE folds to lower case, so a bound built from "Z"
// would exclude every lower-case continuation.
func nocasePrefixRange(prefix string) (lo, hi string) {
	lo = db.ASCIILower(prefix)
	return lo, NextPrefix(lo)
}
