package search

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/tags"
)

type Query struct {
	Expr        Expr
	Sort        string // "created" | "newest" | "modified" | "filesize" | "resolution" | "width" | "height" | "color" | "filename" | "tagcount" | "random" | "order" | "similarity" | "id" | "data:PLUGIN.KEY"
	Order       string // "asc" | "desc"
	RandomSeed  int64
	Page        int // 1-based
	Limit       int
	PresetTotal *int
	SkipCount   bool
	// DeferCount leaves Total unknown rather than run the exact COUNT, when
	// the page itself can't tell it; Count answers it afterwards.
	DeferCount bool
	// After and Before read the page past or ahead of that image, under a
	// sort CursorPaging allows; Page then only labels it.
	After  int64
	Before int64
	// Cached opts into the adjacency cache. Text, the query as typed, and
	// CeilingLevel key its list: Expr is already ceiling-wrapped.
	Cached          bool
	Text            string
	CeilingLevel    string
	OrderCollection string
}

// DefaultSort is the gallery's order when the viewer has not chosen one.
const DefaultSort = "newest"

func (q Query) ListKey(src Source) string {
	if !q.Cached {
		return ""
	}
	return adjacencyKey(q.Text, q.Sort, q.Order, q.RandomSeed, q.CeilingLevel, src.extKey())
}

func Execute(ctx context.Context, src Source, q Query) (*SearchResult, error) {
	database := src.DB
	src.heldTalliesOnly = q.DeferCount
	started := time.Now()
	gen := src.Cache.gen()
	key := q.ListKey(src)
	page := max(q.Page, 1)
	limit := q.Limit
	if limit < 1 {
		limit = 40
	}
	// page comes unbounded from the URL; page*limit*DriverIDBoundMargin
	// must not overflow into a negative offset or slice bound.
	page = min(page, math.MaxInt/limit/DriverIDBoundMargin)

	// A preset total stays the caller's, which can differ from the list by
	// a row mid-ingest; only a random sort, with no cursor to page on,
	// reads the list under one.
	if key != "" && !q.SkipCount && (q.PresetTotal == nil || q.Sort == "random") {
		if ids, ok := src.Cache.Get(key); ok {
			res, err := executeFromCachedIDs(ctx, database, ids, page, limit, pageStart(ids, q, page, limit))
			if err == nil && q.PresetTotal != nil {
				res.Total = *q.PresetTotal
			}
			return res, err
		}
	}

	offset := (page - 1) * limit

	var cursor *keyCursor
	reverse := false
	if cursorID := cmp.Or(q.After, q.Before); cursorID != 0 && CursorPaging(q) {
		// A row deleted since the link was drawn falls back to the offset.
		if row, err := readCursorRow(ctx, database, cursorID); err == nil {
			c, _ := row.cursor(q.Sort, q.Order, 0)
			cursor, reverse = &c, q.After == 0
		}
	}

	var walkLegs [][]int64
	walking := false
	if cursor != nil || offset == 0 {
		walkLegs, walking = tagWalkLegs(src, q)
	}

	driverLegs, _ := PickAndDriverTag(database, q.Expr, q.Sort == "random" || sortsByData(q.Sort))

	// ids mostly rise with ingested_at, so a dense intersection's first pages
	// sit in the newest page*limit*DriverIDBoundMargin visible ids. asc wants
	// the other end, and missing: rows fall outside that walk.
	idBounded := false
	var boundTotal int
	if len(driverLegs) >= 2 && !walking &&
		(q.Sort == "" || q.Sort == "newest") &&
		q.Order != "asc" &&
		!containsMissingFilter(q.Expr) {
		if total, ok := FastTagTotal(src, q.Expr); ok {
			if visible, vOk := src.Tallies.VisibleCount(); vOk &&
				total*driverIDBoundDensityCutoff >= visible {
				targetOffset := (page * limit) * DriverIDBoundMargin
				var bound int64
				err := database.Read.QueryRowContext(ctx,
					`SELECT id FROM images INDEXED BY idx_images_ingested_visible
					 WHERE is_missing = 0
					 ORDER BY ingested_at DESC, id DESC
					 LIMIT 1 OFFSET ?`, targetOffset,
				).Scan(&bound)
				if err == nil {
					for i := range driverLegs {
						driverLegs[i].idBound = bound
					}
					idBounded = true
					boundTotal = total
				}
				// ErrNoRows: the library is smaller than the offset, so
				// there is nothing to cut.
			}
		}
	}

	where, args, hasMissingFilter, ceilingRewrote := VisibleWhere(src, q.Expr, driverLegs)
	unbound := func() {
		for i := range driverLegs {
			driverLegs[i].idBound = 0
		}
		where, args, _, _ = VisibleWhere(src, q.Expr, driverLegs)
		idBounded = false
	}

	orderClause, orderArgs, rankSeed, hasRankSeed := viewOrder(src, q.Expr, q.Sort, q.Order, q.RandomSeed, q.OrderCollection)

	// Similarity has no key column: COUNT and the scored ORDER BY would each
	// walk the whole match set for one page, so the fan runs first, on any
	// page. An empty or capped fan falls through rather than guess a total;
	// one that overran falls through too, and finishes in the background
	// under the fan lock so the next visit reads it from the cache.
	if q.Sort == "similarity" && hasRankSeed && key != "" &&
		!q.SkipCount && q.PresetTotal == nil && src.Cache.TryAcquireFan(key) {
		fanCtx, cancel := context.WithTimeout(context.Background(), FanBudget(time.Since(started), 0))
		ids := fanSimilarityIDs(fanCtx, src, rankSeed, q.Order, where, args)
		overran := fanCtx.Err() != nil
		cancel()
		switch {
		case len(ids) > 0 && len(ids) < AdjacencyCacheMaxIDs:
			src.Cache.ReleaseFan(key)
			src.Cache.set(key, ids, gen)
			return executeFromCachedIDs(ctx, database, ids, page, limit, (page-1)*limit)
		case overran:
			go finishSimilarityFan(src, key, gen, rankSeed, q.Order, where, slices.Clone(args))
		default:
			src.Cache.ReleaseFan(key)
			src.Cache.markFanOverBudget(key)
		}
	}

	var total int
	counted, totalIsBound, deferred := false, false, false
	switch {
	case q.SkipCount:
	case q.PresetTotal != nil:
		total = *q.PresetTotal
	default:
		counted = true
		var fast bool
		if total, totalIsBound, fast = fastTotal(src, q.Expr, hasMissingFilter); fast {
			break
		}
		if q.DeferCount {
			if n, ok := src.Cache.total(key); ok {
				total = n
				break
			}
			counted, deferred = false, true
			break
		}
		n, err := exactTotal(ctx, src, q.Expr)
		if err != nil {
			return nil, err
		}
		total = n
	}

	if counted && total == 0 {
		return &SearchResult{Page: page, Limit: limit, Total: 0}, nil
	}

	indexHint := SortIndexHint(database, q.Expr, q.Sort, hasMissingFilter, ceilingRewrote)

	// The planner drives from a multi-leg INTERSECT anyway; the pin only turns
	// each probe into a skip-scan of the partial index instead of a rowid seek.
	// The id-only fan keeps it: read to the end, its ordered covering scan wins.
	dataHint := indexHint
	if len(driverLegs) >= 2 {
		dataHint = ""
	}

	readPage := func() ([]item.Image, error) {
		cond, sort, tailArgs, skip := where, orderClause, orderArgs, offset
		if cursor != nil {
			cmpSQL := cursor.nextCmp
			sort, tailArgs, skip = cursor.nextSort, cursor.at, 0
			if reverse {
				cmpSQL, sort = cursor.prevCmp, cursor.prevSort
			}
			cond += " AND " + cmpSQL
		}
		dataSQL := fmt.Sprintf(
			"SELECT "+item.ImageRowColumns()+`
			 FROM images i%s
			 WHERE %s
			 %s
			 LIMIT ? OFFSET ?`,
			dataHint, cond, sort,
		)
		dataArgs := append(slices.Concat(args, tailArgs), limit, skip)
		images, err := db.QueryAllContext(ctx, database.Read, scanImageRow, dataSQL, dataArgs...)
		if err != nil {
			return nil, fmt.Errorf("data query: %w", err)
		}
		if reverse {
			slices.Reverse(images)
		}
		return images, nil
	}

	var images []item.Image
	var err error
	walked := false
	if walking {
		up := (q.Order == "asc") != reverse
		var from int64
		if cursor != nil {
			from = cmp.Or(q.After, q.Before)
		}
		residual, residualArgs := BuildWherePerRow(q.Expr, src)
		w := newTagWalk(database, walkLegs, up, idBoundStart(q.Expr, up, walkStart(from, up)))
		if images, walked, err = walkPage(ctx, database, w, residual, residualArgs, limit); err != nil {
			return nil, err
		}
		if walked && reverse {
			slices.Reverse(images)
		}
	}
	if !walked {
		if images, err = readPage(); err != nil {
			return nil, err
		}
	}
	// The fast total is an upper bound, so a window that holds too few rows
	// may only mean the matches are older than it.
	if idBounded && len(images) < limit && boundTotal > offset+len(images) {
		unbound()
		if images, err = readPage(); err != nil {
			return nil, err
		}
	}
	// A short first page holds every match, so it is the exact total. A
	// page read from a cursor starts or ends at it, whatever its label says.
	if counted && totalIsBound && offset == 0 && cursor == nil && len(images) < limit {
		total = len(images)
	}
	unknown := false
	if deferred {
		switch {
		case len(images) < limit && (len(images) > 0 || offset == 0) && !reverse:
			total = offset + len(images)
			if total == 0 {
				src.Cache.setTotal(key, 0, gen)
			}
		case len(images) == 0:
			// A page past the end needs the total to clamp to.
			if total, err = exactTotal(ctx, src, q.Expr); err != nil {
				return nil, err
			}
		default:
			unknown = true
		}
	}

	// Page 1 fans after the answer: a page flip or prev/next that beats it
	// takes the cursor path. The fan drops the recent-id bound, which only
	// holds for this page.
	if key != "" && (unknown || total > 0 && total <= AdjacencyCacheMaxIDs) {
		if !unknown && len(images) == total {
			ids := make([]int64, len(images))
			for i, img := range images {
				ids[i] = img.ID
			}
			src.Cache.set(key, ids, gen)
		} else if _, filled := src.Cache.Get(key); page == 1 && !filled && src.Cache.tryAcquireBackgroundFan(key) {
			if idBounded {
				unbound()
			}
			n := total
			if unknown {
				n = AdjacencyCacheMaxIDs + 1
			}
			go finishFan(src, key, gen, indexHint, where, slices.Clone(args), orderClause, slices.Clone(orderArgs), n)
		}
	}

	return &SearchResult{
		Page:         page,
		Limit:        limit,
		Total:        total,
		TotalUnknown: unknown,
		Results:      images,
	}, nil
}

// fastTotal's ok is false when only the exact COUNT can answer.
func fastTotal(src Source, expr Expr, hasMissingFilter bool) (total int, bound, ok bool) {
	// The fast counts are visible-only, which a missing: filter doesn't
	// want.
	if hasMissingFilter || ceilingWrapsLoneLiteral(expr) {
		return 0, false, false
	}
	n, ok := FastTagTotal(src, expr)
	return n, ok && !fastTotalExact(expr), ok
}

func exactTotal(ctx context.Context, src Source, expr Expr) (int, error) {
	where, args := exactCountWhere(src, expr)
	var total int
	if err := src.DB.Read.QueryRowContext(ctx, "SELECT COUNT(*) FROM images i WHERE "+where, args...).Scan(&total); err != nil {
		return 0, fmt.Errorf("count query: %w", err)
	}
	return total, nil
}

// CursorPaging reports whether q's sort can read a page from a row's key:
// random and similarity have none to seek on, and a pinned collection sorts
// by a position only its own legs walk.
func CursorPaging(q Query) bool {
	switch q.Sort {
	case "", "newest", "filesize", "created", "modified", "resolution", "width", "height", "color", "filename", "tagcount":
		return true
	case "order":
		return q.OrderCollection == ""
	}
	return false
}

// pageStart is where q's page begins in its cached list: next to its cursor
// when the list holds it, else at the page's offset.
func pageStart(ids []int64, q Query, page, limit int) int {
	if CursorPaging(q) {
		if i := slices.Index(ids, q.After); q.After != 0 && i >= 0 {
			return i + 1
		}
		if i := slices.Index(ids, q.Before); q.Before != 0 && i >= 0 {
			return max(i-limit, 0)
		}
	}
	return (page - 1) * limit
}

// Count is the total an Execute under DeferCount left unknown: the cached
// list's length once a fan has filled it, a fast count whose tally the
// page did not wait for, else the exact COUNT.
func Count(ctx context.Context, src Source, q Query) (int, error) {
	key := q.ListKey(src)
	if ids, ok := src.Cache.Get(key); ok {
		return len(ids), nil
	}
	if n, ok := src.Cache.total(key); ok {
		return n, nil
	}
	if n, bound, ok := fastTotal(src, q.Expr, containsMissingFilter(q.Expr)); ok && !bound {
		return n, nil
	}
	gen := src.Cache.gen()
	n, err := exactTotal(ctx, src, q.Expr)
	if err == nil {
		src.Cache.setTotal(key, n, gen)
	}
	return n, err
}

func scanImageRow(rows *sql.Rows) (item.Image, error) { return item.ScanImageRow(rows) }

func executeFromCachedIDs(ctx context.Context, database *db.DB, ids []int64, page, limit, offset int) (*SearchResult, error) {
	total := len(ids)
	if offset >= total {
		return &SearchResult{Page: page, Limit: limit, Total: total}, nil
	}
	end := min(offset+limit, total)
	pageIDs := ids[offset:end]

	placeholders, args := db.InPlaceholders(pageIDs)
	sql := fmt.Sprintf(
		"SELECT "+item.ImageRowColumns()+" FROM images i WHERE i.id IN (%s)", placeholders,
	)
	images, err := db.QueryAllContext(ctx, database.Read, scanImageRow, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("cached id fetch: %w", err)
	}
	byID := make(map[int64]item.Image, len(images))
	for _, img := range images {
		byID[img.ID] = img
	}
	out := make([]item.Image, 0, len(pageIDs))
	for _, id := range pageIDs {
		if img, ok := byID[id]; ok {
			out = append(out, img)
		}
	}
	return &SearchResult{
		Page:    page,
		Limit:   limit,
		Total:   total,
		Results: out,
	}, nil
}

// finishFan releases the background fan its caller took. An empty fan holds
// the key off like an overrun: either way the next page 1 would pay it again.
func finishFan(src Source, key string, gen uint64, indexHint, where string, args []any, orderClause string, orderArgs []any, n int) {
	defer src.Cache.releaseBackgroundFan(key)
	ctx, cancel := context.WithTimeout(context.Background(), fanBackgroundBudget)
	defer cancel()
	ids := FetchSortedMatchIDs(ctx, src.DB, indexHint, where, args, orderClause, orderArgs, n)
	if len(ids) == 0 || len(ids) > AdjacencyCacheMaxIDs {
		src.Cache.markFanOverBudget(key)
		return
	}
	src.Cache.set(key, ids, gen)
}

// FetchSortedMatchIDs returns nil on any error, a cancelled ctx included:
// a truncated list would shrink the total and cut prev/next off mid-set.
func FetchSortedMatchIDs(ctx context.Context, database *db.DB, indexHint, where string, args []any, orderClause string, orderArgs []any, total int) []int64 {
	n := min(total, AdjacencyCacheMaxIDs+1)
	sql := fmt.Sprintf(
		`SELECT i.id FROM images i%s WHERE %s %s LIMIT ?`,
		indexHint, where, orderClause,
	)
	qargs := append(slices.Concat(args, orderArgs), n)
	ids, err := db.QueryIDsContext(ctx, database.Read, sql, qargs...)
	if err != nil {
		return nil
	}
	return ids
}

// The random key has no index, so the cursor temp-sorts every match; an
// id bucket bounds that sort, at the cost of prev/next stopping at the
// bucket's edge.
const RandomAdjacencyBucketSize = 2000

// Without a bucket the sort-key cursor can walk arbitrarily far between
// sparse matches. Wider than the random bucket because newest and
// filesize are the usual navigation sorts.
const AndAdjacencyBucketSize = 10000

// orderCursor must match BuildOrder's sort=order total order.
func orderCursor(series string, order sql.NullInt64, id int64, desc bool) (before, after, fwd, rev string, args []any) {
	lt, gt, asc, dsc := "<", ">", "ASC", "DESC"
	if desc {
		lt, gt, asc, dsc = gt, lt, dsc, asc
	}
	fwd = "ORDER BY i.series " + asc + ", i.series_order IS NULL, i.series_order " + asc + ", i.id " + asc
	rev = "ORDER BY i.series " + dsc + ", i.series_order IS NULL DESC, i.series_order " + dsc + ", i.id " + dsc
	before, after = "(i.series "+lt+" ? OR (i.series = ? AND ", "(i.series "+gt+" ? OR (i.series = ? AND "
	if order.Valid {
		before += "i.series_order IS NOT NULL AND (i.series_order, i.id) " + lt + " (?, ?)))"
		after += "(i.series_order IS NULL OR (i.series_order, i.id) " + gt + " (?, ?))))"
		return before, after, fwd, rev, []any{series, series, order.Int64, id}
	}
	before += "(i.series_order IS NOT NULL OR (i.series_order IS NULL AND i.id " + lt + " ?))))"
	after += "i.series_order IS NULL AND i.id " + gt + " ?))"
	return before, after, fwd, rev, []any{series, series, id}
}

type CollectionLeg struct {
	SeekSQL  string
	sort     string
	SeekArgs []any
}

const (
	positionedGroup = "(pc.position IS NULL) = 0"
	// The second term pins the position column, so the reading index seeks pc.image_id.
	unpositionedGroup = "(pc.position IS NULL) = 1 AND pc.position IS NULL"
)

// The legs run nearest group first and must match collectionOrderClause. Each
// group seeks on its own: a desc walk mixes directions one index scan can't follow.
func collectionCursor(pos sql.NullInt64, id int64, desc bool) (prev, next []CollectionLeg) {
	fwd, rev, after, before := "ASC", "DESC", ">", "<"
	if desc {
		fwd, rev, after, before = rev, fwd, before, after
	}
	byPosition := func(dir string) string { return "ORDER BY pc.position " + dir + ", pc.image_id " + dir }
	byID := func(dir string) string { return "ORDER BY pc.image_id " + dir }
	if pos.Valid {
		args := []any{pos.Int64, id}
		prev = []CollectionLeg{{positionedGroup + " AND (pc.position, pc.image_id) " + before + " (?, ?)", byPosition(rev), args}}
		next = []CollectionLeg{
			{positionedGroup + " AND (pc.position, pc.image_id) " + after + " (?, ?)", byPosition(fwd), args},
			{unpositionedGroup, byID(fwd), nil},
		}
		return prev, next
	}
	prev = []CollectionLeg{
		{unpositionedGroup + " AND pc.image_id " + before + " ?", byID(rev), []any{id}},
		{positionedGroup, byPosition(rev), nil},
	}
	next = []CollectionLeg{{unpositionedGroup + " AND pc.image_id " + after + " ?", byID(fwd), []any{id}}}
	return prev, next
}

// keyCursor holds the rows before and after one image in a view order: the
// predicate each side seeks with and the ORDER BY that walks away from it.
type keyCursor struct {
	keyCol   string
	prevCmp  string
	nextCmp  string
	prevSort string
	nextSort string
	at       []any
}

type cursorRow struct {
	id          int64
	ingestedAt  string
	fileSize    int64
	series      string
	seriesOrder sql.NullInt64
	width       sql.NullInt64
	height      sql.NullInt64
	basename    string
	tagCount    int64
	createdNS   sql.NullInt64
	modifiedNS  sql.NullInt64
	colorBucket sql.NullInt64
}

func readCursorRow(ctx context.Context, database *db.DB, id int64) (cursorRow, error) {
	r := cursorRow{id: id}
	err := database.Read.QueryRowContext(ctx,
		`SELECT i.ingested_at, i.file_size, i.series, i.series_order, i.width, i.height, i.basename_lower, i.tag_count, i.color_bucket,
		        `+canonicalTimeSQL("created_unix", "created_nsec")+`, `+canonicalTimeSQL("mtime_unix", "mtime_nsec")+`
		   FROM images i WHERE i.id = ?`, id,
	).Scan(&r.ingestedAt, &r.fileSize, &r.series, &r.seriesOrder, &r.width, &r.height, &r.basename, &r.tagCount, &r.colorBucket, &r.createdNS, &r.modifiedNS)
	return r, err
}

// canonicalTimeSQL is the canonical path's full-precision timestamp as a
// single integer, or NULL when its seconds column says it was never recorded.
// The scalar subquery never duplicates an image when aliases exist.
func canonicalTimeSQL(secCol, nsecCol string) string {
	return "(SELECT CASE WHEN ip." + secCol + " != 0 THEN ip." + secCol + " * 1000000000 + ip." + nsecCol + " END" +
		" FROM image_paths ip WHERE ip.image_id = i.id AND ip.is_canonical = 1 LIMIT 1)"
}

func colorMissingSQL() string {
	return fmt.Sprintf("(i.color_bucket IS NULL OR i.color_bucket = %d)", item.ColorNeutral)
}

func colorKeySQL() string {
	return "CASE WHEN " + colorMissingSQL() + " THEN 0 ELSE i.color_bucket END"
}

// nullableKeyCursor is the total order (missing state, key, id), with the
// missing state always first and the key and id in the requested direction.
// The comparisons and ORDER BYs walk the same order as BuildOrder.
func nullableKeyCursor(keyExpr, missingExpr string, known bool, key, id int64, order string) keyCursor {
	c := keyCursor{keyCol: keyExpr}
	lt, gt, asc, desc := "<", ">", "ASC", "DESC"
	if order == "desc" {
		lt, gt, asc, desc = ">", "<", "DESC", "ASC"
	}
	c.prevSort = fmt.Sprintf("ORDER BY %s DESC, %s %s, i.id %s", missingExpr, keyExpr, desc, desc)
	c.nextSort = fmt.Sprintf("ORDER BY %s ASC, %s %s, i.id %s", missingExpr, keyExpr, asc, asc)
	if known {
		c.prevCmp = fmt.Sprintf("(%s = 0 AND (%s, i.id) %s (?, ?))", missingExpr, keyExpr, lt)
		c.nextCmp = fmt.Sprintf("((%s = 1) OR (%s = 0 AND (%s, i.id) %s (?, ?)))", missingExpr, missingExpr, keyExpr, gt)
		c.at = []any{key, id}
		return c
	}
	c.prevCmp = fmt.Sprintf("((%s = 0) OR (%s = 1 AND i.id %s ?))", missingExpr, missingExpr, lt)
	c.nextCmp = fmt.Sprintf("(%s = 1 AND i.id %s ?)", missingExpr, gt)
	c.at = []any{id}
	return c
}

// cursor's ok is false for an unseeded random sort, which has no key.
func (r cursorRow) cursor(sort, order string, seed int64) (keyCursor, bool) {
	var c keyCursor
	order = cmp.Or(order, DefaultOrder(sort))
	if sort == "order" {
		c.prevCmp, c.nextCmp, c.nextSort, c.prevSort, c.at = orderCursor(r.series, r.seriesOrder, r.id, order == "desc")
		return c, true
	}
	var keyVal any
	switch sort {
	case "random":
		if seed == 0 {
			return c, false
		}
		// %d emits only digits, so the seed interpolation is
		// injection-safe. db.RandomSortKey must hash as random_key()
		// does, or the cursor compares two key spaces.
		c.keyCol = fmt.Sprintf("random_key(i.id, %d)", seed)
		keyVal = int64(db.RandomSortKey(r.id, seed))
	case "filesize":
		c.keyCol = "i.file_size"
		keyVal = r.fileSize
	case "id":
		c.keyCol = "i.id"
		keyVal = r.id
	case "filename":
		c.keyCol = "i.basename_lower"
		keyVal = r.basename
	case "tagcount":
		c.keyCol = "i.tag_count"
		keyVal = r.tagCount
	case "resolution":
		keyExpr := "(i.width * i.height)"
		return nullableKeyCursor(keyExpr, "(i.width IS NULL OR i.height IS NULL)",
			r.width.Valid && r.height.Valid, cmp.Or(r.width.Int64, 0)*cmp.Or(r.height.Int64, 0), r.id, order), true
	case "width":
		return nullableKeyCursor("i.width", "i.width IS NULL", r.width.Valid, r.width.Int64, r.id, order), true
	case "height":
		return nullableKeyCursor("i.height", "i.height IS NULL", r.height.Valid, r.height.Int64, r.id, order), true
	case "color":
		known := r.colorBucket.Valid && r.colorBucket.Int64 != item.ColorNeutral
		key := int64(0)
		if known {
			key = r.colorBucket.Int64
		}
		return nullableKeyCursor(colorKeySQL(), colorMissingSQL(), known, key, r.id, order), true
	case "created":
		keyExpr := canonicalTimeSQL("created_unix", "created_nsec")
		return nullableKeyCursor(keyExpr, "("+keyExpr+") IS NULL", r.createdNS.Valid, r.createdNS.Int64, r.id, order), true
	case "modified":
		keyExpr := canonicalTimeSQL("mtime_unix", "mtime_nsec")
		return nullableKeyCursor(keyExpr, "("+keyExpr+") IS NULL", r.modifiedNS.Valid, r.modifiedNS.Int64, r.id, order), true
	default: // "newest"
		c.keyCol = "i.ingested_at"
		keyVal = r.ingestedAt
	}

	// Row values, not the equivalent OR: only `(A, id) < (?, ?)`
	// seeks the (A, id) index.
	lt, gt, asc, desc := "<", ">", "ASC", "DESC"
	if order != "asc" && sort != "random" {
		lt, gt, asc, desc = gt, lt, desc, asc
	}
	c.prevCmp = fmt.Sprintf("(%s, i.id) %s (?, ?)", c.keyCol, lt)
	c.nextCmp = fmt.Sprintf("(%s, i.id) %s (?, ?)", c.keyCol, gt)
	c.prevSort = fmt.Sprintf("ORDER BY %s %s, i.id %[2]s", c.keyCol, desc)
	c.nextSort = fmt.Sprintf("ORDER BY %s %s, i.id %[2]s", c.keyCol, asc)
	c.at = []any{keyVal, r.id}
	return c, true
}

type adjacencyPlan struct {
	keyCursor
	WhereSQL     string
	args         []any
	indexHint    string
	folderActive bool
	folderEq     string
	folderLo     string
	folderHi     string
	collOrder    bool
	collName     string
	CollPrev     []CollectionLeg
	CollNext     []CollectionLeg
	Usable       bool // false for an unseeded random sort
}

func BuildAdjacencyPlan(ctx context.Context, src Source, q Query, currentID int64, driverLegs []AndDriverLeg, bucketed bool, bucketLo, bucketHi int64) (adjacencyPlan, error) {
	database := src.DB
	var p adjacencyPlan
	row, err := readCursorRow(ctx, database, currentID)
	if err != nil {
		return p, err
	}

	p.collOrder = q.Sort == "order" && q.OrderCollection != ""
	expr := q.Expr
	if p.collOrder {
		expr = withoutAndedLeaves(expr, func(e Expr) bool {
			f, ok := e.(FilterExpr)
			return ok && f.Key == "collection" && strings.EqualFold(f.Val, q.OrderCollection)
		})
	}
	where, args, hasMissingFilter, ceilingRewrote := buildWhereDBDriverFull(expr, src, driverLegs)
	where, args = applyAndDriver(where, args, driverLegs)

	// The folder legs carry the folder predicate, so the per-image where
	// would repeat it.
	p.folderActive, p.folderEq, p.folderLo, p.folderHi = detectPureFolder(q.Expr)
	// sort=order has no single key column for the folder UNION-ALL legs.
	if q.Sort == "order" || q.Sort == "created" || q.Sort == "modified" || q.Sort == "resolution" ||
		q.Sort == "width" || q.Sort == "height" || q.Sort == "color" {
		p.folderActive = false
	}
	if p.folderActive {
		where = ""
		args = args[:0]
	}

	where = andDefaultVisible(where, hasMissingFilter)

	if bucketed {
		where = where + " AND i.id BETWEEN ? AND ?"
		args = append(args, bucketLo, bucketHi)
	}

	var pcPos sql.NullInt64
	if p.collOrder {
		// No membership reads as a NULL position, which sorts in the
		// trailing group.
		_ = database.Read.QueryRowContext(ctx,
			`SELECT position FROM image_collections WHERE image_id = ? AND name = ?`,
			currentID, q.OrderCollection).Scan(&pcPos)
	}

	if p.collOrder {
		p.collName = q.OrderCollection
		p.CollPrev, p.CollNext = collectionCursor(pcPos, currentID, q.Order == "desc")
	} else {
		c, ok := row.cursor(q.Sort, q.Order, q.RandomSeed)
		if !ok {
			return p, nil
		}
		p.keyCursor = c
	}

	p.indexHint = SortIndexHint(database, q.Expr, q.Sort, hasMissingFilter, ceilingRewrote)
	p.WhereSQL, p.args = where, args
	p.Usable = true
	return p, nil
}

// CROSS JOIN drives from the membership, so the walk rides the label's reading index.
func (p adjacencyPlan) collectionRows(sel string, leg CollectionLeg, tail string) (string, []any) {
	query := "SELECT " + sel + " FROM image_collections pc CROSS JOIN images i ON i.id = pc.image_id WHERE pc.name = ? AND " +
		p.WhereSQL + " AND " + leg.SeekSQL + tail
	return query, slices.Concat([]any{p.collName}, p.args, leg.SeekArgs)
}

func (p adjacencyPlan) CollectionNeighbour(legs []CollectionLeg) (string, []any) {
	subs := make([]string, 0, len(legs)+1)
	var args []any
	for _, leg := range legs {
		sub, subArgs := p.collectionRows("i.id", leg, " "+leg.sort+" LIMIT 1")
		subs = append(subs, "("+sub+")")
		args = append(args, subArgs...)
	}
	return "SELECT COALESCE(" + strings.Join(append(subs, "NULL"), ", ") + ")", args
}

func (p adjacencyPlan) CollectionPreceding() (string, []any) {
	legs := make([]string, 0, len(p.CollPrev))
	var args []any
	for _, leg := range p.CollPrev {
		rows, legArgs := p.collectionRows("1", leg, "")
		legs = append(legs, rows)
		args = append(args, legArgs...)
	}
	return strings.Join(legs, " UNION ALL "), args
}

func ExecuteAdjacent(ctx context.Context, src Source, q Query, currentID int64) (*int64, *int64, error) {
	database := src.DB
	if ids, ok := src.Cache.Get(q.ListKey(src)); ok {
		prev, next := findInAdjacencyList(ids, currentID)
		return prev, next, nil
	}

	// No key column to seek on, so the neighbours come from the ranked list.
	if q.Sort == "similarity" || sortsByData(q.Sort) {
		ids := rankedMatchIDs(ctx, src, q)
		if len(ids) == 0 {
			return nil, nil, nil
		}
		prev, next := findInAdjacencyList(ids, currentID)
		return prev, next, nil
	}

	if legs, ok := tagWalkLegs(src, q); ok {
		if prev, next, walked, err := walkAdjacent(ctx, src, q, legs, currentID); err != nil || walked {
			return prev, next, err
		}
	}

	if anyLeaf(q.Expr, isTagCountCategory) {
		if ids := fanAdjacencyIDs(src, q); slices.Contains(ids, currentID) {
			prev, next := findInAdjacencyList(ids, currentID)
			return prev, next, nil
		}
	}

	// Decided first so the driver legs can be cut to the bucket: unbounded, an
	// INTERSECT of popular legs materialises far more rows than a bucket holds.
	// Small candidate sets skip it, as a bucket would rarely hold a second match.
	smallCandidate := false
	if total, ok := adjacencyTotalEstimate(src, q.Expr); ok && total < FastApproxThreshold {
		smallCandidate = true
	}

	bucketLo, bucketHi := int64(0), int64(0)
	bucketed := false
	switch {
	case smallCandidate:
	case q.Sort == "random" && containsTagPredicate(q.Expr):
		bucketLo = (currentID / RandomAdjacencyBucketSize) * RandomAdjacencyBucketSize
		bucketHi = bucketLo + RandomAdjacencyBucketSize - 1
		bucketed = true
	case (q.Sort == "" || q.Sort == "newest" || q.Sort == "filesize") &&
		expensiveAdjacencyTags(q.Expr):
		bucketLo = (currentID / AndAdjacencyBucketSize) * AndAdjacencyBucketSize
		bucketHi = bucketLo + AndAdjacencyBucketSize - 1
		bucketed = true
	}

	var driverLegs []AndDriverLeg
	if !bucketed {
		driverLegs, _ = PickAndDriverTag(database, q.Expr, q.Sort == "random")
	} else {
		driverLegs, _ = PickAndDriverTag(database, q.Expr, true)
		for i := range driverLegs {
			driverLegs[i].idBound = bucketLo
			driverLegs[i].idBoundHi = bucketHi
		}
	}

	p, err := BuildAdjacencyPlan(ctx, src, q, currentID, driverLegs, bucketed, bucketLo, bucketHi)
	if err != nil || !p.Usable {
		return nil, nil, nil
	}

	if p.collOrder {
		neighbour := func(legs []CollectionLeg) *int64 {
			query, qargs := p.CollectionNeighbour(legs)
			var id sql.NullInt64
			if err := database.Read.QueryRowContext(ctx, query, qargs...).Scan(&id); err != nil || !id.Valid {
				return nil
			}
			return &id.Int64
		}
		return neighbour(p.CollPrev), neighbour(p.CollNext), nil
	}

	lookup := func(cursorCmp, sort string, cursorArgs []any) *int64 {
		var sql string
		var qargs []any
		if p.folderActive {
			// Two seeks on idx_images_folder_nocase_visible; SQLite plans
			// the OR of the equality and the range as a full index scan
			// plus a temp sort.
			outer := strings.ReplaceAll(strings.ReplaceAll(sort, p.keyCol, "k"), "i.id", "id")
			legSQL := "SELECT i.id AS id, " + p.keyCol + " AS k FROM images i INDEXED BY idx_images_folder_nocase_visible WHERE %s AND " + p.WhereSQL + " AND " + cursorCmp + " " + sort + " LIMIT 1"
			sql = "SELECT id FROM (SELECT * FROM (" + fmt.Sprintf(legSQL, "i.folder_path = ? COLLATE NOCASE") +
				") UNION ALL SELECT * FROM (" + fmt.Sprintf(legSQL, "i.folder_path >= ? COLLATE NOCASE AND i.folder_path < ? COLLATE NOCASE") +
				")) " + outer + " LIMIT 1"
			qargs = slices.Concat(
				[]any{p.folderEq}, p.args, cursorArgs,
				[]any{p.folderLo, p.folderHi}, p.args, cursorArgs,
			)
		} else {
			qargs = slices.Concat(p.args, cursorArgs)
			sql = fmt.Sprintf("SELECT i.id FROM images i%s WHERE %s AND %s %s LIMIT 1",
				p.indexHint, p.WhereSQL, cursorCmp, sort)
		}
		var id int64
		if err := database.Read.QueryRowContext(ctx, sql, qargs...).Scan(&id); err != nil {
			return nil
		}
		return &id
	}
	return lookup(p.prevCmp, p.prevSort, p.at), lookup(p.nextCmp, p.nextSort, p.at), nil
}

// finishSimilarityFan releases the fan lock its caller took.
func finishSimilarityFan(src Source, key string, gen uint64, seed tags.OverlapSeed, order, where string, args []any) {
	defer src.Cache.ReleaseFan(key)
	tallyCtx, stop := context.WithTimeout(context.Background(), CountedTagsBudget)
	_, _ = src.Tallies.CountedTagTotals(tallyCtx, seed.MaxUsage)
	stop()
	ctx, cancel := context.WithTimeout(context.Background(), fanBackgroundBudget)
	defer cancel()
	ids := fanSimilarityIDs(ctx, src, seed, order, where, args)
	if len(ids) == 0 || len(ids) >= AdjacencyCacheMaxIDs {
		src.Cache.markFanOverBudget(key)
		return
	}
	src.Cache.set(key, ids, gen)
}

// Each cursor statement would redo the grouped tagcount:<category> pass, so
// a miss fans the whole list once and the walk that follows reads it from the
// cache. nil when another request holds the fan or it overran its budget.
func fanAdjacencyIDs(src Source, q Query) []int64 {
	key := q.ListKey(src)
	if !src.Cache.TryAcquireFan(key) {
		return nil
	}
	defer src.Cache.ReleaseFan(key)
	gen := src.Cache.gen()
	driverLegs, _ := PickAndDriverTag(src.DB, q.Expr, q.Sort == "random")
	where, args, hasMissingFilter, ceilingRewrote := VisibleWhere(src, q.Expr, driverLegs)
	orderClause, orderArgs, _, _ := viewOrder(src, q.Expr, q.Sort, q.Order, q.RandomSeed, q.OrderCollection)
	indexHint := SortIndexHint(src.DB, q.Expr, q.Sort, hasMissingFilter, ceilingRewrote)
	fanCtx, cancel := context.WithTimeout(context.Background(), FanBudget(0, 0))
	ids := FetchSortedMatchIDs(fanCtx, src.DB, indexHint, where, args, orderClause, orderArgs, AdjacencyCacheMaxIDs)
	cancel()
	if len(ids) == 0 || len(ids) >= AdjacencyCacheMaxIDs {
		src.Cache.markFanOverBudget(key)
		return nil
	}
	src.Cache.set(key, ids, gen)
	return ids
}

// RankInQuery is 0-based and -1 when it has no useful answer. A sparse
// predicate can walk far before reaching the rank cap, so callers pass a
// deadline.
func RankInQuery(ctx context.Context, src Source, q Query, currentID int64) (int, error) {
	database := src.DB
	// The cursor COUNT has no score column to compare against.
	if q.Sort == "similarity" || sortsByData(q.Sort) {
		return slices.Index(rankedMatchIDs(ctx, src, q), currentID), nil
	}

	// A lone leaf is materialised only while that is cheaper than the
	// cursor's walk to currentID; random sort, with no index to walk,
	// takes it regardless.
	allowSingle := q.Sort == "random"
	if total, ok := FastTagTotal(src, q.Expr); !ok || total <= FastApproxThreshold {
		allowSingle = true
	}
	driverLegs, _ := PickAndDriverTag(database, q.Expr, allowSingle)

	// No bucket: the COUNT must see every row before currentID.
	p, err := BuildAdjacencyPlan(ctx, src, q, currentID, driverLegs, false, 0, 0)
	if err != nil {
		return -1, err
	}
	if !p.Usable {
		return -1, nil
	}

	var rows string
	var qargs []any
	if p.collOrder {
		rows, qargs = p.CollectionPreceding()
	} else if p.folderActive {
		legSQL := "SELECT 1 FROM images i INDEXED BY idx_images_folder_nocase_visible WHERE %s AND " + p.WhereSQL + " AND " + p.prevCmp
		rows = fmt.Sprintf(legSQL, "i.folder_path = ? COLLATE NOCASE") +
			" UNION ALL " +
			fmt.Sprintf(legSQL, "i.folder_path >= ? COLLATE NOCASE AND i.folder_path < ? COLLATE NOCASE")
		qargs = slices.Concat(
			[]any{p.folderEq}, p.args, p.at,
			[]any{p.folderLo, p.folderHi}, p.args, p.at,
		)
	} else {
		rows = fmt.Sprintf(
			"SELECT 1 FROM images i%s WHERE %s AND %s",
			p.indexHint, p.WhereSQL, p.prevCmp,
		)
		qargs = slices.Concat(p.args, p.at)
	}

	var rank int
	if err := database.Read.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM ("+rows+" LIMIT ?)",
		append(qargs, RankInQueryMaxRank+1)...,
	).Scan(&rank); err != nil {
		return -1, err
	}
	if rank > RankInQueryMaxRank {
		return -1, nil
	}
	return rank, nil
}

func rankedMatchIDs(ctx context.Context, src Source, q Query) []int64 {
	if q.Sort == "similarity" {
		return similarityMatchIDs(ctx, src, q)
	}
	return dataMatchIDs(ctx, src, q)
}

func viewOrder(src Source, expr Expr, sort, order string, seed int64, collection string) (string, []any, tags.OverlapSeed, bool) {
	switch {
	case sort == "order" && collection != "":
		clause, args := collectionOrderClause(collection, order)
		return clause, args, tags.OverlapSeed{}, false
	case sort == "similarity":
		if rankSeed, ok := similarityRankSeed(src, expr); ok {
			clause, args := similarityOrderClause(rankSeed, order)
			return clause, args, rankSeed, true
		}
	}
	if plugin, key, ok := DataSort(sort); ok {
		clause, args := dataOrderClause(plugin, key, order)
		return clause, args, tags.OverlapSeed{}, false
	}
	return BuildOrder(sort, order, seed), nil, tags.OverlapSeed{}, false
}

// Scope names images by query under the viewer's rating ceiling, so it never
// takes in rows the operator cannot see; delete-all walks it, so a term the
// executor honours and the scope ignores would delete everything.
type Scope struct {
	expr            Expr
	level           string
	viewOrder       bool
	sort            string
	order           string
	randomSeed      int64
	orderCollection string
	among           string
}

// NewScope takes the ceiling level as the rating cookie holds it; "" means
// none.
func NewScope(expr Expr, level string) Scope {
	return Scope{expr: expr, level: level}
}

// InViewOrder is only for jobs that depend on position: a sort without a
// covering index temp-sorts the whole set.
func (sc Scope) InViewOrder(sort, order string, seed int64) Scope {
	sort = cmp.Or(sort, DefaultSort)
	order = cmp.Or(order, DefaultOrder(sort))
	sc.viewOrder, sc.sort, sc.order, sc.randomSeed = true, sort, order, seed
	if sort == "order" {
		sc.orderCollection = PinnedCollectionName(sc.expr)
	}
	return sc
}

// Among narrows the scope to ids, read as one json_each parameter: a pick
// can pass SQLite's 32766-parameter cap.
func (sc Scope) Among(ids []int64) Scope {
	b, _ := json.Marshal(ids)
	sc.among = string(b)
	return sc
}

func (sc Scope) Stream(src Source, visit func(id int64) error) error {
	expr, order, orderArgs := sc.ordered(src)
	return streamScope(src, expr, sc.among, order, orderArgs, visit)
}

// FirstIDs reads the scope's head under a LIMIT, so a sort without a
// covering index keeps the top n rather than sorting the whole set out.
func (sc Scope) FirstIDs(src Source, n int) ([]int64, error) {
	expr, order, orderArgs := sc.ordered(src)
	var ids []int64
	return ids, streamScope(src, expr, sc.among, order+" LIMIT ?", append(orderArgs, n), func(id int64) error {
		ids = append(ids, id)
		return nil
	})
}

func (sc Scope) ordered(src Source) (Expr, string, []any) {
	expr := ApplyCeiling(sc.expr, sc.level)
	order, orderArgs := "ORDER BY i.id", []any(nil)
	if sc.viewOrder {
		order, orderArgs, _, _ = viewOrder(src, expr, sc.sort, sc.order, sc.randomSeed, sc.orderCollection)
	}
	return expr, order, orderArgs
}

func (sc Scope) IDs(src Source) ([]int64, error) {
	var ids []int64
	return ids, sc.Stream(src, func(id int64) error {
		ids = append(ids, id)
		return nil
	})
}

func streamScope(src Source, expr Expr, among, orderBy string, orderArgs []any, visit func(id int64) error) error {
	database := src.DB
	driverLegs, _ := PickAndDriverTag(database, expr, false)
	where, args, _, _ := VisibleWhere(src, expr, driverLegs)
	if among != "" {
		where = "(" + where + ") AND i.id IN (SELECT value FROM json_each(?))"
		args = append(args, among)
	}

	rows, err := database.Read.Query(
		"SELECT i.id FROM images i WHERE "+where+" "+orderBy,
		append(args, orderArgs...)...,
	)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		if err := visit(id); err != nil {
			return err
		}
	}
	return rows.Err()
}

const sidebarMaxPerCategory = 25

// SidebarTagsWithGlobalCount ranks by count on the page but reports the
// library-wide usage_count.
func SidebarTagsWithGlobalCount(src Source, imageIDs []int64) ([]tags.Tag, error) {
	database := src.DB
	if len(imageIDs) == 0 {
		return nil, nil
	}

	placeholders, args := db.InPlaceholders(imageIDs)

	return db.QueryAll(database.Read, tags.ScanTag,
		fmt.Sprintf(
			`WITH tag_counts AS (
			     SELECT t.id AS tag_id, t.name AS tag_name, tc.name AS cat_name,
			            tc.color AS cat_color, tc.position AS cat_pos, t.usage_count,
			            COUNT(DISTINCT it.image_id) AS page_count
			     FROM image_tags it INDEXED BY idx_image_tags_image
			     JOIN tags t ON t.id = it.tag_id
			     JOIN tag_categories tc ON tc.id = t.category_id
			     WHERE it.image_id IN (%s) AND t.is_alias = 0
			     GROUP BY t.id
			 )
			 SELECT tag_id, tag_name, cat_name, cat_color, usage_count
			 FROM (
			     SELECT tag_id, tag_name, cat_name, cat_color, cat_pos, usage_count, page_count,
			            ROW_NUMBER() OVER (PARTITION BY cat_name
			                               ORDER BY page_count DESC, tag_name ASC) AS rn
			     FROM tag_counts
			 )
			 WHERE rn <= ?
			 ORDER BY cat_pos, cat_name, page_count DESC, tag_name ASC`,
			placeholders,
		),
		append(args, sidebarMaxPerCategory)...)
}

// The 10 suggestions shown, with headroom for the candidates that match
// no image in the context.
const SuggestCandidateCap = 25

// Each side of a combination count reads at most this many rows: the
// images matching the context, and the images carrying a candidate.
const SuggestContextCap = 1000

// SuggestTagsWithFilter's UsageCount counts the images matching both expr
// and the tag.
func SuggestTagsWithFilter(src Source, expr Expr, prefix, categoryName string, limit int) ([]tags.Tag, error) {
	database := src.DB
	prefix = tags.NormalizeTagName(prefix)
	// With no context the combination count is the global usage count.
	if expr == nil {
		return tags.SuggestUsageRanked(database, prefix, categoryName, true, limit)
	}

	where, args, hasMissingFilter := BuildWhereDB(expr, src)
	where = andDefaultVisible(where, hasMissingFilter)
	ownWhere, ownArgs := BuildWherePerRow(expr, src)

	// Past the cap ctx is a sample that can miss a rare candidate, so one on
	// at most cap images is tested image by image (CROSS JOIN keeps the walk
	// on its rows); the sampled floors of more used candidates rank first.
	baseSQL := `WITH ctx AS MATERIALIZED (
	                SELECT i.id AS image_id FROM images i WHERE %[1]s LIMIT ?
	            ),
	            cand AS (%[2]s),
	            own AS (
	                SELECT it.tag_id, COUNT(*) AS n
	                FROM image_tags it CROSS JOIN images i ON i.id = it.image_id
	                WHERE (SELECT COUNT(*) FROM ctx) > ?
	                  AND it.tag_id IN (SELECT id FROM cand WHERE usage_count <= ?)
	                  AND %[3]s
	                GROUP BY it.tag_id
	            )
	            SELECT id, name, cat, color, combo, via_alias FROM (
	                SELECT c.id, c.name, tc.name AS cat, tc.color, c.usage_count, c.via_alias,
	                    c.usage_count > ? AND (SELECT COUNT(*) FROM ctx) > ? AS sampled, MAX(
	                    COALESCE(own.n, 0),
	                    (SELECT COUNT(*) FROM image_tags it
	                      WHERE it.tag_id = c.id AND it.image_id IN (SELECT image_id FROM ctx))) AS combo
	                FROM cand c
	                JOIN tag_categories tc ON tc.id = c.category_id
	                LEFT JOIN own ON own.tag_id = c.id
	            )
	            WHERE combo > 0
	            ORDER BY sampled DESC, combo DESC, usage_count DESC, name ASC
	            LIMIT ?`

	candidates := tags.Candidates(categoryName, false)
	return tags.SuggestTwoPass(db.EscapeLike(prefix), limit, func(pat, notLike string, n int) ([]tags.Tag, error) {
		cand, candArgs := candidates(pat, notLike, SuggestCandidateCap)
		// One row past the cap tells a sample from the whole context.
		qargs := slices.Concat(args, []any{SuggestContextCap + 1}, candArgs,
			[]any{SuggestContextCap, SuggestContextCap}, ownArgs, []any{SuggestContextCap, SuggestContextCap, n})
		return db.QueryAll(database.Read, tags.ScanSuggestion, fmt.Sprintf(baseSQL, where, cand, ownWhere), qargs...)
	})
}

func sqlDir(order, def string) string {
	switch order {
	case "asc":
		return "ASC"
	case "desc":
		return "DESC"
	}
	return def
}

// Read from the join table: an image in several collections sorts by the
// pinned one's position, not its home order.
func collectionOrderClause(name, order string) (string, []any) {
	dir := sqlDir(order, "ASC")
	sub := "(SELECT position FROM image_collections WHERE image_id = i.id AND name = ?)"
	clause := "ORDER BY " + sub + " IS NULL, " + sub + " " + dir + ", i.id " + dir
	return clause, []any{name, name}
}

// PinnedCollectionName is "" unless exactly one collection: value is
// ANDed at the top level; collection:any names no collection.
func PinnedCollectionName(expr Expr) string {
	seen := map[string]struct{}{}
	last := ""
	WalkAndedLeaves(expr, func(e Expr) {
		if v, ok := e.(FilterExpr); ok && v.Key == "collection" && v.Val != "" && !strings.EqualFold(v.Val, "any") {
			seen[strings.ToLower(v.Val)] = struct{}{}
			last = v.Val
		}
	})
	if len(seen) == 1 {
		return last
	}
	return ""
}

// Collection order, filename and colour read forwards; every other sort leads
// with the newest or largest.
func DefaultOrder(sort string) string {
	if sort == "order" || sort == "filename" || sort == "color" {
		return "asc"
	}
	return "desc"
}

func BuildOrder(sort, order string, randomSeed int64) string {
	switch sort {
	case "filesize":
		dir := sqlDir(order, "DESC")
		return "ORDER BY i.file_size " + dir + ", i.id " + dir
	case "order":
		// NULL positions sort last in both directions; id makes the order
		// total.
		dir := sqlDir(order, "ASC")
		return "ORDER BY i.series " + dir + ", i.series_order IS NULL, i.series_order " + dir + ", i.id " + dir
	case "id":
		return "ORDER BY i.id " + sqlDir(order, "DESC")
	case "filename":
		dir := sqlDir(order, "ASC")
		return "ORDER BY i.basename_lower " + dir + ", i.id " + dir
	case "tagcount":
		dir := sqlDir(order, "DESC")
		return "ORDER BY i.tag_count " + dir + ", i.id " + dir
	case "resolution":
		dir := sqlDir(order, "DESC")
		return "ORDER BY (i.width IS NULL OR i.height IS NULL), (i.width * i.height) " + dir + ", i.id " + dir
	case "width":
		dir := sqlDir(order, "DESC")
		return "ORDER BY i.width IS NULL, i.width " + dir + ", i.id " + dir
	case "height":
		dir := sqlDir(order, "DESC")
		return "ORDER BY i.height IS NULL, i.height " + dir + ", i.id " + dir
	case "color":
		dir := sqlDir(order, "ASC")
		return "ORDER BY " + colorMissingSQL() + ", " + colorKeySQL() + " " + dir + ", i.id " + dir
	case "created":
		dir := sqlDir(order, "DESC")
		key := canonicalTimeSQL("created_unix", "created_nsec")
		return "ORDER BY (" + key + ") IS NULL, " + key + " " + dir + ", i.id " + dir
	case "modified":
		dir := sqlDir(order, "DESC")
		key := canonicalTimeSQL("mtime_unix", "mtime_nsec")
		return "ORDER BY (" + key + ") IS NULL, " + key + " " + dir + ", i.id " + dir
	case "random":
		if randomSeed != 0 {
			// %d emits only digits, so the seed interpolation is
			// injection-safe.
			return fmt.Sprintf("ORDER BY random_key(i.id, %d), i.id", randomSeed)
		}
		return "ORDER BY RANDOM(), i.id"
	default: // "newest"
		dir := sqlDir(order, "DESC")
		return "ORDER BY i.ingested_at " + dir + ", i.id " + dir
	}
}
