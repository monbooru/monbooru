package search

import (
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/search/keys"
)

const (
	sortKey = "sort"
	// Another name for it, not a keyword: with any other value it is a
	// tag of a category named order.
	orderKey = "order"
)

// readSort reads the value of a sort: term, a sort and maybe its direction
// after a colon or an underscore. The direction is ""
// when none is given; an underscore stays in a plugin's key.
func readSort(val string) (sort, order string, ok bool) {
	for _, dir := range []string{"asc", "desc"} {
		if n := len(val) - len(dir) - 1; n > 0 && strings.EqualFold(val[n+1:], dir) &&
			(val[n] == ':' || val[n] == '_' && !sortsByData(val)) {
			val, order = val[:n], dir
			break
		}
	}
	if sortsByData(val) {
		return val, order, true
	}
	val = strings.ToLower(val)
	return val, order, slices.Contains(keys.Expansions[sortKey], val)
}

func (t token) sort() (sort, order string, ok bool) {
	key, val, _ := strings.Cut(t.val, ":")
	if t.kind != tokFilter || !strings.EqualFold(key, sortKey) && !strings.EqualFold(key, orderKey) {
		return "", "", false
	}
	return readSort(val)
}

// cutSorts takes the sort: terms out, wherever they stand: a sort is the
// whole search's, not an operand. The last one counts. A negated one stays,
// to be read as a filter.
func cutSorts(tokens []token) (rest []token, sort, order string) {
	negated := false
	for i, t := range tokens {
		s, o, ok := t.sort()
		if ok && !negated {
			if sort == "" {
				rest = slices.Clone(tokens[:i])
			}
			sort, order = s, o
			continue
		}
		negated = t.kind == tokNot
		if sort != "" {
			rest = append(rest, t)
		}
	}
	if sort == "" {
		return tokens, "", ""
	}
	return rest, sort, order
}

// ResolveSort is the sort and direction query runs in: those of its sort:
// term, or the ones given beside it.
func ResolveSort(query, sort, order string) (string, string) {
	tokens, _ := tokenize(query)
	if _, s, o := cutSorts(tokens); s != "" {
		if o == "" {
			o = DefaultOrder(s)
		}
		return s, o
	}
	return sort, order
}

// A known sort only reaches here negated, which says nothing. Any other
// value is a tag of a category a library already named sort.
func (b *WhereBuilder) buildSortFilter(e FilterExpr) string {
	if _, _, ok := readSort(e.Val); ok {
		return "1=1"
	}
	return b.buildDefaultFilter(e)
}

// WithoutSort is query less its sort: terms.
func WithoutSort(query string) string {
	tokens, _ := tokenize(query)
	rest, sort, _ := cutSorts(tokens)
	if sort == "" {
		return query
	}
	var b strings.Builder
	for i, t := range rest {
		if i > 0 && rest[i-1] != (token{kind: tokNot, val: "-"}) {
			b.WriteByte(' ')
		}
		b.WriteString(t.val)
	}
	return b.String()
}
