package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestSearchImages_WalksPastACursor(t *testing.T) {
	env := newTestEnv(t)

	mustExec(t, env.database.Write, `INSERT INTO images (id, sha256, canonical_path, file_type, file_size, ingested_at, series, series_order)
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 300)
		SELECT i, 's' || i, '/g/' || i || '.png', 'png', 100 + i % 7, strftime('%Y-%m-%dT%H:%M:%SZ', 1700000000 + i % 11, 'unixepoch'),
		       CASE WHEN i % 3 = 0 THEN 'set' || (i % 5) ELSE '' END, CASE WHEN i % 6 = 0 THEN i % 4 END FROM n`)
	mustExec(t, env.database.Write, `INSERT INTO image_collections (image_id, name, position) SELECT id, series, series_order FROM images WHERE series != ''`)
	type page struct {
		Total   int `json:"total"`
		Results []struct {
			ID int64 `json:"id"`
		} `json:"results"`
	}
	read := func(query string) page {
		t.Helper()
		w := env.do("GET", "/api/v1/images/search?"+query)
		mustCode(t, w, http.StatusOK)
		var p page
		mustDecode(t, w, &p)
		return p
	}
	for _, sort := range []string{"", "sort=newest&order=asc&", "sort=filesize&", "sort=filesize&order=asc&", "sort=order&", "sort=order&order=desc&", "sort=created&", "sort=modified&", "sort=resolution&", "sort=width&", "sort=height&", "sort=color&", "sort=filename&", "sort=tagcount&", "q=type:image&"} {
		var want []int64
		for n := 1; n <= 2; n++ {
			for _, img := range read(fmt.Sprintf("%slimit=200&page=%d", sort, n)).Results {
				want = append(want, img.ID)
			}
		}
		var got []int64
		after := ""
		for range 10 {
			p := read(sort + "limit=50" + after)
			if p.Total != 300 {
				t.Errorf("%q: total = %d past %d, want 300", sort, p.Total, len(got))
			}
			for _, img := range p.Results {
				got = append(got, img.ID)
			}
			if len(p.Results) < 50 {
				break
			}
			after = fmt.Sprintf("&after=%d", p.Results[len(p.Results)-1].ID)
		}
		if len(want) != 300 || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%q: the walk gave %d images, want the %d of the list in its order", sort, len(got), len(want))
		}
	}

	for _, query := range []string{"sort=id&after=5", "sort=random&seed=3&after=5", "sort=order&q=collection:set0&after=5", "sort=data:p.k&after=5", "after=x", "after=999", "after=-1"} {
		w := env.do("GET", "/api/v1/images/search?"+query)
		mustCode(t, w, http.StatusBadRequest)
		if !strings.Contains(w.Body.String(), "bad_cursor") {
			t.Errorf("%s = %s, want bad_cursor", query, w.Body.String())
		}
	}
	if body := env.do("GET", "/api/v1/images/search?after=abc").Body.String(); !strings.Contains(body, `which \"abc\" is not`) {
		t.Errorf("after=abc = %s, want it named", body)
	}
	mustExec(t, env.database.Write, `DELETE FROM images WHERE id = 5`)
	mustCode(t, env.do("GET", "/api/v1/images/search?after=5"), http.StatusBadRequest)
}
