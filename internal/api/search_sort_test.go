package api

import (
	"net/http"
	"net/url"
	"slices"
	"testing"
)

func TestSearchImages_ASortTermReadsAsTheParameters(t *testing.T) {
	env := newTestEnv(t)
	mustExec(t, env.database.Write, `INSERT INTO images (id, sha256, canonical_path, file_type, file_size, ingested_at, series, series_order)
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 30)
		SELECT i, 's' || i, '/g/' || i || '.png', 'png', 100 + i * 7 % 30, strftime('%Y-%m-%dT%H:%M:%SZ', 1700000000 + i * 11 % 30, 'unixepoch'), 'set', 31 - i FROM n`)
	mustExec(t, env.database.Write, `INSERT INTO image_collections (image_id, name, position) SELECT id, series, series_order FROM images`)
	read := func(query string) []int64 {
		t.Helper()
		w := env.do("GET", "/api/v1/images/search?limit=50&"+query)
		mustCode(t, w, http.StatusOK)
		var p struct {
			Results []struct {
				ID int64 `json:"id"`
			} `json:"results"`
		}
		mustDecode(t, w, &p)
		var ids []int64
		for _, img := range p.Results {
			ids = append(ids, img.ID)
		}
		return ids
	}
	for _, tc := range []struct{ query, params string }{
		{"sort:filesize", "sort=filesize"},
		{"sort:filesize:asc", "sort=filesize&order=asc"},
		{"type:image sort:newest:asc", "q=type:image&sort=newest&order=asc"},
		{"sort:random", "sort=random"},
		{"collection:set sort:order", "q=collection:set&sort=order"},
	} {
		got := read("sort=id&order=asc&seed=9&q=" + url.QueryEscape(tc.query))
		if want := read("seed=9&" + tc.params); len(want) != 30 || !slices.Equal(got, want) {
			t.Errorf("q=%s gives %v, want %v as %s", tc.query, got, want, tc.params)
		}
	}
}
