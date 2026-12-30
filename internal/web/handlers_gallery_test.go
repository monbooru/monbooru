package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/web"
)

func TestInboxClusterHeader_UnreadableQueryOffersNoWholeBatch(t *testing.T) {
	srv := newTestServer(t)
	seedImage(t, srv, "one.png", 8, 8)
	b := do(srv, "GET", "/?q="+url.QueryEscape("inbox:true")+"&sort=newest").Body.String()
	wantIn(t, b, `class="thumb-cluster-range"`)
	wantIn(t, b, "data-cluster-all=")
	wantIn(t, b, "data-cluster-select")

	b = do(srv, "GET", "/?q="+url.QueryEscape("inbox:true (")+"&sort=newest").Body.String()
	wantIn(t, b, "Could not read: unclosed (")
	wantIn(t, b, `class="thumb-cluster-header"`)
	wantIn(t, b, "data-cluster-select")
	for _, gone := range []string{`class="thumb-cluster-range"`, "data-cluster-all"} {
		if strings.Contains(b, gone) {
			t.Errorf("a flagged query still renders %s", gone)
		}
	}
}

func TestGallery_TheCountAddsItsTimeToTheRows(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 2 })
	for i := range 5 {
		seedImage(t, srv, "took_"+strconv.Itoa(i)+".png", 10+i, 10)
	}

	body := mustGetBody(t, srv, "/?q=width:>0&page=2")
	wantIn(t, body, `class="result-time"`)
	m := countURLRe.FindStringSubmatch(body)
	if m == nil || !strings.Contains(m[1], "took=") {
		t.Fatalf("the deferred count carries no row time: %v", m)
	}

	frag := mustGetBody(t, srv, "/internal/search/count?q=width:>0&count=1&took=1500000")
	got := regexp.MustCompile(`\(([\d.]+) s\)`).FindStringSubmatch(frag)
	if got == nil {
		t.Fatalf("no time in seconds in the count fragment: %s", sliceAround(frag, "result-time", 120))
	}
	if secs, _ := strconv.ParseFloat(got[1], 64); secs < 1.5 {
		t.Errorf("count time = %s s, want at least the 1.5 s the rows took", got[1])
	}
}

func TestGallery_AtOpensThePageHoldingTheImage(t *testing.T) {
	raiseRankPageBudget(t)
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "at", 12)
	card := fmt.Sprintf(`data-id="%d"`, ids[3])

	w := do(srv, "GET", fmt.Sprintf("/?at=%d", ids[3]))
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), card)

}

func TestGallery_AtIgnoresTheCursor(t *testing.T) {
	raiseRankPageBudget(t)
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "atcursor", 12)

	w := do(srv, "GET", fmt.Sprintf("/?after=%d&at=%d", ids[11], ids[3]))
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), fmt.Sprintf(`data-id="%d"`, ids[3]))
}

func TestGallery_AtMovesAPageThatDoesNotHoldTheImage(t *testing.T) {
	raiseRankPageBudget(t)
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "atpage", 12)
	card := fmt.Sprintf(`data-id="%d"`, ids[3])

	w := do(srv, "GET", fmt.Sprintf("/?at=%d&page=1", ids[3]))
	mustCode(t, w, http.StatusSeeOther)
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Query().Get("page") != "2" || loc.Query().Has("at") {
		t.Errorf("Location = %q, want page=2 and no at", loc)
	}

	w = do(srv, "GET", fmt.Sprintf("/?at=%d&page=2", ids[3]))
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), card)

	w = do(srv, "GET", "/?at=999999&page=1")
	mustCode(t, w, http.StatusOK)
}

func TestAdjacentSearchQueryPinsTheCollectionBeforeTheCeiling(t *testing.T) {
	srv := newTestServer(t)
	ceiling := srv.ResolveCeiling(httptest.NewRequest("GET", "/", nil), srv.Active())
	sensitive := gallery.NewCeiling("sensitive", srv.Active())
	cases := []struct {
		q, sort, order, seed string
		ceiling              *web.Ceiling
		want                 search.Query
	}{
		{"blue", "newest", "desc", "", ceiling, search.Query{Sort: "newest", Order: "desc"}},
		{`collection:Saga`, "order", "asc", "", sensitive, search.Query{Sort: "order", Order: "asc", OrderCollection: "Saga"}},
		{`collection:Saga`, "newest", "desc", "", sensitive, search.Query{Sort: "newest", Order: "desc"}},
		{"blue", "random", "desc", "7", ceiling, search.Query{Sort: "random", Order: "desc", RandomSeed: 7}},
		{"blue", "random", "desc", "x", ceiling, search.Query{Sort: "random", Order: "desc"}},
		{"blue", "newest", "desc", "7", ceiling, search.Query{Sort: "newest", Order: "desc"}},
	}
	for _, c := range cases {
		want := c.want
		want.Expr = c.ceiling.Apply(search.Parse(c.q))
		want.Cached = true
		want.Text = c.q
		want.CeilingLevel = c.ceiling.Level()
		if got := web.AdjacentSearchQuery(c.q, c.sort, c.order, c.seed, c.ceiling); !reflect.DeepEqual(got, want) {
			t.Errorf("adjacentSearchQuery(%q, %q, %q, %q) = %+v, want %+v", c.q, c.sort, c.order, c.seed, got, want)
		}
	}
}

func TestGalleryCachesItsListUnderTheDetailNavQuery(t *testing.T) {
	srv := newTestServer(t)
	safe, explicit := seedRatedPair(t, srv)
	first := seedImage(t, srv, "first.png", 12, 12)
	mustAddCollection(t, srv.Db(), first, "Alpha", nil)
	for i, id := range []int64{safe, first, explicit} {
		order := i + 1
		mustAddCollection(t, srv.Db(), id, "Saga", &order)
	}
	cookie := [2]string{"Cookie", "monbooru_rating_ceiling=sensitive"}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set(cookie[0], cookie[1])
	ceiling := srv.ResolveCeiling(req, srv.Active())

	w := do(srv, "GET", "/?q="+url.QueryEscape("collection:Saga")+"&sort=order&order=asc", cookie)
	mustCode(t, w, http.StatusOK)
	sq := web.AdjacentSearchQuery("collection:Saga", "order", "asc", "", ceiling)
	for id, want := range map[int64]int{safe: 1, first: 2, explicit: 0} {
		if page, listed := search.PageOf(srv.Source(), sq, id, 1); !listed || page != want {
			t.Errorf("collection order: PageOf(%d) = %d, %v; want %d, true", id, page, listed, want)
		}
	}

	w = do(srv, "GET", "/?sort=random&order=desc&seed=7", cookie)
	mustCode(t, w, http.StatusOK)
	sq = web.AdjacentSearchQuery("", "random", "desc", "7", ceiling)
	if page, listed := search.PageOf(srv.Source(), sq, first, 1); !listed || page == 0 {
		t.Errorf("random: PageOf(%d) = %d, %v; want a page, true", first, page, listed)
	}
	if page, listed := search.PageOf(srv.Source(), sq, explicit, 1); !listed || page != 0 {
		t.Errorf("random: PageOf(%d) = %d, %v; want 0, true", explicit, page, listed)
	}
}

func TestGallery_NextAndPrevCarryTheEdgeRows(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "cursor", 12)

	body := mustGetBody(t, srv, "/?page=2")
	wantIn(t, body, fmt.Sprintf(`page=3&amp;after=%d"`, ids[2]))
	wantIn(t, body, fmt.Sprintf(`page=1&amp;before=%d"`, ids[6]))

	w := do(srv, "GET", fmt.Sprintf("/?page=3&after=%d", ids[2]))
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), fmt.Sprintf(`data-id="%d"`, ids[1]))

	if random := mustGetBody(t, srv, "/?sort=random&order=desc&seed=7&page=2"); strings.Contains(random, "&amp;after=") {
		t.Errorf("a random sort has no key to page from; got a cursor link: %s", sliceAround(random, "&amp;after=", 200))
	}
}

func TestGallery_ACursorPage1WithRowsAboveOffersPrev(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "above", 12)
	insertRankRows(t, srv, "landed", 3)
	srv.Active().InvalidateCaches()

	body := mustGetBody(t, srv, fmt.Sprintf("/?page=1&before=%d", ids[6]))
	wantIn(t, body, fmt.Sprintf(`data-id="%d"`, ids[11]))
	wantIn(t, body, `page=1" hx-get="/?q=&amp;sort=newest&amp;order=desc&amp;page=1">← Prev</a>`)

	top := mustGetBody(t, srv, "/?page=1")
	if strings.Contains(top, "← Prev") {
		t.Error("the true first page offers Prev")
	}
}

func TestGallery_AnInboxBatchCutByACursorPageEdgeIsNotWhole(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "cut", 12)
	insertRankRows(t, srv, "landed", 3)

	mustExec(t, srv.Db().Write, `UPDATE images SET is_inbox = 1, upload_batch = 3`)
	mustExec(t, srv.Db().Write, `UPDATE images SET upload_batch = 2 WHERE id BETWEEN ? AND ?`, ids[6], ids[9])
	mustExec(t, srv.Db().Write, `UPDATE images SET upload_batch = 1 WHERE id >= ?`, ids[10])
	srv.Active().InvalidateCaches()

	for name, url := range map[string]string{
		"rows above a page 1":    fmt.Sprintf("/?q=%s&sort=newest&page=1&before=%d", url.QueryEscape("inbox:true"), ids[6]),
		"rows below a last page": fmt.Sprintf("/?q=%s&sort=newest&page=3&after=%d", url.QueryEscape("inbox:true"), ids[9]),
	} {
		body := mustGetBody(t, srv, url)
		wantIn(t, body, `data-cluster-start="0"`)
		if strings.Contains(body, "data-cluster-whole") {
			t.Errorf("%s: a batch the page's edge cuts reads as whole: %s", name, sliceAround(body, "data-cluster-whole", 200))
		}
	}
}

func TestGallery_ACursorPageKeepsItsRowsWhenMatchesLeaveAbove(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "leave", 16)
	mustExec(t, srv.Db().Write, `UPDATE images SET is_missing = 1 WHERE id >= ?`, ids[10])
	srv.Active().InvalidateCaches()

	w := do(srv, "GET", fmt.Sprintf("/?page=2&after=%d", ids[11]))
	mustCode(t, w, http.StatusOK)
	body := w.Body.String()
	wantIn(t, body, fmt.Sprintf(`data-id="%d"`, ids[5]))
	wantIn(t, body, fmt.Sprintf(`page=3&amp;after=%d"`, ids[5]))

	w = do(srv, "GET", fmt.Sprintf("/?page=3&after=%d", ids[5]))
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), fmt.Sprintf(`data-id="%d"`, ids[0]))
	if strings.Contains(w.Body.String(), fmt.Sprintf(`data-id="%d"`, ids[5])) {
		t.Error("Next repeated the page just left")
	}
}

func TestGalleryCount_AFullCursorPageWithRowsPastItKeepsNext(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "countnext", 10)
	mustExec(t, srv.Db().Write, `UPDATE images SET is_missing = 1 WHERE id >= ?`, ids[8])
	srv.Active().InvalidateCaches()

	body := mustGetBody(t, srv, fmt.Sprintf("/internal/search/count?count=1&page=2&first=%d&last=%d&next=probe", ids[7], ids[3]))
	wantIn(t, body, "Page 2 / 2")
	wantIn(t, body, fmt.Sprintf(`page=3&amp;after=%d"`, ids[3]))
}

func TestGallery_ACursorTailOffersNoNextWhenMatchesArriveAbove(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows int
	}{{"full", 10}, {"short", 8}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(t)
			editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
			ids := insertRankRows(t, srv, "tail"+tc.name, tc.rows)
			insertRankRows(t, srv, "landed"+tc.name, 3)
			srv.Active().InvalidateCaches()

			body := mustGetBody(t, srv, fmt.Sprintf("/?page=2&after=%d", ids[tc.rows-6]))
			wantIn(t, body, fmt.Sprintf(`data-id="%d"`, ids[0]))
			wantIn(t, body, "Page 2 / 2")
			if strings.Contains(body, "Next →") || strings.Contains(body, "Last »") {
				t.Error("the tail offers Next or Last past its last row")
			}
		})
	}
}

func TestGalleryCount_ACursorTailKeepsItsPageCount(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "counttail", 13)

	none := mustGetBody(t, srv, fmt.Sprintf("/internal/search/count?count=1&page=2&first=%d&last=%d&next=none", ids[4], ids[0]))
	wantIn(t, none, "Page 2 / 2")
	if strings.Contains(none, "Next →") {
		t.Error("next=none still offers Next")
	}

	more := mustGetBody(t, srv, fmt.Sprintf("/internal/search/count?count=1&page=3&first=%d&last=%d&next=more", ids[4], ids[0]))
	wantIn(t, more, "Page 3 / 3")
	wantIn(t, more, fmt.Sprintf(`page=4&amp;after=%d"`, ids[0]))
}

func TestGallery_AnAbandonedRequestStopsItsSearch(t *testing.T) {
	srv := newTestServer(t)
	insertRankRows(t, srv, "gone", 3)
	srv.Active().InvalidateCaches()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("GET", "/?q=-nothing", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code == http.StatusInternalServerError || strings.Contains(w.Body.String(), "thumb-card") {
		t.Errorf("code %d, body %q: the abandoned search ran or failed loudly", w.Code, sliceAround(w.Body.String(), "thumb-card", 80))
	}
}

func TestGallery_AClampDropsTheCursor(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 5 })
	ids := insertRankRows(t, srv, "clampcur", 6)

	w := do(srv, "GET", fmt.Sprintf("/?page=4&after=%d", ids[0]))
	mustCode(t, w, http.StatusSeeOther)
	if loc := w.Header().Get("Location"); strings.Contains(loc, "after=") || !strings.Contains(loc, "page=2") {
		t.Errorf("Location = %q, want page=2 without the cursor", loc)
	}
}

func TestComputeInboxClusters_UploadBatch(t *testing.T) {
	base := time.Date(2026, 5, 22, 14, 0, 0, 0, time.UTC)
	batch := func(v int64) *int64 { return &v }

	t.Run("different batches within the gap split", func(t *testing.T) {
		imgs := []item.Image{
			{ID: 2, IngestedAt: base.Add(time.Minute), UploadBatch: batch(200)},
			{ID: 1, IngestedAt: base, UploadBatch: batch(100)},
		}
		got := web.ComputeInboxClusters(imgs, "inbox:true", "newest", "desc", false, false)
		if got[0] == nil || got[1] == nil {
			t.Fatalf("expected two clusters, got %+v / %+v", got[0], got[1])
		}
	})

	t.Run("same batch beyond the gap stays one", func(t *testing.T) {
		imgs := []item.Image{
			{ID: 2, IngestedAt: base.Add(30 * time.Minute), UploadBatch: batch(100)},
			{ID: 1, IngestedAt: base, UploadBatch: batch(100)},
		}
		got := web.ComputeInboxClusters(imgs, "inbox:true", "newest", "desc", false, false)
		if got[0] == nil || got[1] != nil {
			t.Fatalf("expected one cluster, got %+v / %+v", got[0], got[1])
		}
		if got[0].Count != 2 {
			t.Errorf("count = %d, want 2", got[0].Count)
		}
	})

	t.Run("upload row adjacent to a watcher row splits", func(t *testing.T) {
		imgs := []item.Image{
			{ID: 2, IngestedAt: base.Add(time.Minute), UploadBatch: batch(100)},
			{ID: 1, IngestedAt: base},
		}
		got := web.ComputeInboxClusters(imgs, "inbox:true", "newest", "desc", false, false)
		if got[0] == nil || got[1] == nil {
			t.Fatalf("expected two clusters, got %+v / %+v", got[0], got[1])
		}
	})

	t.Run("the query names the batch, not the minute it landed in", func(t *testing.T) {
		imgs := []item.Image{
			{ID: 2, IngestedAt: base.Add(time.Second), UploadBatch: batch(200)},
			{ID: 1, IngestedAt: base, UploadBatch: batch(100)},
		}
		got := web.ComputeInboxClusters(imgs, "inbox:true", "newest", "desc", false, false)
		if got[0].RangeQuery != "inbox:true batch:200" || got[1].RangeQuery != "inbox:true batch:100" {
			t.Fatalf("queries = %q / %q", got[0].RangeQuery, got[1].RangeQuery)
		}
	})

	t.Run("a query flagged unreadable names no batch", func(t *testing.T) {
		imgs := []item.Image{
			{ID: 2, IngestedAt: base.Add(time.Second), UploadBatch: batch(200)},
			{ID: 1, IngestedAt: base},
		}
		for _, q := range []string{"inbox:true ( a OR b", "inbox:true a OR", "inbox:true width:>abc"} {
			got := web.ComputeInboxClusters(imgs, q, "newest", "desc", false, false)
			if got[0] == nil || got[1] == nil {
				t.Fatalf("%q: expected two clusters, got %+v / %+v", q, got[0], got[1])
			}
			for _, c := range got {
				if c.RangeQuery != "" || c.RangeLink != "" {
					t.Errorf("%q: query %q, link %q, want none", q, c.RangeQuery, c.RangeLink)
				}
				if c.RangeLabel == "" || c.Count != 1 || !c.Whole {
					t.Errorf("%q: cluster %+v, want its label, count and whole mark kept", q, c)
				}
			}
		}
	})

	t.Run("a tokenless cluster keeps the time range", func(t *testing.T) {
		got := web.ComputeInboxClusters([]item.Image{{ID: 1, IngestedAt: base}}, "inbox:true", "newest", "desc", false, false)
		if !strings.Contains(got[0].RangeQuery, "date:") {
			t.Fatalf("query = %q, want a date range", got[0].RangeQuery)
		}
	})

	t.Run("tokenless rows still use the time gap", func(t *testing.T) {
		imgs := []item.Image{
			{ID: 2, IngestedAt: base.Add(time.Minute)},
			{ID: 1, IngestedAt: base},
		}
		got := web.ComputeInboxClusters(imgs, "inbox:true", "newest", "desc", false, false)
		if got[0] == nil || got[1] != nil {
			t.Fatalf("expected one cluster, got %+v / %+v", got[0], got[1])
		}
	})
}

func TestSearchWarning(t *testing.T) {
	cases := []struct {
		name, query, want string
	}{
		{"clean", "type:image 1girl", ""},
		{"unknown type", "type:video", "Unknown filter value: type:video"},
		{"negated unknown", "-mime:zzzz", "Unknown filter value: mime:zzzz"},
		{"two unknown", "type:video fav:maybe", "Unknown filter value: type:video, fav:maybe"},
		{"valid union", "type:image,archive", ""},
		{"bad union element", "type:image,video", "Unknown filter value: type:image,video"},
		{"open key untouched", "name:video source:booru", ""},
		{"origin an API client named", "via:monloader", ""},
		{"unterminated quote", `"red hair`, "Could not read: unterminated quote"},
		{"unterminated quoted value", `name:"red`, "Could not read: unterminated quote"},
		{"closed quote", `name:"red hair" 1girl`, ""},
		{"comparison that does not parse", "width:>abc", "Could not read: width:>abc"},
		{"impossible date", "date:2026-13-45", "Could not read: date:2026-13-45"},
		{"range end that does not parse", "size:1mb..lots", "Could not read: size:1mb..lots"},
		{"category count that does not parse", "tagcount:character=many", "Could not read: tagcount:character=many"},
		{"good comparisons", "width:>=100 date:2026-01-01..2026-02-01 size:<2mb tagcount:character=1", ""},
		{"both kinds", `width:>abc type:video "x`, "Could not read: unterminated quote, width:>abc. Unknown filter value: type:video"},
		{"group", "( cat OR dog ) -( type:image )", ""},
		{"group not closed", "( cat OR dog)", "Could not read: unclosed ("},
		{"dangling operators", "OR cat AND", "Could not read: nothing before OR, nothing after AND"},
	}
	for _, c := range cases {
		expr := search.Parse(c.query)
		if got := web.SearchWarning(c.query, expr); got != c.want {
			t.Errorf("%s: searchWarning(%q) = %q, want %q", c.name, c.query, got, c.want)
		}
	}
}
