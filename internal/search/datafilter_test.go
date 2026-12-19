package search

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/db"
)

func seedData(t *testing.T) *db.DB {
	t.Helper()
	database, _ := setupSearchDB(t)
	seedVisibleRows(t, database, 5)
	mustExec(t, database.Write, `INSERT INTO image_plugin_data (image_id, plugin, key, num, text) VALUES
		(1, 'p', 'k', 0.5, NULL), (2, 'p', 'k', 3, NULL), (3, 'p', 'k', 2, NULL),
		(4, 'p', 'verdict', NULL, 'Very Blurry'), (1, 'other', 'k', 9, NULL),
		(1, 'p', 'year', 2024, NULL), (2, 'p', 'year', NULL, '2024'), (3, 'p', 'year', NULL, '1..3'), (4, 'p', 'year', 2, NULL), (5, 'p', 'year', NULL, '>1')`)
	return database
}

func dataIDs(t *testing.T, database *db.DB, query, sort, order string) []int64 {
	t.Helper()
	res, err := Execute(context.Background(), testSource(database), Query{Expr: Parse(query), Sort: sort, Order: order, Limit: 10})
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	ids := []int64{}
	for _, img := range res.Results {
		ids = append(ids, img.ID)
	}
	if res.Total != len(ids) {
		t.Errorf("%s: total %d for %d rows", query, res.Total, len(ids))
	}
	return ids
}

func TestDataFilter(t *testing.T) {
	database := seedData(t)
	for query, want := range map[string][]int64{
		"data:p.k:>1":                           {2, 3},
		"data:p.k:>=0.5":                        {1, 2, 3},
		"data:p.k:<1":                           {1},
		"data:p.k:2":                            {3},
		"data:p.k:=2":                           {3},
		"data:p.k:1..2.5":                       {3},
		"data:P.K:>1":                           {2, 3},
		"data:p.k":                              {1, 2, 3},
		"-data:p.k":                             {4, 5},
		"data:other.k:>1":                       {1},
		`data:p.verdict:"very blurry"`:          {4},
		"data:p.verdict:blurry":                 {},
		"data:p.year:2024":                      {1, 2},
		"data:p.year:=2024":                     {1, 2},
		`data:p.year:"2024"`:                    {2},
		`data:p.year:"1..3"`:                    {3},
		`data:p.year:">1"`:                      {5},
		"data:p.year:>1":                        {1, 4},
		"data:p.year:1..3":                      {4},
		"-data:p.year:2024":                     {3, 4, 5},
		"data:p.year:2024 data:p.k:>1":          {2},
		"data:p.k:>abc":                         {},
		"data:p.k:":                             {},
		"data:p.missing":                        {},
		"data:nothing":                          {},
		"data:p.k:>1 OR data:p.verdict":         {2, 3, 4},
		"data:p.k:>0 data:p.k:<3 -data:other.k": {3},
	} {
		got := dataIDs(t, database, query, "id", "asc")
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", query, got, want)
		}
	}
	for query, want := range map[string]bool{"data:p.k:>1": false, "data:p.k": false, "data:p.v:text": false, "data:p.k:>abc": true, "data:p.k:": true} {
		if got := len(Unreadable(query)) > 0; got != want {
			t.Errorf("Unreadable(%s) = %v", query, Unreadable(query))
		}
	}
}

func TestDataSort_PutsAnImageWithoutAValueLast(t *testing.T) {
	database := seedData(t)
	for order, want := range map[string][]int64{"asc": {1, 3, 2, 4, 5}, "desc": {2, 3, 1, 5, 4}} {
		if got := dataIDs(t, database, "", "data:p.k", order); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", order, got, want)
		}
		q := Query{Sort: "data:p.k", Order: order}
		for i, id := range want {
			prev, next, err := ExecuteAdjacent(context.Background(), testSource(database), q, id)
			if err != nil {
				t.Fatal(err)
			}
			var wantPrev, wantNext int64
			if i > 0 {
				wantPrev = want[i-1]
			}
			if i < len(want)-1 {
				wantNext = want[i+1]
			}
			if (prev == nil) != (wantPrev == 0) || prev != nil && *prev != wantPrev || (next == nil) != (wantNext == 0) || next != nil && *next != wantNext {
				t.Errorf("%s: around %d = %v, %v, want %d, %d", order, id, deref(prev), deref(next), wantPrev, wantNext)
			}
			if rank, err := RankInQuery(context.Background(), testSource(database), q, id); err != nil || rank != i {
				t.Errorf("%s: rank of %d = %d, %v, want %d", order, id, rank, err, i)
			}
		}
	}
	res, err := Execute(context.Background(), testSource(database), Query{Sort: "data:p.k", Order: "desc", Limit: 2, Page: 2})
	if err != nil || len(res.Results) != 2 || res.Results[0].ID != 1 || res.Total != 5 {
		t.Errorf("page 2 = %+v, %v", res, err)
	}
}

func TestDataFilter_ACategoryNamedDataKeepsItsTags(t *testing.T) {
	database := seedData(t)
	mustExec(t, database.Write, `INSERT INTO tag_categories (name) VALUES ('data')`)
	mustExec(t, database.Write, `INSERT INTO tags (id, name, usage_count, category_id) SELECT 900 + x, n, 1, (SELECT id FROM tag_categories WHERE name = 'data')
		FROM (SELECT 1 AS x, 'csv' AS n UNION SELECT 2, 'v1.2')`)
	mustExec(t, database.Write, `INSERT INTO image_tags (image_id, tag_id) VALUES (4, 901), (5, 902)`)
	for query, want := range map[string][]int64{
		"data:csv":    {4},
		"data:":       {4, 5},
		"data:v1.two": {},
		"data:p.k:>1": {2, 3},

		"data:v1.2": {},
		"v1.2":      {5},
	} {
		if got := dataIDs(t, database, query, "id", "asc"); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", query, got, want)
		}
	}
}

func TestDataSort_OnlyReadsAReference(t *testing.T) {
	for sort, want := range map[string]string{"data:p.k": "p/k", "data:Simple-Edit.a_1": "Simple-Edit/a_1", "data:": "/", "data:p": "/", "data:p.": "/", "data:p.k'": "/", "newest": "/"} {
		plugin, key, ok := DataSort(sort)
		if !ok {
			plugin, key = "", ""
		}
		if got := strings.Join([]string{plugin, key}, "/"); got != want {
			t.Errorf("DataSort(%q) = %s, want %s", sort, got, want)
		}
	}
}
