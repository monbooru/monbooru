package searchkeys

import (
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/core/search"
)

func buildPhashFilter(b *search.WhereBuilder, e search.FilterExpr) string {
	val := strings.TrimSpace(e.Val)
	if val == "" {
		return "i.phash IS NOT NULL"
	}
	hexPart, distPart, hasDistance := strings.Cut(val, "~")
	distance := -1
	if hasDistance {
		d, err := strconv.Atoi(strings.TrimSpace(distPart))
		if err != nil || d < 0 || d > 64 {
			return "1=0"
		}
		distance = d
	}
	hexPart = strings.TrimSpace(hexPart)
	if len(hexPart) != 16 {
		return "1=0"
	}
	u, err := strconv.ParseUint(hexPart, 16, 64)
	if err != nil {
		return "1=0"
	}
	phash := int64(u)
	if distance < 0 {
		b.Args = append(b.Args, phash)
		return "i.phash = ?"
	}
	if tree := appExt(b).Tree; b.Db != nil && tree != nil {
		if err := tree.EnsureBuilt(b.Db); err == nil {
			// A tree dropped since EnsureBuilt answers built=false;
			// reading its empty result as no matches would be wrong.
			if ids, built := tree.SearchWithinDistance(phash, distance); built {
				if len(ids) == 0 {
					return "1=0"
				}
				return "i.id IN (" + search.InlineIDs(ids) + ")"
			}
		}
	}
	b.Args = append(b.Args, phash, distance)
	return "(i.phash IS NOT NULL AND hammingdist(i.phash, ?) <= ?)"
}
