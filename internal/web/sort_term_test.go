package web

import (
	"encoding/json"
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
		if _, err := srv.Db().Write.Exec(`UPDATE images SET file_size = ? WHERE id = ?`, 100+(i*5)%6, id); err != nil {
			t.Fatal(err)
		}
	}
	srv.Active().InvalidateCaches()
	return []int64{ids[0], ids[5], ids[4], ids[3], ids[2], ids[1]}
}

func TestSortTerm_OrdersTheGridTheNeighboursAndAWholeSearch(t *testing.T) {
	srv := newTestServer(t)
	ids := seedSizes(t, srv)
	q := url.QueryEscape("-fav:true sort:filesize:asc")

	body := mustGetBody(t, srv, "/?q="+q)
	at := -1
	for _, id := range ids {
		next := strings.Index(body, fmt.Sprintf(`class="thumb-card" data-id="%d"`, id))
		if next <= at {
			t.Fatalf("image %d is not after the one before it", id)
		}
		at = next
	}
	wantIn(t, body, `<option value="filesize" selected>`)

	detail := mustGetBody(t, srv, fmt.Sprintf("/images/%d?back_q=%s", ids[2], q))
	wantIn(t, detail, fmt.Sprintf(`<a href="/images/%d?back_q=`, ids[1]))
	wantIn(t, detail, fmt.Sprintf(`<a href="/images/%d?back_q=`, ids[3]))

	w := postForm(t, srv, "/internal/slideshow", url.Values{"scope": {"search"}, "q": {"-fav:true sort:filesize:asc"}, "sort": {"newest"}})
	mustCode(t, w, http.StatusOK)
	var show struct {
		IDs []int64 `json:"ids"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &show); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(show.IDs, ids) {
		t.Errorf("the viewer walks %v, want %v", show.IDs, ids)
	}
}

func TestGallery_ASortParameterMovesIntoTheQuery(t *testing.T) {
	srv := newTestServer(t)
	for in, want := range map[string]string{
		"/?q=cat&sort=filesize&order=desc&page=2":        "/?page=2&q=cat+sort%3Afilesize",
		"/?sort=filesize&order=asc":                      "/?q=sort%3Afilesize%3Aasc",
		"/?sort=random&seed=7":                           "/?q=sort%3Arandom&seed=7",
		"/?q=cat&order=asc":                              "/?q=cat+sort%3Anewest%3Aasc",
		"/?q=collection:set&sort=newest":                 "/?q=collection%3Aset+sort%3Anewest",
		"/?q=cat&sort=newest&order=desc":                 "",
		"/?q=collection:set&sort=order&order=asc":        "",
		"/?q=cat+sort:id&sort=filesize&order=asc":        "",
		"/?q=cat&sort=nonsense":                          "",
		"/?q=%22open&sort=filesize":                      "",
		"/?q=cat+sort:filesize&sort=filesize&order=desc": "",
	} {
		w := do(srv, "GET", in)
		if got := w.Header().Get("Location"); got != want {
			t.Errorf("GET %s goes to %q, want %q", in, got, want)
		}
	}
	w := do(srv, "GET", "/?q=cat&sort=filesize", [2]string{"HX-Request", "true"}, [2]string{"HX-Target", "gallery-grid"})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), `<select id="search-order" aria-label="Sort direction" autocomplete="off" onchange="applySortChange(this)" hx-swap-oob="true">`)
}

func TestSidebar_AFolderStaysLitUnderASort(t *testing.T) {
	srv := newTestServer(t)
	insertRankRows(t, srv, "lit", 2)
	for _, q := range []string{"folder:", "folder:+sort:filesize"} {
		wantIn(t, do(srv, "GET", "/internal/sidebar?ids=&q="+q, folderTreeOpen).Body.String(), `<a href="/?q=folder:" class="folder-link active">/</a>`)
	}
}
