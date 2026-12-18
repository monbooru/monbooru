package web

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

func allEvents(t *testing.T, cx *library.Gallery) {
	t.Helper()
	if err := cx.DB.SetEventTypes(plugin.Events); err != nil {
		t.Fatal(err)
	}
	mustExec(t, cx.DB.Write, `DELETE FROM events`)
}

func takeEvents(t *testing.T, cx *library.Gallery) []string {
	t.Helper()
	out, err := db.QueryStrings(cx.DB.Read, `SELECT type || ' ' || COALESCE(image_id, '-') || ' ' || COALESCE(source, '-') || ' ' || data FROM events
		WHERE type != 'image.tags' OR json_extract(data, '$.category') != 'meta' ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, cx.DB.Write, `DELETE FROM events`)
	root := strings.ReplaceAll(cx.GalleryPath+string(filepath.Separator), `\`, `\\`)
	for i := range out {
		out[i] = strings.ReplaceAll(out[i], root, "")
	}
	return out
}

func wantLog(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s wrote\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func apiServer(t *testing.T, mutate func(*config.Config)) (srv *Server, bearer string) {
	t.Helper()
	srv = newTestServerWith(t, false, mutate)
	tok, secret := apitoken.New("ci", config.AllScopes)
	setTokens(srv, []apitoken.Token{tok})
	return srv, "Bearer " + secret
}

func sendFile(t *testing.T, srv *Server, target, bearer, name string, data []byte, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = mw.Close()
	req := httptest.NewRequest("POST", target, &body)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

func shaOf(t *testing.T, cx *library.Gallery, id int64) string {
	t.Helper()
	var sha string
	if err := cx.DB.Read.QueryRow(`SELECT sha256 FROM images WHERE id = ?`, id).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	return sha
}

func TestEvents_OfEachImageWriter(t *testing.T) {
	srv, bearer := apiServer(t, nil)
	cx := srv.active()
	allEvents(t, cx)

	mustCode(t, sendFile(t, srv, "/api/v1/images", bearer, "a.png", makePNGBytes(t, 12, 10, 1, 2, 3), map[string]string{"tags": `["sea"]`}), http.StatusCreated)
	sha := shaOf(t, cx, 1)
	wantLog(t, "an ingest by the API", takeEvents(t, cx),
		`image.added 1 token:ci {"path":"a.png","origin":"upload","sha256":"`+sha+`","type":"png"}`,
		`image.tags 1 token:ci {"tag":"sea","category":"general","added":true}`)

	mustCode(t, send(srv, "POST", "/api/v1/images/1/tags", bearer, []byte(`{"tags":["sky"]}`)), http.StatusOK)
	mustCode(t, send(srv, "DELETE", "/api/v1/images/1/tags", bearer, []byte(`{"tags":["sky"]}`)), http.StatusOK)
	wantLog(t, "a tag by the API", takeEvents(t, cx),
		`image.tags 1 token:ci {"tag":"sky","category":"general","added":true}`,
		`image.tags 1 token:ci {"tag":"sky","category":"general","removed":true}`)

	postForm(t, srv, "/images/1/tags", url.Values{"tag": {"rating:general"}})
	postForm(t, srv, "/images/1/tags", url.Values{"tag": {"rating:explicit"}})
	wantLog(t, "a rating by the web UI", takeEvents(t, cx),
		`image.tags 1 - {"tag":"general","category":"rating","added":true}`,
		`image.tags 1 - {"tag":"explicit","category":"rating","added":true}`,
		`image.tags 1 - {"tag":"general","category":"rating","removed":true}`)

	tag, err := cx.TagSvc.GetOrCreateTag("sea", cx.GeneralCategoryID)
	if err != nil {
		t.Fatal(err)
	}
	postForm(t, srv, fmt.Sprintf("/tags/%d/reject", tag.ID), url.Values{})
	settleJobs(t, srv)
	wantLog(t, "a rejected tag", takeEvents(t, cx), `image.tags 1 - {"tag":"sea","category":"general","removed":true}`)

	mustCode(t, send(srv, "PATCH", "/api/v1/images/1", bearer, []byte(`{"is_favorited":true,"is_inbox":false}`)), http.StatusOK)
	var fields []string
	for _, e := range takeEvents(t, cx) {
		fields = append(fields, strings.TrimPrefix(e, "image.changed 1 token:ci "))
	}
	if all := strings.Join(fields, " "); !strings.Contains(all, `"is_favorited"`) || !strings.Contains(all, `"is_inbox"`) || strings.Contains(all, "image.") {
		t.Errorf("a favorite and the inbox wrote %q", fields)
	}
	postForm(t, srv, "/images/1/note", url.Values{"note": {"n"}})
	wantLog(t, "a note", takeEvents(t, cx), `image.changed 1 - {"fields":["note"]}`)
	postForm(t, srv, "/images/1/note", url.Values{"note": {"n"}})
	wantLog(t, "a note set to what it was", takeEvents(t, cx))
	postForm(t, srv, "/images/1/sources/set", url.Values{"site": {"example"}, "url": {"https://example.org/1"}})
	for _, e := range takeEvents(t, cx) {
		if e != `image.changed 1 - {"fields":["sources"]}` {
			t.Errorf("a source wrote %q", e)
		}
	}

	mustCode(t, send(srv, "POST", "/api/v1/images/1/move", bearer, []byte(`{"folder":"sub"}`)), http.StatusOK)
	wantLog(t, "a move", takeEvents(t, cx), `image.moved 1 token:ci {"from":"a.png","to":"`+filepath.Join("sub", "a.png")+`"}`)

	mustCode(t, sendFile(t, srv, "/api/v1/images/1/file", bearer, "b.png", makePNGBytes(t, 20, 20, 9, 9, 9), nil), http.StatusOK)
	now := shaOf(t, cx, 1)
	wantLog(t, "a replace", takeEvents(t, cx), `image.replaced 1 token:ci {"old":"`+sha+`","new":"`+now+`"}`)

	path := filepath.Join(cx.GalleryPath, "sub", "a.png")
	held, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sync := func() {
		t.Helper()
		postForm(t, srv, "/internal/sync", url.Values{})
		settleJobs(t, srv)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	sync()
	rel := filepath.Join("sub", "a.png")
	wantLog(t, "a sync over a file gone", takeEvents(t, cx), `image.missing 1 - {"path":"`+rel+`"}`)
	mustWriteFile(t, path, held, 0o644)
	mustWriteFile(t, filepath.Join(cx.GalleryPath, "new.png"), makePNGBytes(t, 30, 8, 4, 4, 4), 0o644)
	sync()
	got := takeEvents(t, cx)
	slices.Sort(got)
	wantLog(t, "a sync over it back and a new file", got,
		`image.added 2 - {"path":"new.png","origin":"ingest","sha256":"`+shaOf(t, cx, 2)+`","type":"png"}`,
		`image.found 1 - {"path":"`+rel+`"}`)

	mustCode(t, send(srv, "DELETE", "/api/v1/images/1", bearer, nil), http.StatusNoContent)
	wantLog(t, "a delete", takeEvents(t, cx), `image.deleted 1 token:ci {"path":"`+rel+`","sha256":"`+now+`"}`)
}

func TestEvents_OfAFileRenamedUnderTheWatcher(t *testing.T) {
	srv, _ := apiServer(t, func(c *config.Config) { c.Gallery.WatchEnabled = true })
	cx := srv.active()
	id := seedImage(t, srv, "a.png", 12, 10)
	srv.StartWatchers()
	allEvents(t, cx)
	if err := os.Rename(filepath.Join(cx.GalleryPath, "a.png"), filepath.Join(cx.GalleryPath, "b.png")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for countRows(t, cx.DB, "images WHERE id = ? AND canonical_path LIKE '%b.png'", id) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the watcher never saw the rename")
		}
		time.Sleep(50 * time.Millisecond)
	}
	wantLog(t, "a rename on disk", takeEvents(t, cx), fmt.Sprintf(`image.moved %d - {"from":"a.png","to":"b.png"}`, id))
}

func TestEvents_OfATransferNameTheOtherGallery(t *testing.T) {
	srv, src, dst := twoGalleries(t)
	id := seedImage(t, srv, "a.png", 12, 10)
	allEvents(t, src)
	allEvents(t, dst)
	postForm(t, srv, fmt.Sprintf("/images/%d/transfer", id), url.Values{"target": {"second"}, "remove_after": {"1"}})
	settleJobs(t, srv)
	sha := shaOf(t, dst, 1)
	wantLog(t, "the target", takeEvents(t, dst), `image.added 1 - {"path":"a.png","origin":"ingest","sha256":"`+sha+`","type":"png","transfer":"`+src.Name+`"}`)
	got := takeEvents(t, src)
	if n := countRows(t, src.DB, "images"); n == 0 {
		wantLog(t, "the source", got, fmt.Sprintf(`image.deleted %d - {"path":"a.png","sha256":"%s","transfer":"second"}`, id, sha))
	} else {
		t.Errorf("the transfer kept the source; it wrote %q", got)
	}
}
