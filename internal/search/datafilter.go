package search

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/models"
)

const dataFilterKey = "data"

// dataCondition reads PLUGIN.KEY, alone or followed by a colon and what the
// value must be.
func dataCondition(val string) (plugin, key, cond string, ok bool) {
	ref, cond, has := strings.Cut(val, ":")
	plugin, key, ok = models.ParseDataRef(ref)
	if has && strings.TrimSpace(cond) == "" {
		ok = false
	}
	if len(cond) >= 2 && cond[0] == '"' && cond[len(cond)-1] == '"' {
		cond = "=" + unescapeQuoted(cond[1:len(cond)-1])
	}
	return plugin, key, cond, ok
}

// A number compares, as size: does; anything else is the whole text, case
// aside. A value that is no PLUGIN.KEY reads as a tag of a category named
// data, from a library that had one before the key was taken.
func (b *whereBuilder) buildDataFilter(e FilterExpr) string {
	plugin, key, cond, ok := dataCondition(e.Val)
	if !ok {
		if !strings.Contains(e.Val, ".") {
			return b.buildDefaultFilter(e)
		}
		return "1=0"
	}
	b.args = append(b.args, plugin, key)
	const holds = `i.id IN (SELECT d.image_id FROM image_plugin_data d WHERE d.plugin = ? AND d.key = ?%s)`
	if cond == "" {
		return fmt.Sprintf(holds, "")
	}
	from := len(b.args)
	if num := b.buildCompFilter(" AND d.num %s ?", cond, parseFloatValue); num != "1=0" {
		return fmt.Sprintf(holds, num)
	}
	b.args = b.args[:from]
	if op, _ := parseCompOp(cond); op != "=" {
		b.args = b.args[:from-2]
		return "1=0"
	}
	b.args = append(b.args, strings.TrimPrefix(cond, "="))
	return fmt.Sprintf(holds, " AND d.text = ?")
}

// DataSort is the PLUGIN.KEY a data: sort names.
func DataSort(sort string) (plugin, key string, ok bool) {
	ref, has := strings.CutPrefix(sort, models.DataSortPrefix)
	if !has {
		return "", "", false
	}
	return models.ParseDataRef(ref)
}

func sortsByData(sort string) bool {
	_, _, ok := DataSort(sort)
	return ok
}

// An image without the value goes last both ways.
func dataOrderClause(plugin, key, order string) (string, []any) {
	dir := sqlDir(order, "DESC")
	return `ORDER BY (SELECT COALESCE(d.num, d.text) FROM image_plugin_data d
		WHERE d.image_id = i.id AND d.plugin = ? AND d.key = ?) COLLATE NOCASE ` + dir + ` NULLS LAST, i.id ` + dir, []any{plugin, key}
}

// dataMatchIDs ranks by a value no index orders, so a neighbour is read
// from the list, the first adjacencyCacheMaxIDs of it.
func dataMatchIDs(ctx context.Context, src Source, q Query) []int64 {
	key := q.listKey(src)
	if ids, ok := src.Cache.get(key); ok {
		return ids
	}
	gen := src.Cache.gen()
	driverLegs, _ := pickAndDriverTag(src.DB, q.Expr, true)
	where, args, _, _ := visibleWhere(src, q.Expr, driverLegs)
	orderClause, orderArgs, _, _ := viewOrder(src, q.Expr, q.Sort, q.Order, q.RandomSeed, q.OrderCollection)
	ids := fetchSortedMatchIDs(ctx, src.DB, "", where, args, orderClause, slices.Clone(orderArgs), adjacencyCacheMaxIDs)
	if len(ids) > 0 && len(ids) < adjacencyCacheMaxIDs {
		src.Cache.set(key, ids, gen)
	}
	return ids
}
