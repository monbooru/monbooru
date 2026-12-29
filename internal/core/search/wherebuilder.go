package search

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/search/keys"
	"github.com/monbooru/monbooru/internal/core/tags"
)

func andDefaultVisible(where string, hasMissingFilter bool) string {
	if hasMissingFilter {
		return where
	}
	if where == "" {
		return "i.is_missing = 0"
	}
	return where + " AND i.is_missing = 0"
}

// '0' sorts right after '/', so [val+"/", val+"0") holds exactly the
// subfolders; starting the range at val would take in siblings like
// "anime-2024".
func detectPureFolder(expr Expr) (active bool, eq, lo, hi string) {
	f, ok := expr.(FilterExpr)
	if !ok || f.Key != "folder" || f.Val == "" {
		return false, "", "", ""
	}
	return true, f.Val, f.Val + "/", f.Val + "0"
}

// Unpinned, the planner walks idx_images_missing and temp-sorts the
// visible set for ORDER BY.
func SortIndexHint(database *db.DB, expr Expr, sort string, hasMissingFilter, ceilingRewrote bool) string {
	if !hasMissingFilter {
		if h := smallSetIndexHint(database, expr); h != "" {
			return h
		}
	}
	if h := columnFilterIndexHint(expr, sort); h != "" {
		return h
	}
	if hasMissingFilter || (expr != nil && !isPureTagExpr(expr)) {
		return ""
	}
	switch sort {
	case "filesize":
		if ceilingRewrote {
			return " INDEXED BY idx_images_filesize_rating_visible"
		}
		return " INDEXED BY idx_images_filesize_visible"
	case "", "newest":
		if ceilingRewrote {
			return " INDEXED BY idx_images_ingested_rating_visible"
		}
		return " INDEXED BY idx_images_ingested_visible"
	}
	return ""
}

// Past this many candidates, walking the sort index fills a page sooner
// than reading every candidate and sorting them.
const SmallSetMaxRows = 5000

// An ANDed leaf whose candidates a small index holds beats any sort pin
// while they are few: the walk would test most of the library to fill a
// page of them.
func smallSetIndexHint(database *db.DB, expr Expr) string {
	hint := ""
	WalkAndedLeaves(expr, func(e Expr) {
		f, ok := e.(FilterExpr)
		if !ok || hint != "" {
			return
		}
		if index, cond, args := smallSetCandidates(f); index != "" && fewCandidates(database, index, cond, args) {
			hint = " INDEXED BY " + index
		}
	})
	return hint
}

func fewCandidates(database *db.DB, index, cond string, args []any) bool {
	if database == nil {
		return false
	}
	var n int
	err := database.Read.QueryRow(
		"SELECT COUNT(*) FROM (SELECT 1 FROM images i INDEXED BY "+index+" WHERE "+cond+" LIMIT ?)",
		append(args, SmallSetMaxRows+1)...,
	).Scan(&n)
	return err == nil && n <= SmallSetMaxRows
}

func untaggedCandidates() (index, cond string, args []any) {
	return "idx_images_tag_count_visible", "i.is_missing = 0 AND " + UntaggedBound, nil
}

func smallSetCandidates(f FilterExpr) (index, cond string, args []any) {
	if f.Key == "tagcount" {
		if _, _, ok := tagCountCategory(f.Val); ok {
			return "", "", nil
		}
		sub := &WhereBuilder{}
		if cond = sub.BuildCompFilter("i.tag_count %s ?", f.Val, ParseIntValue); cond == "1=0" {
			return "", "", nil
		}
		return "idx_images_tag_count_visible", "i.is_missing = 0 AND " + cond, sub.Args
	}
	if f.Key == "tagged" {
		if v, ok := keys.ParseBool(f.Val); ok && !v {
			return untaggedCandidates()
		}
	}
	if f.Key == "collection" && strings.EqualFold(f.Val, "any") {
		return "idx_images_series", "i.series != ''", nil
	}
	return "", "", nil
}

// WalkLeaves stops at the first leaf visit answers false for, and reports
// whether it got through.
func WalkLeaves(expr Expr, visit func(Expr) bool) bool {
	switch e := expr.(type) {
	case AndExpr:
		return WalkLeaves(e.Left, visit) && WalkLeaves(e.Right, visit)
	case OrExpr:
		return WalkLeaves(e.Left, visit) && WalkLeaves(e.Right, visit)
	case NotExpr:
		return WalkLeaves(e.Expr, visit)
	}
	return visit(expr)
}

// A nil expr reaches pred as a leaf, and every pred here answers false
// for it: WalkLeaves(nil) is false, not vacuously true.
func anyLeaf(expr Expr, pred func(Expr) bool) bool {
	return !WalkLeaves(expr, func(e Expr) bool { return !pred(e) })
}

// Pinning the sort index pays when every leaf is a cheap per-row test; a leaf
// with a selective index of its own would lose its seek to a full walk.
func isPureTagExpr(expr Expr) bool {
	return WalkLeaves(expr, func(e Expr) bool {
		switch v := e.(type) {
		case TagExpr:
			return true
		case FilterExpr:
			if k, ok := registeredKeys()[v.Key]; ok {
				return k.PerRow
			}
			return !keys.IsKeyword(v.Key)
		}
		return false
	})
}

func containsMissingFilter(expr Expr) bool {
	return anyLeaf(expr, func(e Expr) bool {
		v, ok := e.(FilterExpr)
		return ok && v.Key == "missing"
	})
}

// The sort-index pins are for values that match most of the library,
// where walking the sort index and testing each row beats the planner's
// idx_images_missing walk plus a temp sort.
func columnFilterIndexHint(expr Expr, sort string) string {
	sortHint := func() string {
		switch sort {
		case "filesize":
			return " INDEXED BY idx_images_filesize_visible"
		case "id":
			// The rowid is the id order already.
			return ""
		default:
			if sortsByData(sort) {
				return ""
			}
			return " INDEXED BY idx_images_ingested_visible"
		}
	}
	if n, ok := expr.(NotExpr); ok {
		if f, ok := n.Expr.(FilterExpr); ok && broad(f, true) {
			return sortHint()
		}
		return ""
	}
	f, ok := expr.(FilterExpr)
	if !ok || f.Val == "" {
		return ""
	}
	if f.Key == "fav" {
		// The index is partial on is_favorited = 1, so only fav:true can
		// use it.
		if strings.EqualFold(f.Val, "true") {
			return " INDEXED BY idx_images_favorited_visible"
		}
		return ""
	}
	if broad(f, false) {
		return sortHint()
	}
	return ""
}

func broad(f FilterExpr, negated bool) bool {
	k := registeredKeys()[f.Key]
	return k.Broad != nil && k.Broad(f.Val, negated)
}

// BroadWhen is the Broad of a key whose listed values match most rows.
func BroadWhen(vals ...string) func(string, bool) bool {
	return func(val string, negated bool) bool {
		return !negated && slices.Contains(vals, strings.ToLower(val))
	}
}

// Folder filters count: a popular root matches as much of the library as a tag.
func containsTagPredicate(expr Expr) bool {
	return anyLeaf(expr, func(e Expr) bool {
		switch v := e.(type) {
		case TagExpr:
			return true
		case FilterExpr:
			switch v.Key {
			case "cat", "tagged", "autotagged", "stale", "folder", "folderonly":
				return true
			}
			return !keys.IsKeyword(v.Key)
		}
		return false
	})
}

// Past this many image_tags rows, materialising a driver leg costs more
// than the EXISTS it replaces.
const AndDriverThreshold = 50000

// Slack for id order drifting from ingested_at order and for gaps in the
// intersection near the recent end.
const DriverIDBoundMargin = 100

// At density 1/20 or more, the page*limit*DriverIDBoundMargin window
// holds about five times the matches the page needs.
const driverIDBoundDensityCutoff = 20

func collectAndedTags(expr Expr) []TagExpr {
	var out []TagExpr
	WalkAndedLeaves(expr, func(e Expr) {
		if v, ok := e.(TagExpr); ok && v.Tag != "" {
			out = append(out, v)
		}
	})
	return out
}

// WalkAndedLeaves visits only what every match must satisfy: an Or or Not
// node is handed to visit whole.
func WalkAndedLeaves(expr Expr, visit func(Expr)) {
	if v, ok := expr.(AndExpr); ok {
		WalkAndedLeaves(v.Left, visit)
		WalkAndedLeaves(v.Right, visit)
		return
	}
	visit(expr)
}

// withoutAndedLeaves is nil when drop takes every leaf.
func withoutAndedLeaves(expr Expr, drop func(Expr) bool) Expr {
	if v, ok := expr.(AndExpr); ok {
		left, right := withoutAndedLeaves(v.Left, drop), withoutAndedLeaves(v.Right, drop)
		switch {
		case left == nil:
			return right
		case right == nil:
			return left
		}
		return AndExpr{Left: left, Right: right}
	}
	if expr == nil || drop(expr) {
		return nil
	}
	return expr
}

// A wildcard's many canonicals or 3+ ANDed tags leave the cursor no seekable
// leg, so it temp-sorts a broad match set; a lone exact tag keeps its seek.
func expensiveAdjacencyTags(expr Expr) bool {
	if len(collectAndedTags(expr)) >= 3 {
		return true
	}
	return anyLeaf(expr, func(e Expr) bool {
		v, ok := e.(TagExpr)
		return ok && v.Wildcard != ""
	})
}

// The key may name no category; resolving the leg weeds those out.
func collectAndedFilterLeaves(expr Expr) []FilterExpr {
	var out []FilterExpr
	WalkAndedLeaves(expr, func(e Expr) {
		v, ok := e.(FilterExpr)
		if !ok || v.Val == "" || keys.IsKeyword(v.Key) {
			return
		}
		out = append(out, v)
	})
	return out
}

// idBound and idBoundHi cut the leg's image ids to a range; 0 leaves that
// side open.
type AndDriverLeg struct {
	leaf      Expr
	ids       []int64
	idBound   int64
	idBoundHi int64
}

// The legs must go to both buildWhereDBDriverFull, which drops their
// EXISTS, and applyAndDriver, which adds the driver in their place.
func PickAndDriverTag(database *db.DB, expr Expr, allowSingleLiteral bool) ([]AndDriverLeg, bool) {
	if database == nil {
		return nil, false
	}
	tagLeaves := collectAndedTags(expr)
	filterLeaves := collectAndedFilterLeaves(expr)
	if len(tagLeaves)+len(filterLeaves) == 0 {
		return nil, false
	}
	hasWildcard := slices.ContainsFunc(tagLeaves, func(leaf TagExpr) bool { return leaf.Wildcard != "" })
	// A lone literal is one EXISTS the planner handles well; a wildcard's
	// LIST SUBQUERY scans every tag row, so even one pays to materialise.
	if !hasWildcard && (len(tagLeaves)+len(filterLeaves)) < 2 && !allowSingleLiteral {
		return nil, false
	}

	type resolved struct {
		leaf  Expr
		ids   []int64
		usage int64
	}
	seenTag := make(map[TagExpr]bool, len(tagLeaves))
	seenFilter := make(map[FilterExpr]bool, len(filterLeaves))
	var legs []resolved
	for _, leaf := range tagLeaves {
		if seenTag[leaf] {
			continue
		}
		seenTag[leaf] = true
		ids, usage, ok := resolveDriverCanonicals(database, leaf)
		if !ok {
			return nil, false
		}
		if len(ids) == 0 {
			continue
		}
		legs = append(legs, resolved{leaf: leaf, ids: ids, usage: usage})
	}
	for _, leaf := range filterLeaves {
		if seenFilter[leaf] {
			continue
		}
		seenFilter[leaf] = true
		ids, usage, ok := resolveFilterDriverCanonicals(database, leaf.Key, tags.NormalizeTagName(leaf.Val))
		if !ok {
			continue
		}
		if len(ids) == 0 {
			continue
		}
		legs = append(legs, resolved{leaf: leaf, ids: ids, usage: usage})
	}
	if len(legs) == 0 {
		return nil, false
	}

	smallest := slices.MinFunc(legs, func(a, b resolved) int { return cmp.Compare(a.usage, b.usage) })
	if smallest.usage <= AndDriverThreshold {
		return []AndDriverLeg{{leaf: smallest.leaf, ids: smallest.ids}}, true
	}

	// Random sort temp-sorts every match anyway and a bucket caps the
	// leg, so for those callers a popular lone leg still beats
	// EXISTS-probing every visible row.
	if allowSingleLiteral && len(legs) == 1 {
		return []AndDriverLeg{{leaf: legs[0].leaf, ids: legs[0].ids}}, true
	}

	// Every leg is popular: their INTERSECT beats EXISTS-probing every
	// visible row.
	if len(legs) < 2 {
		return nil, false
	}
	// Past two legs the extra narrowing no longer pays for the rows each
	// leg materialises; the dropped leaves keep their EXISTS.
	sort.Slice(legs, func(i, j int) bool { return legs[i].usage < legs[j].usage })
	const maxIntersectLegs = 2
	if len(legs) > maxIntersectLegs {
		legs = legs[:maxIntersectLegs]
	}
	out := make([]AndDriverLeg, len(legs))
	for i, l := range legs {
		out[i] = AndDriverLeg{leaf: l.leaf, ids: l.ids}
	}
	return out, true
}

func tagNamePredicate(col, wildcard, tag string) (pred string, arg any, ok bool) {
	switch wildcard {
	case "":
		return col + " = ?", tag, true
	case "prefix":
		return col + ` LIKE ? ESCAPE '\'`, db.EscapeLike(tag) + "%", true
	case "suffix":
		return col + ` LIKE ? ESCAPE '\'`, "%" + db.EscapeLike(tag), true
	case "substring":
		return col + ` LIKE ? ESCAPE '\'`, "%" + db.EscapeLike(tag) + "%", true
	}
	return "", nil, false
}

// Appending the top code point, not incrementing the last byte: under
// NOCASE, `Z`+1 is `[`, which sorts below every `z...` term.
const PrefixCeil = "\U0010FFFF"

// Everything but `*` is literal: the values matched are full of
// underscores.
func GlobPattern(s string) string {
	return strings.ReplaceAll(db.EscapeLike(s), "*", "%")
}

func resolveDriverCanonicals(database *db.DB, leaf TagExpr) ([]int64, int64, bool) {
	pred, arg, ok := tagNamePredicate("t.name", leaf.Wildcard, leaf.Tag)
	if !ok {
		return nil, 0, false
	}
	return drainCanonicalUsage(database,
		`SELECT canon.id, canon.usage_count
		 FROM tags t
		 JOIN tags canon ON canon.id = COALESCE(t.canonical_tag_id, t.id)
		 WHERE `+pred,
		arg,
	)
}

func resolveFilterDriverCanonicals(database *db.DB, category, name string) ([]int64, int64, bool) {
	if category == "" || name == "" {
		return nil, 0, false
	}
	return drainCanonicalUsage(database,
		`SELECT DISTINCT COALESCE(t.canonical_tag_id, t.id), canon.usage_count
		   FROM tags t
		   JOIN tag_categories tc ON tc.id = t.category_id
		   JOIN tags canon ON canon.id = COALESCE(t.canonical_tag_id, t.id)
		  WHERE t.name = ? AND tc.name = ?`,
		name, category,
	)
}

func drainCanonicalUsage(database *db.DB, query string, args ...any) ([]int64, int64, bool) {
	rows, err := database.Read.Query(query, args...)
	if err != nil {
		return nil, 0, false
	}
	defer func() { _ = rows.Close() }()
	seen := make(map[int64]bool)
	var ids []int64
	var usage int64
	for rows.Next() {
		var id, count int64
		if err := rows.Scan(&id, &count); err != nil {
			return nil, 0, false
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		usage += count
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false
	}
	return ids, usage, true
}

func VisibleWhere(src Source, expr Expr, legs []AndDriverLeg) (where string, args []any, hasMissingFilter, ceilingRewrote bool) {
	where, args, hasMissingFilter, ceilingRewrote = buildWhereDBDriverFull(expr, src, legs)
	where, args = applyAndDriver(where, args, legs)
	return andDefaultVisible(where, hasMissingFilter), args, hasMissingFilter, ceilingRewrote
}

func applyAndDriver(where string, args []any, legs []AndDriverLeg) (string, []any) {
	if len(legs) == 0 {
		return where, args
	}
	driverArgs := make([]any, 0)
	parts := make([]string, len(legs))
	for i, leg := range legs {
		parts[i] = "SELECT image_id FROM image_tags WHERE tag_id IN (" + InlineIDs(leg.ids) + ")"
		if leg.idBound > 0 {
			parts[i] += " AND image_id >= ?"
			driverArgs = append(driverArgs, leg.idBound)
		}
		if leg.idBoundHi > 0 {
			parts[i] += " AND image_id <= ?"
			driverArgs = append(driverArgs, leg.idBoundHi)
		}
	}
	driverWhere := "i.id IN (" + strings.Join(parts, " INTERSECT ") + ")"
	if where == "" || where == "1=1" {
		return driverWhere, driverArgs
	}
	return driverWhere + " AND " + where, append(driverArgs, args...)
}

type WhereBuilder struct {
	parts            []string
	Args             []any
	hasMissingFilter bool
	Db               *db.DB
	tallies          *Tallies
	RatingIDs        map[string]int64
	RatingUsage      map[string]int64
	RatingResolved   bool
	// Keyed by leaf value, so blue does not silence blue*, nor
	// character:miku artist:miku.
	driverLeaves        map[Expr]bool
	underOrNot          int
	ceilingRewrote      bool
	RelPresence         RelationPresence
	RelPresenceResolved bool
	similarSeeds        map[int64]tags.OverlapSeed
	Ext                 Ext
	perRow              bool
}

func (b *WhereBuilder) similaritySeed(imageID int64) (tags.OverlapSeed, bool) {
	if seed, ok := b.similarSeeds[imageID]; ok {
		return seed, true
	}
	if b.Db == nil {
		return tags.OverlapSeed{}, false
	}
	visible, ok := b.tallies.VisibleCount()
	if !ok {
		return tags.OverlapSeed{}, false
	}
	seed, err := tags.LoadOverlapSeed(b.Db, imageID, visible)
	if err != nil {
		return tags.OverlapSeed{}, false
	}
	if b.similarSeeds == nil {
		b.similarSeeds = map[int64]tags.OverlapSeed{}
	}
	b.similarSeeds[imageID] = seed
	return seed, true
}

func (b *WhereBuilder) resolveRatingIDs() {
	if b.RatingResolved {
		return
	}
	if b.Db == nil {
		b.RatingResolved = true
		return
	}
	rows, err := b.Db.Read.Query(
		`SELECT t.name, t.id, t.usage_count FROM tags t
		 JOIN tag_categories tc ON tc.id = t.category_id
		 WHERE tc.name = 'rating' AND t.is_alias = 0
		   AND t.name IN ('` + strings.Join(db.RatingLevels(), "','") + `')`,
	)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	ids := make(map[string]int64, 4)
	usage := make(map[string]int64, 4)
	for rows.Next() {
		var name string
		var id, count int64
		if err := rows.Scan(&name, &id, &count); err != nil {
			return
		}
		ids[name] = id
		usage[name] = count
	}
	// A torn read must not latch: a partial map turns rating:X into 1=0.
	if err := rows.Err(); err != nil {
		return
	}
	b.RatingIDs = ids
	b.RatingUsage = usage
	b.RatingResolved = true
}

func (b *WhereBuilder) resolveCategoryTagByName(category, name string) ([]int64, bool) {
	if b.Db == nil {
		return nil, false
	}
	ids, _, ok := resolveFilterDriverCanonicals(b.Db, category, name)
	return ids, ok
}

func inlineImageTagsTagIDExists(ids []int64) string {
	if len(ids) == 0 {
		return "1=0"
	}
	return "EXISTS (SELECT 1 FROM image_tags it WHERE it.image_id = i.id AND it.tag_id IN (" + InlineIDs(ids) + "))"
}

// Literals, not one parameter each: the planner sees a constant list, and a
// wide wildcard or likeness match stays under SQLite's 32766-variable cap.
func InlineIDs(ids []int64) string {
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id, 10))
	}
	return b.String()
}

// where must leave out the alias.image_id = i.id link, which this adds.
func (b *WhereBuilder) ImageIDExists(fromBody, alias, where string, negate bool) string {
	op := "EXISTS"
	if negate {
		op = "NOT EXISTS"
	}
	if where == "" {
		return fmt.Sprintf("%s (SELECT 1 FROM %s WHERE %s.image_id = i.id)", op, fromBody, alias)
	}
	return fmt.Sprintf("%s (SELECT 1 FROM %s WHERE %s.image_id = i.id AND %s)", op, fromBody, alias, where)
}

// Up to this many images, listing a set costs a batch less than probing
// its table for each row.
const perRowSetMax = 1000

// ImageIDIn tests an image against the rows of table where and args pick.
// SQLite reads such a set once per statement, so per row, where each batch
// is a statement, a small set is listed and a larger one probed.
func (b *WhereBuilder) ImageIDIn(table, where string, negate bool, args ...any) string {
	op := "IN"
	if negate {
		op = "NOT IN"
	}
	set := "SELECT image_id FROM " + table
	if where != "" {
		set += " WHERE " + where
	}
	if b.perRow {
		ids, err := db.QueryIDs(b.Db.Read, set+" LIMIT ?", append(slices.Clone(args), perRowSetMax+1)...)
		if err == nil && len(ids) <= perRowSetMax {
			return "i.id " + op + " (" + InlineIDs(ids) + ")"
		}
	}
	b.Args = append(b.Args, args...)
	if b.perRow {
		return b.ImageIDExists(table, table, where, negate)
	}
	return "i.id " + op + " (" + set + ")"
}

func (b *WhereBuilder) imageTagsPredicate(where string, negate bool) string {
	return b.ImageIDExists("image_tags it", "it", where, negate)
}

// buildWhereDBDriverFull also reports whether a missing: filter was seen
// and whether the ceiling became a rating_rank predicate.
func buildWhereDBDriverFull(expr Expr, src Source, legs []AndDriverLeg) (string, []any, bool, bool) {
	var leaves map[Expr]bool
	if len(legs) > 0 {
		leaves = make(map[Expr]bool, len(legs))
		for _, l := range legs {
			leaves[l.leaf] = true
		}
	}
	b := newWhereBuilder(src)
	b.driverLeaves = leaves
	return b.build(expr)
}

// BuildWherePerRow is for a caller testing a bounded set of rows: a
// predicate that would materialise a set over the whole library first
// tests each row on its own instead, or against a short list.
func BuildWherePerRow(expr Expr, src Source) (string, []any) {
	b := newWhereBuilder(src)
	b.perRow = true
	where, args, hasMissingFilter, _ := b.build(expr)
	return andDefaultVisible(where, hasMissingFilter), args
}

func newWhereBuilder(src Source) *WhereBuilder {
	return &WhereBuilder{Db: src.DB, tallies: src.Tallies, Ext: src.Ext}
}

func (b *WhereBuilder) build(expr Expr) (string, []any, bool, bool) {
	// The flag drops the default is_missing = 0, which would empty -missing:false.
	b.hasMissingFilter = containsMissingFilter(expr)
	expr = b.peelCeilingForColumnRewrite(expr)
	if expr != nil {
		part := b.buildExpr(expr)
		if part != "" {
			b.parts = append(b.parts, part)
		}
	}
	where := cmp.Or(strings.Join(b.parts, " AND "), "1=1")
	return where, b.Args, b.hasMissingFilter, b.ceilingRewrote
}

// One rating_rank comparison, covered by the rating-aware sort indexes,
// replaces a NOT EXISTS per excluded level.
func (b *WhereBuilder) peelCeilingForColumnRewrite(expr Expr) Expr {
	if b.Db == nil {
		return expr
	}
	user, rank, ok := extractCeilingShape(expr)
	if !ok || rank < 0 {
		return expr
	}
	b.parts = append(b.parts, "i.rating_rank <= ?")
	b.Args = append(b.Args, rank)
	b.ceilingRewrote = true
	return user
}

func (b *WhereBuilder) categoryExists(name string) bool {
	if b.Db == nil {
		return true
	}
	var n int
	if err := b.Db.Read.QueryRow(
		`SELECT 1 FROM tag_categories WHERE name = ? LIMIT 1`, name,
	).Scan(&n); err != nil {
		return false
	}
	return true
}

func BuildWhereDB(expr Expr, src Source) (string, []any, bool) {
	where, args, hasMissing, _ := buildWhereDBDriverFull(expr, src, nil)
	return where, args, hasMissing
}

func (b *WhereBuilder) buildExpr(expr Expr) string {
	switch e := expr.(type) {
	case AndExpr:
		left := b.buildExpr(e.Left)
		right := b.buildExpr(e.Right)
		if left == "" {
			return right
		}
		if right == "" {
			return left
		}
		return "(" + left + " AND " + right + ")"

	case OrExpr:
		b.underOrNot++
		left := b.buildExpr(e.Left)
		right := b.buildExpr(e.Right)
		b.underOrNot--
		return "(" + left + " OR " + right + ")"

	case NotExpr:
		b.underOrNot++
		inner := b.buildExpr(e.Expr)
		b.underOrNot--
		return "NOT (" + inner + ")"

	case TagExpr:
		return b.buildTagExpr(e)

	case FilterExpr:
		return b.BuildFilterExpr(e)
	}
	return ""
}

func (b *WhereBuilder) buildTagExpr(e TagExpr) string {
	// The driver covers only the AND-reachable copy of a leaf; a copy
	// under an OR or a NOT still needs its own predicate.
	if b.underOrNot == 0 && b.driverLeaves[e] {
		return ""
	}
	pred, arg, _ := tagNamePredicate("name", e.Wildcard, e.Tag)
	b.Args = append(b.Args, arg)
	// COALESCE maps an alias name onto its canonical, which is what
	// image_tags rows carry.
	return b.imageTagsPredicate(`it.tag_id IN (SELECT COALESCE(canonical_tag_id, id) FROM tags WHERE `+pred+`)`, false)
}

// template must end in `%s ?`: the %s takes the operator, or
// `BETWEEN ? AND` for a range.
func (b *WhereBuilder) BuildCompFilter(template, val string, parseVal func(string) (any, bool)) string {
	if s, ok := b.tryRangeComp(template, val, parseVal, parseVal); ok {
		return s
	}
	op, n, ok := compOf(val, parseVal)
	return b.scalarComp(template, op, n, ok)
}

func (b *WhereBuilder) scalarComp(template, op string, n any, ok bool) string {
	if !ok {
		return "1=0"
	}
	b.Args = append(b.Args, n)
	return fmt.Sprintf(template, op)
}

// Every file_type ingest stores: type: naming them all emits 1=1.
var fileTypeBuckets = sync.OnceValue(func() map[string]bool {
	all := map[string]bool{}
	for _, ft := range item.RegisteredFileTypes() {
		all[ft.Name] = true
	}
	return all
})

// A nil tautologyCap keeps the IN list even when every bucket is named.
func fileTypeInClause(seen, tautologyCap map[string]bool) string {
	if len(seen) == 0 {
		return "1=0"
	}
	if tautologyCap != nil && len(seen) == len(tautologyCap) {
		return "1=1"
	}
	quoted := make([]string, 0, len(seen))
	for _, ft := range slices.Sorted(maps.Keys(seen)) {
		quoted = append(quoted, "'"+ft+"'")
	}
	return "i.file_type IN (" + strings.Join(quoted, ", ") + ")"
}

type FilterKey struct {
	Build func(*WhereBuilder, FilterExpr) string
	// Count answers without the exact COUNT, never under it.
	Count func(Source, FilterExpr) (int, bool)
	// PerRow is a cheap test of the row itself.
	PerRow bool
	// Broad says the value, alone or negated, matches most rows.
	Broad func(val string, negated bool) bool
}

var filterKeys = map[string]FilterKey{
	"system":  {Build: (*WhereBuilder).buildSystemFilter},
	"fav":     {Build: boolCol("i.is_favorited")},
	"inbox":   {Build: boolCol("i.is_inbox"), Count: fastCountInbox, PerRow: true},
	"cat":     {Build: (*WhereBuilder).buildCatFilter, Count: fastCountCat, PerRow: true},
	"date":    {Build: func(b *WhereBuilder, e FilterExpr) string { return b.BuildDateFilter(e.Val) }, PerRow: true},
	"missing": {Build: boolCol("i.is_missing")},
	// Common lists like type:image cover most rows, and the per-row
	// file_type test is cheap.
	"type":       {Build: (*WhereBuilder).buildTypeFilter, Broad: notNegated},
	"collection": {Build: (*WhereBuilder).buildCollectionFilter},
	// NULL page_count (not paged) reads as 0, so pages:>=1 excludes the rest.
	"pages":    {Build: Comp("COALESCE(i.page_count, 0) %s ?", ParseIntValue), PerRow: true},
	"name":     {Build: (*WhereBuilder).buildNameFilter},
	"size":     {Build: Comp("i.file_size %s ?", parseSizeValue)},
	"mime":     {Build: (*WhereBuilder).buildMimeFilter, Broad: notNegated},
	"tagcount": {Build: (*WhereBuilder).buildTagCountFilter, PerRow: true},
	// Not COALESCE like pages:, or a file with no duration would match
	// duration:<5 as a 0-second one.
	"duration": {Build: Comp("(i.duration_seconds IS NOT NULL AND i.duration_seconds %s ?)", ParseFloatValue)},
	"hash":     {Build: (*WhereBuilder).buildHashFilter},
	"md5":      {Build: (*WhereBuilder).buildMD5Filter},
	"id":       {Build: Comp("i.id %s ?", ParseIntValue)},
	// A token, not a time range: two batches can land in the same minute.
	"batch": {Build: intEq("i.upload_batch")},
	// The named kinds seek one table and match few rows.
	"relation":   {Build: (*WhereBuilder).buildRelationFilter, Broad: BroadWhen("collection", "any", "none")},
	"similar":    {Build: (*WhereBuilder).buildSimilarFilter},
	"via":        {Build: nocaseEq("i.origin", "1=0")},
	"tagged":     {Build: (*WhereBuilder).buildTaggedFilter, Count: FastCountTagged, PerRow: true},
	"autotagged": {Build: (*WhereBuilder).buildAutotaggedFilter, Count: FastCountTagged, PerRow: true},
	"stale":      {Build: (*WhereBuilder).buildStaleFilter, PerRow: true},
	"folder":     {Build: (*WhereBuilder).buildFolderFilter, Count: FastCountFolder},
	"folderonly": {Build: nocaseEq("i.folder_path", "i.folder_path = ''")},
	"rating":     {Build: (*WhereBuilder).buildRatingFilter, Count: FastCountRating, PerRow: true},
	"data":       {Build: (*WhereBuilder).buildDataFilter},
	// With a value that is no sort, a tag of a category named sort.
	sortKey: {Build: (*WhereBuilder).buildDefaultFilter},
}

var keysWired bool

// A Key is an app's own filter key: its line in the system: cheat sheet
// and how it filters.
type Key struct {
	keys.Key
	FilterKey
}

// Wire adds the app's own keys, gives the core's keys the app's words and
// sets the cheat sheet's order, once and after the file types and the
// rating levels: type:, mime: and rating: offer the registered ones unless
// the words name them. A key without a builder, one taken, or tables that
// disagree are refused. library.Wire calls it.
func Wire(words []keys.Key, order []string, own ...Key) {
	if keysWired {
		panic("search: wired twice")
	}
	ownKeys := make([]keys.Key, 0, len(own))
	for _, k := range own {
		if k.Build == nil {
			panic("search: key " + k.Name + " has no filter builder")
		}
		if _, taken := filterKeys[k.Name]; taken {
			panic("search: key " + k.Name + " is registered twice")
		}
		filterKeys[k.Name] = k.FilterKey
		ownKeys = append(ownKeys, k.Key)
	}
	words, prefixes := derivedWords(words)
	keys.Wire(ownKeys, words, order, prefixes)
	if bad := keys.Disagreements(); len(bad) > 0 {
		panic("search: the key tables disagree: " + strings.Join(bad, "; "))
	}
	keysWired = true
}

// derivedWords has type: offer the registered kinds and mime: the
// registered types, in registry order, and rating: the rating levels,
// where words leave their values out; mime: reads a value past the major
// type of a MIME type spelled with the type's name.
func derivedWords(words []keys.Key) ([]keys.Key, []string) {
	var kinds, names, prefixes []string
	for _, ft := range item.RegisteredFileTypes() {
		if !slices.Contains(kinds, ft.Kind) {
			kinds = append(kinds, ft.Kind)
		}
		names = append(names, ft.Name)
		if major, sub, ok := strings.Cut(ft.MIME, "/"); ok && sub == ft.Name && !slices.Contains(prefixes, major+"/") {
			prefixes = append(prefixes, major+"/")
		}
	}
	derived := map[string][]string{"type": kinds, "mime": names, "rating": db.RatingLevels()}
	out := slices.Clone(words)
	for _, name := range []string{"type", "mime", "rating"} {
		i := slices.IndexFunc(out, func(k keys.Key) bool { return k.Name == name })
		if i < 0 {
			out = append(out, keys.Key{Name: name})
			i = len(out) - 1
		}
		if out[i].Values == nil {
			out[i].Values = derived[name]
		}
	}
	return out, prefixes
}

func registeredKeys() map[string]FilterKey {
	if !keysWired {
		panic("search: not wired: the app calls library.Wire at start")
	}
	return filterKeys
}

func notNegated(_ string, negated bool) bool { return !negated }

func Comp(sqlTemplate string, parseVal func(string) (any, bool)) func(*WhereBuilder, FilterExpr) string {
	return func(b *WhereBuilder, e FilterExpr) string {
		return b.BuildCompFilter(sqlTemplate, e.Val, parseVal)
	}
}

// Equality only: through Comp, batch:>5 would start matching.
func intEq(col string) func(*WhereBuilder, FilterExpr) string {
	return func(b *WhereBuilder, e FilterExpr) string {
		n, ok := ParseIntValue(e.Val)
		return b.scalarComp(col+" %s ?", "=", n, ok)
	}
}

func boolCol(col string) func(*WhereBuilder, FilterExpr) string {
	return func(_ *WhereBuilder, e FilterExpr) string { return boolColumnFilter(col, e.Val) }
}

func nocaseEq(col, whenEmpty string) func(*WhereBuilder, FilterExpr) string {
	return func(b *WhereBuilder, e FilterExpr) string {
		if e.Val == "" {
			return whenEmpty
		}
		b.Args = append(b.Args, e.Val)
		return col + " = ? COLLATE NOCASE"
	}
}

// A value a filter cannot parse emits 1=0: bound as a string, SQLite
// coerces it to 0 and matches every row, and dropping the predicate would
// widen the search.
func (b *WhereBuilder) BuildFilterExpr(e FilterExpr) string {
	if k, ok := registeredKeys()[e.Key]; ok {
		return k.Build(b, e)
	}
	return b.buildDefaultFilter(e)
}

// system: only opens the autocomplete cheat sheet; unhandled it would
// match everything.
func (b *WhereBuilder) buildSystemFilter(_ FilterExpr) string { return "1=0" }

// A value that isn't a boolean matches nothing rather than reading as false.
func boolColumnFilter(col, val string) string {
	b, ok := keys.ParseBool(val)
	if !ok {
		return "1=0"
	}
	if b {
		return col + " = 1"
	}
	return col + " = 0"
}

func (b *WhereBuilder) buildCatFilter(e FilterExpr) string {
	b.Args = append(b.Args, strings.ToLower(e.Val))
	return b.ImageIDExists("image_tags it JOIN tags t ON it.tag_id = t.id JOIN tag_categories tc ON tc.id = t.category_id", "it", "tc.name = ?", false)
}

// tagcount:<category><op>N counts one category's tags, a tag implied by
// another of that category on the image counting with it, so a costume
// variant and its base character are one character.
func (b *WhereBuilder) buildTagCountFilter(e FilterExpr) string {
	category, comparison, ok := tagCountCategory(e.Val)
	if !ok {
		return b.BuildCompFilter("i.tag_count %s ?", e.Val, ParseIntValue)
	}
	count := "COUNT(*)"
	if b.perRow {
		count = tagCountPerRow
	}
	sub := &WhereBuilder{}
	compared := sub.BuildCompFilter(count+" %s ?", comparison, ParseIntValue)
	if compared == "1=0" || !b.categoryExists(category) {
		return "1=0"
	}
	if b.perRow {
		b.Args = append(b.Args, category)
		b.Args = append(b.Args, sub.Args...)
		return compared
	}
	b.Args = append(b.Args, category, category)
	b.Args = append(b.Args, sub.Args...)
	// Grouped once, uncorrelated: a count per visible image walks every
	// tag row of the library.
	const counted = `SELECT it.image_id FROM image_tags it
		WHERE it.tag_id IN (SELECT id FROM tags WHERE category_id = (SELECT id FROM tag_categories WHERE name = ?))
		  AND NOT EXISTS (SELECT 1 FROM tag_implications ti
			JOIN tags pt ON pt.id = ti.parent_tag_id
			JOIN image_tags p ON p.tag_id = ti.parent_tag_id AND p.image_id = it.image_id
			WHERE ti.implied_tag_id = it.tag_id
			  AND pt.category_id = (SELECT id FROM tag_categories WHERE name = ?))
		GROUP BY it.image_id HAVING `
	// An image with no tag in the category has no group to match.
	if zeroSatisfies(comparison) {
		return "i.id NOT IN (" + counted + "NOT (" + compared + "))"
	}
	return "i.id IN (" + counted + compared + ")"
}

func tagCountCategory(val string) (category, comparison string, ok bool) {
	i := strings.IndexAny(val, "=<>")
	if i <= 0 {
		return "", "", false
	}
	return strings.ToLower(val[:i]), strings.TrimPrefix(val[i:], "="), true
}

func isTagCountCategory(e Expr) bool {
	f, ok := e.(FilterExpr)
	if !ok || f.Key != "tagcount" {
		return false
	}
	_, _, ok = tagCountCategory(f.Val)
	return ok
}

// The category is bound through a subquery, not as an id: given a literal
// the planner probes the implications of every tag on the image before
// testing its category.
const tagCountPerRow = `(SELECT COUNT(*) FROM image_tags it JOIN tags t ON t.id = it.tag_id
	WHERE it.image_id = i.id
	  AND t.category_id = (SELECT id FROM tag_categories WHERE name = ?)
	  AND NOT EXISTS (SELECT 1 FROM tag_implications ti
		JOIN tags pt ON pt.id = ti.parent_tag_id
		JOIN image_tags p ON p.tag_id = ti.parent_tag_id AND p.image_id = i.id
		WHERE ti.implied_tag_id = it.tag_id AND pt.category_id = t.category_id))`

// comparison must already parse.
func zeroSatisfies(comparison string) bool {
	if lo, hi, ok := strings.Cut(comparison, ".."); ok {
		return zeroHolds(">=", lo) && zeroHolds("<=", hi)
	}
	return zeroHolds(parseCompOp(comparison))
}

// An empty bound is a range's open end.
func zeroHolds(op, raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	n, _ := strconv.ParseInt(raw, 10, 64)
	switch op {
	case ">=":
		return 0 >= n
	case "<=":
		return 0 <= n
	case ">":
		return 0 > n
	case "<":
		return 0 < n
	}
	return n == 0
}

func (b *WhereBuilder) buildTypeFilter(e FilterExpr) string {
	buckets := map[string][]string{}
	for _, ft := range item.RegisteredFileTypes() {
		buckets[ft.Kind] = append(buckets[ft.Kind], ft.Name)
	}
	seen := map[string]bool{}
	for _, v := range strings.Split(strings.ToLower(e.Val), ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		fts, ok := buckets[v]
		if !ok {
			continue
		}
		for _, ft := range fts {
			seen[ft] = true
		}
	}
	return fileTypeInClause(seen, fileTypeBuckets())
}

func (b *WhereBuilder) buildCollectionFilter(e FilterExpr) string {
	// images.series mirrors the collections and is empty exactly when an
	// image has none, so the bare and any forms keep the indexed column.
	if e.Val == "" {
		return "i.series = ''"
	}
	if strings.ToLower(e.Val) == "any" {
		return "i.series != ''"
	}
	return b.ImageIDIn("image_collections", "name = ?", false, e.Val)
}

// Alias paths count too: a duplicate found under another name still
// matches that name.
func (b *WhereBuilder) buildNameFilter(e FilterExpr) string {
	if e.Val == "" {
		return "1=0"
	}
	// A trigram index needs at least three characters; shorter input
	// takes the LIKE.
	if len([]rune(e.Val)) >= 3 {
		// One FTS5 phrase, so spaces and punctuation stay literal; a
		// quote is escaped by doubling it.
		ftsQuery := `"` + strings.ReplaceAll(strings.ToLower(e.Val), `"`, `""`) + `"`
		b.Args = append(b.Args, ftsQuery, ftsQuery)
		// The alias table is contentless, so its image_id reads NULL; its
		// rowid is the image_paths row.
		return `(i.id IN (SELECT rowid FROM image_basename_canonical_fts WHERE image_basename_canonical_fts MATCH ?) ` +
			`OR i.id IN (SELECT image_id FROM image_paths WHERE id IN (SELECT rowid FROM image_basename_alias_fts WHERE image_basename_alias_fts MATCH ?)))`
	}
	pat := "%" + db.EscapeLike(db.ASCIILower(e.Val)) + "%"
	// Pinned to the partial alias index; unpinned, the planner takes
	// idx_image_paths_image and tests is_canonical per row.
	b.Args = append(b.Args, pat, pat)
	return `(i.basename_lower LIKE ? ESCAPE '\' ` +
		`OR EXISTS (SELECT 1 FROM image_paths ip INDEXED BY idx_image_paths_aliases WHERE ip.image_id = i.id AND ip.is_canonical = 0 AND ip.basename_lower LIKE ? ESCAPE '\'))`
}

func (b *WhereBuilder) buildMimeFilter(e FilterExpr) string {
	seen := map[string]bool{}
	for _, v := range strings.Split(strings.ToLower(e.Val), ",") {
		v = strings.TrimSpace(v)
		v = keys.TrimMIME(v)
		if fileTypeBuckets()[v] {
			seen[v] = true
		}
	}
	return fileTypeInClause(seen, nil)
}

func (b *WhereBuilder) buildHashFilter(e FilterExpr) string {
	val := strings.ToLower(strings.TrimSpace(e.Val))
	if !isHexDigest(val, md5HexLen) && !isHexDigest(val, sha256HexLen) {
		return "1=0"
	}
	b.Args = append(b.Args, val)
	if len(val) == md5HexLen {
		return md5Exact
	}
	return "i.sha256 = ?"
}

func (b *WhereBuilder) buildMD5Filter(e FilterExpr) string {
	val := strings.ToLower(strings.TrimSpace(e.Val))
	if val == "" {
		return "i.md5 != ''"
	}
	if !isHexDigest(val, md5HexLen) {
		return "1=0"
	}
	b.Args = append(b.Args, val)
	return md5Exact
}

const (
	md5HexLen    = 32
	sha256HexLen = 64

	// idx_images_md5 is partial on md5 != '', which a bound ? can't prove;
	// without the spelled-out predicate the planner skips the index.
	md5Exact = "i.md5 != '' AND i.md5 = ?"
)

func isHexDigest(s string, want int) bool {
	return len(s) == want && !strings.ContainsFunc(s, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

// The booleans leave out the app's derived meta tags, which nobody
// tagged; tagged:<app> still finds them through the ledger.
// The bound only pays while few images fall under it: past that, it would
// fetch the row of every image a covering walk tests.
func (b *WhereBuilder) buildTaggedFilter(e FilterExpr) string {
	pred := b.boolTagsPredicate(NotDerivedMeta(), "", e.Val)
	if v, ok := keys.ParseBool(e.Val); !ok || v {
		return pred
	}
	if index, cond, args := untaggedCandidates(); fewCandidates(b.Db, index, cond, args) {
		return "(" + UntaggedBound + " AND " + pred + ")"
	}
	return pred
}

// IS NOT, not !=: a UI add leaves tagger_name NULL, and NULL != 'x' is NULL.
func NotDerivedMeta() string { return `it.tagger_name IS NOT '` + tags.AppSource() + `'` }

func (b *WhereBuilder) buildAutotaggedFilter(e FilterExpr) string {
	v, ok := keys.ParseBool(e.Val)
	switch {
	case e.Val == "" || ok && v:
		return AutoTagged
	case ok:
		return "NOT " + AutoTagged
	}
	return b.sourceLedgerPredicate("it.is_auto = 1", e.Val)
}

func (b *WhereBuilder) boolTagsPredicate(boolExtra, ledgerExtra, val string) string {
	if val == "" {
		return b.imageTagsPredicate(boolExtra, false)
	}
	v, ok := keys.ParseBool(val)
	if !ok {
		return b.sourceLedgerPredicate(ledgerExtra, val)
	}
	return b.imageTagsPredicate(boolExtra, !v)
}

// A source with at most this many ledger rows is read off its own rows;
// past it, walking the images finds a page of matches sooner.
const LedgerDriverMaxRows = 50000

// Off the ledger: image_tags.tagger_name keeps only the first applier, so
// a tag a second source confirmed would not answer for it. The name is
// resolved first, since COLLATE NOCASE keeps idx_image_tag_sources_source
// out.
func (b *WhereBuilder) sourceLedgerPredicate(extra, val string) string {
	from, cond := "image_tag_sources s", ""
	if extra != "" {
		from = "image_tag_sources s JOIN image_tags it ON it.image_id = s.image_id AND it.tag_id = s.tag_id"
		cond = extra + " AND "
	}
	names, small, ok := b.ledgerSources(val)
	if !ok {
		b.Args = append(b.Args, val)
		return b.ImageIDExists(from, "s", cond+"s.source = ? COLLATE NOCASE", false)
	}
	if len(names) == 0 {
		return "1=0"
	}
	placeholders, args := db.InPlaceholders(names)
	b.Args = append(b.Args, args...)
	if small && !b.perRow {
		return "i.id IN (SELECT s.image_id FROM " + from + " WHERE " + cond + "s.source IN (" + placeholders + "))"
	}
	return b.ImageIDExists(from, "s", cond+"s.source IN ("+placeholders+")", false)
}

// ledgerSources resolves val to the source names the ledger holds, and
// whether they hold few enough rows to drive the search; ok is false when
// the ledger could not be read.
func (b *WhereBuilder) ledgerSources(val string) (names []string, small, ok bool) {
	if b.Db == nil {
		return nil, false, false
	}
	all, err := db.QueryStrings(b.Db.Read, `SELECT DISTINCT source FROM image_tag_sources`)
	if err != nil {
		return nil, false, false
	}
	want := db.ASCIILower(val)
	for _, n := range all {
		if db.ASCIILower(n) == want {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, true, true
	}
	placeholders, args := db.InPlaceholders(names)
	var rows int
	if err := b.Db.Read.QueryRow(
		`SELECT COUNT(*) FROM (SELECT 1 FROM image_tag_sources WHERE source IN (`+placeholders+`) LIMIT ?)`,
		append(args, LedgerDriverMaxRows+1)...,
	).Scan(&rows); err != nil {
		return nil, false, false
	}
	return names, rows <= LedgerDriverMaxRows, true
}

func (b *WhereBuilder) buildStaleFilter(e FilterExpr) string {
	switch strings.ToLower(e.Val) {
	case "", "any":
		return b.imageTagsPredicate("it.stale = 1", false)
	case "none":
		return b.imageTagsPredicate("it.stale = 1", true)
	}
	b.Args = append(b.Args, tags.NormalizeTagName(e.Val))
	return b.imageTagsPredicate("it.stale = 1 AND it.tag_id IN (SELECT COALESCE(canonical_tag_id, id) FROM tags WHERE name = ?)", false)
}

func (b *WhereBuilder) buildFolderFilter(e FilterExpr) string {
	if e.Val == "" {
		return "1=1"
	}
	b.Args = append(b.Args, e.Val, db.EscapeLike(e.Val)+"/%")
	return `(i.folder_path = ? COLLATE NOCASE OR i.folder_path LIKE ? ESCAPE '\' COLLATE NOCASE)`
}

// Highest wins: rating:X also requires no higher rating on the image.
func (b *WhereBuilder) buildRatingFilter(e FilterExpr) string {
	val := strings.ToLower(e.Val)
	rank := db.RatingRank(val)
	if rank < 0 {
		return "1=0"
	}
	b.resolveRatingIDs()
	selfID, ok := b.RatingIDs[val]
	if !ok {
		return "1=0"
	}
	// An unused level: its EXISTS would scan every visible row to find
	// nothing. Usage counts leave the missing rows out.
	if b.RatingUsage[val] == 0 && !b.hasMissingFilter {
		return "1=0"
	}
	b.Args = append(b.Args, selfID)
	parts := []string{b.imageTagsPredicate("it.tag_id = ?", false)}
	for i := rank + 1; i < len(db.RatingLevels()); i++ {
		higherID, ok := b.RatingIDs[db.RatingLevels()[i]]
		if !ok {
			continue
		}
		b.Args = append(b.Args, higherID)
		parts = append(parts, b.imageTagsPredicate("it.tag_id = ?", true))
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "(" + strings.Join(parts, " AND ") + ")"
}

// A key that names no category makes the whole key:val a literal tag
// name, like nier:automata.
func (b *WhereBuilder) buildDefaultFilter(e FilterExpr) string {
	if b.categoryExists(e.Key) {
		if e.Val == "" {
			b.Args = append(b.Args, e.Key)
			return b.ImageIDExists("image_tags it JOIN tags t ON it.tag_id = t.id JOIN tag_categories tc ON tc.id = t.category_id", "it", "tc.name = ?", false)
		}
		if b.underOrNot == 0 && b.driverLeaves[e] {
			return ""
		}
		// Resolved once here, the per-row test is an image_tags seek
		// instead of a join through tags and tag_categories.
		if ids, ok := b.resolveCategoryTagByName(e.Key, tags.NormalizeTagName(e.Val)); ok {
			if len(ids) == 0 {
				return "1=0"
			}
			return inlineImageTagsTagIDExists(ids)
		}
		b.Args = append(b.Args, tags.NormalizeTagName(e.Val), e.Key)
		return b.imageTagsPredicate(`it.tag_id IN (SELECT COALESCE(t.canonical_tag_id, t.id) FROM tags t JOIN tag_categories tc ON tc.id = t.category_id WHERE t.name = ? AND tc.name = ?)`, false)
	}
	if e.Val == "" {
		return "1=1"
	}
	b.Args = append(b.Args, tags.NormalizeTagName(e.Key+":"+e.Val))
	return b.imageTagsPredicate(`it.tag_id IN (SELECT COALESCE(canonical_tag_id, id) FROM tags WHERE name = ?)`, false)
}

// UnknownWords names the words of expr no tag or alias answers, and apart
// those whose key is no filter and no category either. A negated word is left
// out: it empties no result.
func UnknownWords(src Source, expr Expr) (names, keyed []string) {
	add := func(words []string, word string, ids []int64, ok bool) []string {
		if !ok || len(ids) > 0 || slices.Contains(words, word) {
			return words
		}
		return append(words, word)
	}
	b := newWhereBuilder(src)
	var walk func(Expr)
	walk = func(expr Expr) {
		switch e := expr.(type) {
		case AndExpr:
			walk(e.Left)
			walk(e.Right)
		case OrExpr:
			walk(e.Left)
			walk(e.Right)
		case TagExpr:
			if e.Tag != "" && e.Wildcard == "" {
				ids, _, ok := resolveDriverCanonicals(src.DB, e)
				names = add(names, e.Tag, ids, ok)
			}
		case FilterExpr:
			if _, known := registeredKeys()[e.Key]; known || e.Val == "" {
				return
			}
			word := e.Key + ":" + e.Val
			if b.categoryExists(e.Key) {
				ids, ok := b.resolveCategoryTagByName(e.Key, tags.NormalizeTagName(e.Val))
				names = add(names, word, ids, ok)
				return
			}
			ids, _, ok := resolveDriverCanonicals(src.DB, TagExpr{Tag: tags.NormalizeTagName(word)})
			keyed = add(keyed, word, ids, ok)
		}
	}
	walk(expr)
	return names, keyed
}

var dateFilterRe = regexp.MustCompile(`^\d{4}(-\d{2}(-\d{2}(T\d{2}(:\d{2}(:\d{2})?)?)?)?)?$`)

// In time.Local, the zone every rendered timestamp uses, so a date means
// the operator's day.
func parseDatePrecision(val string) (start time.Time, next func(time.Time) time.Time, ok bool) {
	for _, p := range []struct {
		layout string
		next   func(time.Time) time.Time
	}{
		{"2006-01-02T15:04:05", func(t time.Time) time.Time { return t.Add(time.Second) }},
		{"2006-01-02T15:04", func(t time.Time) time.Time { return t.Add(time.Minute) }},
		{"2006-01-02T15", func(t time.Time) time.Time { return t.Add(time.Hour) }},
		{"2006-01-02", func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }},
		{"2006-01", func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }},
		{"2006", func(t time.Time) time.Time { return t.AddDate(1, 0, 0) }},
	} {
		if t, err := time.ParseInLocation(p.layout, val, time.Local); err == nil {
			return t, p.next, true
		}
	}
	return time.Time{}, nil, false
}

// In ingested_at's stored UTC format, so the bounds compare as plain strings.
func dateBound(val string, end bool) string {
	t, next, ok := parseDatePrecision(val)
	if !ok {
		return ""
	}
	if end {
		t = next(t).Add(-time.Second)
	}
	return t.UTC().Format("2006-01-02T15:04:05") + "Z"
}

func (b *WhereBuilder) BuildDateFilter(val string) string {
	// Two-character operators first, or >= would match the > arm. <= and >
	// compare against the window's last second, so <=X takes in all of day X
	// and >X starts after it.
	for _, op := range []string{">=", "<=", ">", "<"} {
		if !strings.HasPrefix(val, op) {
			continue
		}
		date := val[len(op):]
		if !dateFilterRe.MatchString(date) {
			return "1=0"
		}
		bound := dateBound(date, op == "<=" || op == ">")
		if bound == "" {
			return "1=0"
		}
		b.Args = append(b.Args, bound)
		return "i.ingested_at " + op + " ?"
	}
	if s, ok := b.tryRangeComp("i.ingested_at %s ?", val,
		dateRangeBound(false), dateRangeBound(true)); ok {
		return s
	}
	val = strings.TrimPrefix(val, "=")
	if !dateFilterRe.MatchString(val) {
		return "1=0"
	}
	start, end := dateBound(val, false), dateBound(val, true)
	if start == "" || end == "" {
		return "1=0"
	}
	b.Args = append(b.Args, start, end)
	return "i.ingested_at BETWEEN ? AND ?"
}

func parseCompOp(val string) (string, string) {
	for _, op := range []string{">=", "<=", ">", "<", "="} {
		if strings.HasPrefix(val, op) {
			return op, val[len(op):]
		}
	}
	return "=", val
}

func compOf(val string, parse func(string) (any, bool)) (string, any, bool) {
	op, raw := parseCompOp(val)
	v, ok := parse(strings.TrimSpace(raw))
	return op, v, ok
}

// KB and KiB alike are 1024 bytes, the unit the UI displays.
func parseSizeValue(raw string) (any, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	rest := strings.TrimLeft(raw, "0123456789.-+")
	numStr := raw[:len(raw)-len(rest)]
	unit := strings.TrimSpace(strings.ToLower(rest))
	n, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return nil, false
	}
	var mult int64
	switch unit {
	case "", "b":
		mult = 1
	case "k", "kb", "kib":
		mult = 1 << 10
	case "m", "mb", "mib":
		mult = 1 << 20
	case "g", "gb", "gib":
		mult = 1 << 30
	case "t", "tb", "tib":
		mult = 1 << 40
	default:
		return nil, false
	}
	v := n * float64(mult)
	switch {
	case v >= math.MaxInt64:
		return int64(math.MaxInt64), true
	case v <= math.MinInt64:
		return int64(math.MinInt64), true
	}
	return int64(v), true
}

// ok reports that val is a range, even one that parses to 1=0.
func (b *WhereBuilder) tryRangeComp(template, val string, parseFrom, parseTo func(string) (any, bool)) (string, bool) {
	fromS, toS, ok := strings.Cut(val, "..")
	if !ok {
		return "", false
	}
	fromS, toS = strings.TrimSpace(fromS), strings.TrimSpace(toS)
	if fromS == "" && toS == "" {
		return "1=0", true
	}
	switch {
	case fromS == "":
		toV, ok := parseTo(toS)
		if !ok {
			return "1=0", true
		}
		b.Args = append(b.Args, toV)
		return fmt.Sprintf(template, "<="), true
	case toS == "":
		fromV, ok := parseFrom(fromS)
		if !ok {
			return "1=0", true
		}
		b.Args = append(b.Args, fromV)
		return fmt.Sprintf(template, ">="), true
	}
	fromV, ok := parseFrom(fromS)
	if !ok {
		return "1=0", true
	}
	toV, ok := parseTo(toS)
	if !ok {
		return "1=0", true
	}
	b.Args = append(b.Args, fromV, toV)
	return fmt.Sprintf(template, "BETWEEN ? AND"), true
}

func dateRangeBound(end bool) func(string) (any, bool) {
	return func(raw string) (any, bool) {
		if !dateFilterRe.MatchString(raw) {
			return "", false
		}
		v := dateBound(raw, end)
		return v, v != ""
	}
}

func ParseIntValue(s string) (any, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return nil, false
	}
	return n, true
}

func ParseFloatValue(s string) (any, bool) {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return nil, false
	}
	return n, true
}
