package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func seedSizes(t *testing.T, srv *Server) (smallestFirst []int64) {
	t.Helper()
	ids := insertRankRows(t, srv, "size", 6)
	for i, id := range ids {
		mustExec(t, srv.Db().Write, `UPDATE images SET file_size = ? WHERE id = ?`, 100+(i*5)%6, id)
	}
	srv.Active().InvalidateCaches()
	return []int64{ids[0], ids[5], ids[4], ids[3], ids[2], ids[1]}
}

func TestSortParameters_OrderTheGridTheNeighboursAndAWholeSearch(t *testing.T) {
	srv := newTestServer(t)
	ids := seedSizes(t, srv)
	q := url.QueryEscape("-fav:true")

	body := mustGetBody(t, srv, "/?q="+q+"&sort=filesize&order=asc")
	at := -1
	for _, id := range ids {
		next := strings.Index(body, fmt.Sprintf(`class="thumb-card" data-id="%d"`, id))
		if next <= at {
			t.Fatalf("image %d is not after the one before it", id)
		}
		at = next
	}
	wantIn(t, body, `<option value="filesize" selected>`)

	detail := mustGetBody(t, srv, fmt.Sprintf("/images/%d?back_q=%s&back_sort=filesize&back_order=asc", ids[2], q))
	wantIn(t, detail, fmt.Sprintf(`<a href="/images/%d?back_q=`, ids[1]))
	wantIn(t, detail, fmt.Sprintf(`<a href="/images/%d?back_q=`, ids[3]))

	w := postForm(t, srv, "/internal/slideshow", url.Values{"scope": {"search"}, "q": {"-fav:true sort:filesize:asc"}, "sort": {"newest"}})
	mustCode(t, w, http.StatusOK)
	var show struct {
		IDs []int64 `json:"ids"`
	}
	mustUnmarshal(t, w.Body.Bytes(), &show)
	if !slices.Equal(show.IDs, ids) {
		t.Errorf("the viewer walks %v, want %v", show.IDs, ids)
	}
}

func TestGallery_SortParametersStayOutOfTheQuery(t *testing.T) {
	srv := newTestServer(t)
	for _, tc := range []struct {
		url, input, selected string
	}{
		{"/?q=cat&sort=filesize&order=desc&page=2", "cat", `<option value="filesize" selected>File size</option>`},
		{"/?sort=filesize&order=asc", "", `<option value="filesize" selected>File size</option>`},
		{"/?sort=resolution", "", `<option value="resolution" selected>Resolution</option>`},
		{"/?sort=color", "", `<option value="color" selected>Colour</option>`},
		{"/?q=cat&sort=created&order=desc", "cat", `<option value="created"  selected>File created</option>`},
		{"/?q=collection:set&sort=newest", "collection:set", `<option value="newest"   selected>Date added</option>`},
		{"/?q=cat&sort=newest&order=desc", "cat", `<option value="newest"   selected>Date added</option>`},
		{"/?q=collection:set&sort=order&order=asc", "collection:set", `<option value="order"    selected>Collection order</option>`},
	} {
		w := do(srv, "GET", tc.url)
		if loc := w.Header().Get("Location"); loc != "" {
			t.Errorf("GET %s unexpectedly redirects to %q", tc.url, loc)
		}
		mustCode(t, w, http.StatusOK)
		body := w.Body.String()
		wantIn(t, body, fmt.Sprintf(`id="search-input" value="%s"`, tc.input))
		wantIn(t, body, tc.selected)
	}
}

func TestGallery_SortTermsMoveOutOfTheQuery(t *testing.T) {
	srv := newTestServer(t)
	for in, want := range map[string]string{
		"/?q=cat+sort:filesize":                   "/?q=cat&sort=filesize",
		"/?q=cat+sort:filesize:asc":               "/?order=asc&q=cat&sort=filesize",
		"/?q=sort:resolution":                     "/?sort=resolution",
		"/?q=sort:created:asc&page=2":             "/?order=asc&page=2&sort=created",
		"/?q=collection:set+sort:newest":          "/?q=collection%3Aset",
		"/?q=sort:newest":                         "/",
		"/?q=cat+sort:id&sort=filesize&order=asc": "/?q=cat&sort=id",
		"/?q=cat&sort=filesize&order=desc":        "",
	} {
		w := do(srv, "GET", in)
		if got := w.Header().Get("Location"); got != want {
			t.Errorf("GET %s goes to %q, want %q", in, got, want)
		}
	}
}

func TestGallery_DefaultsToDateAdded(t *testing.T) {
	srv := newTestServer(t)
	seedImage(t, srv, "default.png", 10, 10)
	body := mustGetBody(t, srv, "/")
	wantIn(t, body, `<option value="newest"   selected>Date added</option>`)
}

func TestGallery_SearchBoxHidesSortTerms(t *testing.T) {
	srv := newTestServer(t)
	seedImage(t, srv, "hidden-sort.png", 10, 10)

	body := mustGetBody(t, srv, "/?sort=resolution&order=asc")
	wantIn(t, body, `id="search-input" value=""`)
	wantIn(t, body, `<option value="resolution" selected>Resolution</option>`)
	if strings.Contains(body, `id="save-search-btn"`) {
		t.Error("a sort-only view offered Save search, but there is no search text to save")
	}

	w := do(srv, "GET", "/?q="+url.QueryEscape("tag sort:filesize:asc"))
	if loc := w.Header().Get("Location"); loc == "" {
		t.Fatal("a sort term in the query did not move to the sort parameters")
	} else {
		body = mustGetBody(t, srv, loc)
	}
	wantIn(t, body, `id="search-input" value="tag"`)
	wantIn(t, body, `<option value="filesize" selected>File size</option>`)
	wantIn(t, body, `id="save-search-btn"`)
}

func TestSidebar_AFolderStaysLitUnderASort(t *testing.T) {
	srv := newTestServer(t)
	insertRankRows(t, srv, "lit", 2)
	for _, q := range []string{"folder:", "folder:+sort:filesize"} {
		wantIn(t, do(srv, "GET", "/internal/sidebar?ids=&q="+q, folderTreeOpen).Body.String(), `<a href="/?q=folder:" class="folder-link active">/</a>`)
	}
}
