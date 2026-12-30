package web

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/logx"
)

// The render waits on Back's page; past this it keeps the page in the URL.
var RankPageBudget = 150 * time.Millisecond

// A source row's tagger_name is its source label, so auto=false lists sources.
func DistinctTaggerNames(tags []tags.ImageTag, auto bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tags {
		if t.IsAuto != auto || t.TaggerName == "" || seen[t.TaggerName] {
			continue
		}
		seen[t.TaggerName] = true
		out = append(out, t.TaggerName)
	}
	return out
}

// One prev/next step reaches at most a neighbour page, and a page-sized
// read costs the same at any depth, where a rank COUNT grows with it.
func (s *Library[C]) PageHoldingMatch(ctx context.Context, sq search.Query, id int64, arrived, pageSize int) (int, bool) {
	if arrived < 1 || pageSize < 1 {
		return 0, false
	}
	for _, page := range []int{arrived, arrived + 1, arrived - 1} {
		if page < 1 || ctx.Err() != nil {
			continue
		}
		probe := sq
		probe.Page, probe.Limit = page, pageSize
		probe.SkipCount, probe.Cached = true, false
		res, err := search.Execute(ctx, s.Source(), probe)
		if err != nil {
			return 0, false
		}
		if slices.ContainsFunc(res.Results, func(img item.Image) bool { return img.ID == id }) {
			return page, true
		}
	}
	return 0, false
}

func (s *Library[C]) FindAdjacentImages(ctx context.Context, currentID int64, queryStr, sortStr, orderStr, seedStr string, ceiling *Ceiling) (prevID, nextID *int64) {
	sq := AdjacentSearchQuery(queryStr, sortStr, orderStr, seedStr, ceiling)
	prevID, nextID, err := search.ExecuteAdjacent(ctx, s.Source(), sq, currentID)
	if err != nil {
		logx.Warnf("findAdjacentImages: %v", err)
	}
	return
}

func AdjacentSearchQuery(queryStr, sortStr, orderStr, seedStr string, ceiling *Ceiling) search.Query {
	sortStr, orderStr = search.ResolveSort(queryStr, sortStr, orderStr)
	sortStr = cmp.Or(sortStr, search.DefaultSort)
	orderStr = cmp.Or(orderStr, search.DefaultOrder(sortStr))
	sq := viewQuery(search.Parse(queryStr), queryStr, sortStr, orderStr, ceiling)
	if sortStr == "random" && seedStr != "" {
		if seed, err := strconv.ParseInt(seedStr, 10, 64); err == nil {
			sq.RandomSeed = seed
		}
	}
	return sq
}

// The collection pin is read before the ceiling's terms join the expr.
func viewQuery(expr search.Expr, text, sortStr, orderStr string, ceiling *Ceiling) search.Query {
	sq := search.Query{
		Expr:         ceiling.Apply(expr),
		Sort:         sortStr,
		Order:        orderStr,
		Cached:       true,
		Text:         text,
		CeilingLevel: ceiling.Level(),
	}
	if sortStr == "order" {
		sq.OrderCollection = search.PinnedCollectionName(expr)
	}
	return sq
}
