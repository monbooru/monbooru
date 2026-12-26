package web

import (
	"bytes"
	"encoding/json"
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
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/monwire"
)

func allEvents(t *testing.T, cx *gallery.Gallery) {
	t.Helper()
	if err := cx.DB.SetEventTypes(plugins.Host().Events); err != nil {
		t.Fatal(err)
	}
	mustExec(t, cx.DB.Write, `DELETE FROM events`)
}

func takeEvents(t *testing.T, cx *gallery.Gallery) []string {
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

func shaOf(t *testing.T, cx *gallery.Gallery, id int64) string {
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

type eventPage struct {
	LogID  string `json:"log_id"`
	Oldest int64  `json:"oldest"`
	Next   int64  `json:"next"`
	Newest int64  `json:"newest"`
	Events []struct {
		Seq     int64           `json:"seq"`
		At      string          `json:"at"`
		Type    string          `json:"type"`
		ImageID int64           `json:"image_id"`
		Source  string          `json:"source"`
		Data    json.RawMessage `json:"data"`
	} `json:"events"`
}

func readEvents(t *testing.T, srv *Server, bearer, query string, want int) eventPage {
	t.Helper()
	w := send(srv, "GET", "/api/v1/events?"+query, bearer, nil)
	if w.Code != want {
		t.Fatalf("GET /events?%s = %d %s, want %d", query, w.Code, w.Body.String(), want)
	}
	var p eventPage
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func keepEvents(t *testing.T, srv *Server) (one, two string) {
	t.Helper()
	a, aSecret := apitoken.New("one", config.AllScopes)
	b, bSecret := apitoken.New("two", config.AllScopes)
	setTokens(srv, []apitoken.Token{a, b})
	readEvents(t, srv, "Bearer "+aSecret, "gallery=default", http.StatusOK)
	return "Bearer " + aSecret, "Bearer " + bSecret
}

func TestEventsRoute_ReadsPastACursor(t *testing.T) {
	srv := newTestServer(t)
	one, two := keepEvents(t, srv)
	seedImage(t, srv, "a.png", 12, 10)
	mustExec(t, srv.db().Write, `DELETE FROM events`)
	start := readEvents(t, srv, one, "gallery=default", http.StatusOK)
	if start.LogID == "" || len(start.Events) != 0 {
		t.Fatalf("an empty log = %+v", start)
	}

	for _, body := range []string{`{"tags":["a","b"]}`, `{"tags":["c"]}`} {
		mustCode(t, send(srv, "POST", "/api/v1/images/1/tags", one, []byte(body)), http.StatusOK)
	}
	mustCode(t, send(srv, "DELETE", "/api/v1/images/1/tags", one, []byte(`{"tags":["b"]}`)), http.StatusOK)
	mustCode(t, send(srv, "POST", "/api/v1/images/1/tags", two, []byte(`{"tags":["d"]}`)), http.StatusOK)
	mustCode(t, send(srv, "POST", "/api/v1/images/1/move", two, []byte(`{"folder":"x"}`)), http.StatusOK)

	after := fmt.Sprintf("gallery=default&log_id=%s&after=%d", start.LogID, start.Next)
	got := readEvents(t, srv, two, after+"&self=1", http.StatusOK)
	if len(got.Events) != 3 || got.Events[0].Source != "token:one" || got.Events[1].Source != "token:two" || got.Events[2].Type != "image.moved" {
		t.Fatalf("events = %+v, want one's tags, two's tag and the move", got)
	}
	if want := `{"added":[{"tag":"a","category":"general"},{"tag":"c","category":"general"}]}`; string(got.Events[0].Data) != want {
		t.Errorf("merged tags = %s, want %s", got.Events[0].Data, want)
	}
	if _, err := time.Parse(time.RFC3339, got.Events[0].At); err != nil || got.Events[2].ImageID != 1 || got.Next != got.Events[2].Seq {
		t.Errorf("events = %+v", got)
	}
	if own := readEvents(t, srv, two, after, http.StatusOK); len(own.Events) != 1 || own.Events[0].Source != "token:one" || own.Next != got.Next {
		t.Errorf("without self = %+v, want what two did left out", own)
	}
	if typed := readEvents(t, srv, two, after+"&self=1&types=image.moved,image.added", http.StatusOK); len(typed.Events) != 1 || typed.Next != got.Next {
		t.Errorf("one type = %+v, want the move", typed)
	}
	first := readEvents(t, srv, two, after+"&self=1&limit=1", http.StatusOK)
	if len(first.Events) != 1 || string(first.Events[0].Data) != `{"added":[{"tag":"a","category":"general"}]}` || first.Next != first.Events[0].Seq {
		t.Errorf("limit 1 = %+v", first)
	}
	if from0 := readEvents(t, srv, two, "gallery=default&self=1&limit=1", http.StatusOK); from0.Newest != got.Next || first.Newest != got.Next {
		t.Errorf("newest = %d and %d, want %d", from0.Newest, first.Newest, got.Next)
	}
	mustCode(t, send(srv, "POST", "/api/v1/images/1/tags", two, []byte(`{"tags":["e"]}`)), http.StatusOK)
	if now := readEvents(t, srv, one, fmt.Sprintf("gallery=default&after=%d", first.Newest), http.StatusOK); len(now.Events) != 1 || now.Newest != now.Next || now.Newest <= first.Newest {
		t.Errorf("from now = %+v, want the one tag since", now)
	}

	readEvents(t, srv, one, "", http.StatusBadRequest)
	readEvents(t, srv, one, "gallery=nope", http.StatusBadRequest)
	byHeader := httptest.NewRequest("GET", "/api/v1/events", nil)
	byHeader.Header.Set("Authorization", one)
	byHeader.Header.Set("X-Monbooru-Gallery", "default")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, byHeader)
	mustCode(t, w, http.StatusOK)
	readEvents(t, srv, one, "gallery=default&types=image.nope", http.StatusBadRequest)
	readEvents(t, srv, one, "gallery=default&after=x", http.StatusBadRequest)
	if gone := readEvents(t, srv, one, "gallery=default&log_id=other", http.StatusGone); gone.LogID != start.LogID {
		t.Errorf("another log = %+v", gone)
	}
	readEvents(t, srv, one, fmt.Sprintf("gallery=default&after=%d", got.Next+50), http.StatusGone)
}

func TestEventsRoute_AWaitHoldsNoLock(t *testing.T) {
	srv := newTestServer(t)
	one, two := keepEvents(t, srv)
	addRemovableGallery(t, srv, "second", filepath.Join(t.TempDir(), "second"))
	answered := make(chan int, 1)
	go func() { answered <- send(srv, "GET", "/api/v1/events?gallery=default&wait=30", one, nil).Code }()
	waits := make(chan int, 17)

	handler := srv.Handler()
	wait := func(seconds int) int {
		req := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/events?gallery=second&wait=%d", seconds), nil)
		req.Header.Set("Authorization", two)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}
	for range 17 {
		go func() { waits <- wait(3) }()
	}
	if code := <-waits; code != http.StatusTooManyRequests {
		t.Errorf("the first answer to seventeen waits of one token = %d, want 429", code)
	}
	readEvents(t, srv, two, "gallery=second", http.StatusOK)

	started := time.Now()
	postForm(t, srv, "/internal/gallery/switch", url.Values{"name": {"second"}})
	if took := time.Since(started); took > time.Second {
		t.Errorf("a switch took %s under a wait", took)
	}
	if srv.activeGallery() != "second" {
		t.Fatal("the switch did not take")
	}
	for range 16 {
		if code := <-waits; code != http.StatusOK {
			t.Errorf("a wait without an event = %d", code)
		}
	}
	if code := wait(1); code != http.StatusOK {
		t.Errorf("a wait after the others ended = %d", code)
	}

	mustExec(t, srv.get("default").DB.Write, `INSERT INTO images (sha256, canonical_path, file_type, file_size) VALUES ('x', '/x.png', 'png', 1)`)
	select {
	case code := <-answered:
		if code != http.StatusOK {
			t.Errorf("the wait = %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Error("the wait never saw the event")
	}
}

func TestEventsRoute_AGapIsGone(t *testing.T) {
	srv := newTestServer(t)
	one, _ := keepEvents(t, srv)
	seedImage(t, srv, "a.png", 12, 10)
	seedImage(t, srv, "b.png", 13, 10)
	cx := srv.active()
	mustExec(t, cx.DB.Write, `UPDATE events SET at = unixepoch() - 8 * 86400 WHERE seq <= 3`)
	srv.trimEvents(t.Context())
	gone := readEvents(t, srv, one, "gallery=default&after=1", http.StatusGone)
	if gone.Oldest != 3 {
		t.Errorf("oldest = %d, want 3", gone.Oldest)
	}
	page := readEvents(t, srv, one, "gallery=default&after=3", http.StatusOK)
	if len(page.Events) == 0 || page.Events[0].Seq < 4 {
		t.Errorf("from oldest = %+v", page)
	}
	if from0 := readEvents(t, srv, one, "gallery=default", http.StatusOK); len(from0.Events) != len(page.Events) {
		t.Errorf("after 0 = %+v, want the oldest kept", from0)
	}

	exported := mustExport(t, srv, "default", "db")
	file := filepath.Join(t.TempDir(), "export.db")
	mustWriteFile(t, file, exported.Bytes(), 0o644)
	if bytes.Contains(exported.Bytes(), []byte(`"origin":"`)) {
		t.Error("the export still holds what was logged")
	}
	d, err := db.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, d, "sqlite_master WHERE name IN ('events', 'event_types_on', 'event_context') OR sql LIKE '%event%'"); n != 0 {
		t.Errorf("the export holds %d objects of the log", n)
	}

	mustExec(t, d.Write, `INSERT INTO images (sha256, canonical_path, file_type, file_size) VALUES ('y', '/y.png', 'png', 1)`)
	mustExec(t, d.Write, `INSERT INTO image_collections (image_id, name) SELECT id, 'Set' FROM images WHERE sha256 = 'y'`)
	_ = d.Close()

	addRemovableGallery(t, srv, "second", filepath.Join(t.TempDir(), "second"))
	if err := srv.switchGallery("second"); err != nil {
		t.Fatal(err)
	}
	postForm(t, srv, "/settings/galleries/second/default", url.Values{})
	if err := importNow(srv, "default", "db", exported); err != nil {
		t.Fatal(err)
	}
	after := readEvents(t, srv, one, fmt.Sprintf("gallery=default&log_id=%s&after=%d", page.LogID, page.Next), http.StatusGone)
	if after.LogID == page.LogID || after.LogID == "" {
		t.Errorf("log_id after an import = %q, was %q", after.LogID, page.LogID)
	}
	fresh := srv.get("default")
	if n := countRows(t, fresh.DB, "event_types_on"); n != len(plugins.Host().Events) {
		t.Errorf("%d types on after the import, want all", n)
	}
	if n := countRows(t, fresh.DB, "events"); n != 0 {
		t.Errorf("%d events came with the import", n)
	}
}

func TestEventsRoute_AGalleryClosedDuringTheWaitIsGone(t *testing.T) {
	srv := newTestServer(t)
	one, _ := keepEvents(t, srv)
	addRemovableGallery(t, srv, "second", filepath.Join(t.TempDir(), "second"))
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- send(srv, "GET", "/api/v1/events?gallery=second&wait=30", one, nil) }()
	time.Sleep(300 * time.Millisecond)
	if _, err := srv.removeGallery("second", false); err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-answered:
		var p eventPage
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != http.StatusGone || p.Oldest < 1 || p.LogID == "" {
			t.Errorf("the wait = %d %s, want 410 with a cursor", w.Code, w.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Error("the wait outlived its gallery")
	}
}

func TestAClientsReadLogsEveryTypeForAWeek(t *testing.T) {
	srv := newTestServer(t)
	on := func(name string) int { return countRows(t, srv.get(name).DB, "event_types_on") }
	if n := on("default"); n != 0 {
		t.Errorf("%d types on by default", n)
	}
	keepEvents(t, srv)
	addRemovableGallery(t, srv, "second", filepath.Join(t.TempDir(), "second"))
	if err := srv.renameGallery("second", "third"); err != nil {
		t.Fatal(err)
	}
	if a, b := on("default"), on("third"); a != len(plugins.Host().Events) || b != a {
		t.Errorf("types on = %d and %d, want all %d", a, b, len(plugins.Host().Events))
	}
	today := time.Now().Format(time.DateOnly)
	if got := srv.cfgSnapshot().API.EventsRead; got != today {
		t.Errorf("events_read = %q, want %s", got, today)
	}

	before, err := os.ReadFile(srv.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	marked := "# untouched\n" + string(before)
	mustWriteFile(t, srv.ConfigPath, []byte(marked), 0o644)
	one, _ := keepEvents(t, srv)
	readEvents(t, srv, one, "gallery=default", http.StatusOK)
	if got, _ := os.ReadFile(srv.ConfigPath); string(got) != marked {
		t.Error("a second read the same day wrote the file again")
	}

	if err := srv.WithConfig(func(c *config.Config) error {
		c.API.EventsRead = time.Now().AddDate(0, 0, -8).Format(time.DateOnly)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	srv.syncEventTypes()
	if a, b := on("default"), on("third"); a != 0 || b != 0 {
		t.Errorf("types on = %d and %d a week after the last read", a, b)
	}
}

func TestAPluginsReadLogsNoOtherType(t *testing.T) {
	srv := newTestServer(t)
	tok, secret := apitoken.New("upscale", []string{monwire.ScopeRead})
	tok.Paired, tok.Class = "upscale", apitoken.ClassPluginPaired
	setTokens(srv, []apitoken.Token{tok})
	readEvents(t, srv, "Bearer "+secret, "gallery=default", http.StatusOK)
	if n := countRows(t, srv.db(), "event_types_on"); n != 0 || srv.cfgSnapshot().API.EventsRead != "" {
		t.Errorf("a plugin's read turned %d types on, events_read %q", n, srv.cfgSnapshot().API.EventsRead)
	}
}

func TestAPluginReadsTheTypesItWasApprovedForAlone(t *testing.T) {
	srv := newTestServer(t)
	if err := srv.WithConfig(func(c *config.Config) error {
		c.Plugins = []plugins.PluginConfig{{Name: "upscale", Contract: 2, Manifest: `{"contract":2,"grants":["read"],"events":["image.added"]}`}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tok, secret := apitoken.New("upscale (paired)", []string{monwire.ScopeRead})
	tok.Paired, tok.Class = "upscale", apitoken.ClassPluginPaired
	old, oldSecret := apitoken.New("notes (paired)", []string{monwire.ScopeRead})
	old.Paired = "notes"
	setTokens(srv, []apitoken.Token{tok, old})
	srv.syncEventTypes()
	bearer := "Bearer " + secret

	start := readEvents(t, srv, bearer, "gallery=default&limit=1", http.StatusOK)
	w := send(srv, "GET", "/api/v1/events?gallery=default&types=image.added,image.tags", bearer, nil)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "event_not_approved") {
		t.Errorf("a type it was not approved for = %d %s, want 403", w.Code, w.Body.String())
	}
	seedImage(t, srv, "a.png", 12, 10)
	if p := readEvents(t, srv, bearer, fmt.Sprintf("gallery=default&types=image.added&after=%d", start.Newest), http.StatusOK); len(p.Events) != 1 {
		t.Errorf("events = %+v, want the image added", p.Events)
	}

	for _, after := range []int64{0, start.Newest} {
		readEvents(t, srv, "Bearer "+oldSecret, fmt.Sprintf("gallery=default&types=image.tags&after=%d", after), http.StatusGone)
	}
}

func TestClientReadsLastAWeek(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.Local)
	for day, want := range map[string]bool{"": false, "2026-12-19": true, "2026-12-12": true, "2026-12-11": false, "bad": false} {
		if got := clientReads(day, now); got != want {
			t.Errorf("clientReads(%q) = %v", day, got)
		}
	}
}
