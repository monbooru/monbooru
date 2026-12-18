package web

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/plugins"
)

const boxSlot = `{"id":"box","slot":"detail-panel","label":"Upscaled copy","path":"/panel/{gallery}/{image_id}/{sha256}"}`

func answerWith(f *fakePlugin, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
		return true
	}
}

func panelURL(id int64) string {
	return fmt.Sprintf("/internal/plugins/quality/panel?slot=box&ids=%d", id)
}

func TestAPanelIsDrawnFromThePluginsBlocks(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	var sha string
	if err := srv.db().Read.QueryRow(`SELECT sha256 FROM images WHERE id = ?`, id).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.tagSvc().GetOrCreateTag("known_tag", 1); err != nil {
		t.Fatal(err)
	}
	f := addFakePlugin(t, srv, "quality", boxSlot)
	answerWith(f, http.StatusOK, fmt.Sprintf(`{"refresh":5,"blocks":[
		{"pair":["4x copy","<script>alert(1)</script>"]},{"meter":0.82,"label":"Score"},
		{"link":"show them","search":"data:quality.score:<20 \"a b\""},{"link":"all of them","search":"x"},
		{"tags":["known_tag","nobody_knows"],"label":"Would add"},
		{"images":[%d,9999]},
		{"button":"view","mode":"open","path":"/view/12"},{"button":"drop","mode":"relay","path":"/drop","confirm":"Drop the copy?"},
		{"form":[{"key":"below","type":"int","label":"Below","value":1600}],"submit":"Save","path":"/save"},
		{"text":"<img src=x onerror=alert(1)>"}]}`, id))
	w := do(srv, "GET", panelURL(id))
	mustCode(t, w, http.StatusOK)
	body := w.Body.String()
	if call := f.last(t); call.Method != "GET" || call.Path != fmt.Sprintf("/panel/default/%d/%s", id, sha) || call.Auth != "Bearer peer-quality" {
		t.Errorf("the plugin saw %+v", call)
	}
	for _, want := range []string{
		`Upscaled copy<span class="plugin-by">quality</span>`, `data-refresh="5"`,
		`&lt;script&gt;alert(1)&lt;/script&gt;`, `&lt;img src=x onerror=alert(1)&gt;`,
		`0.82 · <a href="/?q=data%3Aquality.score%3A%3C20&#43;%22a&#43;b%22">show them</a></td>`, `<p class="plugin-text"><a href="/?q=x">all of them</a></p>`,
		`width:82%`, `0.82`, `>known_tag</a>`, `<span class="plugin-tag">nobody_knows</span>`,
		fmt.Sprintf(`href="/images/%d"`, id), `data-href="/plugins/quality/view/12"`, `data-confirm="Drop the copy?"`, `value="1600"`,
	} {
		wantIn(t, body, want)
	}
	for _, no := range []string{"<script", "<img src=x", "/images/9999", `"/drop"`, `"/save"`} {
		wantNotIn(t, body, no)
	}

	handle := regexp.MustCompile(`<form[^>]*data-handle="([^"]+)"`).FindStringSubmatch(body)
	if handle == nil {
		t.Fatal("the form has no handle")
	}
	f.answer = nil
	relay(srv, fmt.Sprintf("plugin=quality&slot=box&ids=%d&set_below=640&handle=%s", id, handle[1]))
	call := f.last(t)
	if form, _ := call.Body["form"].(map[string]any); call.Path != "/save" || call.Body["button"] != "Save" || form["below"] != float64(640) {
		t.Errorf("the form relayed %+v", call)
	}
	n := len(f.seen())
	wantIn(t, relay(srv, fmt.Sprintf("plugin=quality&slot=box&ids=%d&set_below=many&handle=%s", id, handle[1])).Header().Get("HX-Trigger"), "Below: it takes a whole number")
	if len(f.seen()) != n {
		t.Error("a value of the wrong type reached the plugin")
	}
}

func TestAPanelThatFailsSaysSoOnThePageAndTheRow(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "quality", boxSlot)
	fault := func() string {
		f, _ := srv.peers.Fault("quality")
		return f.Call + ": " + f.Text
	}

	answerWith(f, http.StatusNoContent, "")
	if w := do(srv, "GET", panelURL(id)); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "" {
		t.Errorf("a 204 drew %d %q", w.Code, w.Body.String())
	}
	for name, tc := range map[string]struct {
		status    int
		body, why string
	}{
		"an error":   {http.StatusInternalServerError, "", "quality returned 500 Internal Server Error"},
		"a redirect": {http.StatusFound, "", "quality returned 302 Found"},
		"a page":     {http.StatusOK, "<h1>hi</h1>", "the answer is not a box"},
		"too much":   {http.StatusOK, `{"blocks":[],"x":"` + strings.Repeat("x", 256<<10) + `"}`, "the box is over 256 KiB"},
	} {
		answerWith(f, tc.status, tc.body)
		wantIn(t, do(srv, "GET", panelURL(id)).Body.String(), "quality did not answer ("+tc.why)
		if got := fault(); !strings.HasPrefix(got, "box box: "+tc.why) {
			t.Errorf("%s: the row says %q", name, got)
		}
	}
	answerWith(f, http.StatusOK, `{"blocks":[{"text":"fine"}]}`)
	do(srv, "GET", panelURL(id))
	if got := fault(); got != ": " {
		t.Errorf("a good answer left %q on the row", got)
	}

	f.mu.Lock()
	f.answer = func(http.ResponseWriter, *http.Request) bool { time.Sleep(3 * time.Second); return false }
	f.mu.Unlock()
	started := time.Now()
	wantIn(t, do(srv, "GET", panelURL(id)).Body.String(), "quality did not answer (no answer in time)")
	if took := time.Since(started); took > 2800*time.Millisecond {
		t.Errorf("a slow plugin held its box for %s", took)
	}
}

func TestAPanelRequestHoldsNoGalleryLock(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "quality", boxSlot)
	asked, let := make(chan struct{}), make(chan struct{})
	f.answer = func(http.ResponseWriter, *http.Request) bool { close(asked); <-let; return false }
	done := make(chan struct{})
	go func() { do(srv, "GET", panelURL(id)); close(done) }()
	<-asked
	locked := make(chan struct{})
	go func() { srv.set.Lock(); srv.set.Unlock(); close(locked) }() //nolint:staticcheck // only whether it can be had
	select {
	case <-locked:
	case <-time.After(time.Second):
		t.Error("the gallery lock is held while a plugin thinks")
	}
	close(let)
	<-done
}

func TestAPanelIsAskedForByItsOwnPageAlone(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "quality", boxSlot+","+relayButton("now", "detail-actions", "/now"))
	for _, site := range []string{"cross-site", "same-site"} {
		wantCode(t, do(srv, "GET", panelURL(id), [2]string{"Sec-Fetch-Site", site}), http.StatusForbidden)
	}
	wantCode(t, do(srv, "GET", panelURL(id), [2]string{"HX-Request", "true"}, [2]string{"X-Monbooru-Gallery", "other"}), http.StatusConflict)
	for _, target := range []string{panelURL(9999), strings.Replace(panelURL(id), "slot=box", "slot=now", 1), strings.Replace(panelURL(id), "quality", "nobody", 1)} {
		if w := do(srv, "GET", target); w.Code != http.StatusOK || w.Body.Len() != 0 {
			t.Errorf("%s drew %d %q", target, w.Code, w.Body.String())
		}
	}
	srv.cfg.Plugins[0].Paused = true
	wantIn(t, do(srv, "GET", panelURL(id)).Body.String(), `<p class="field-hint">paused</p>`)
	if n := len(f.seen()); n != 0 {
		t.Errorf("%d requests reached the plugin", n)
	}
}

func TestAPanelHidesImagesAboveTheViewersCeiling(t *testing.T) {
	srv := newTestServer(t)
	id, hidden := seedImage(t, srv, "a.png", 8, 8), seedImage(t, srv, "b.png", 9, 9)
	mustExec(t, srv.db().Write, `INSERT INTO image_tags (image_id, tag_id, is_auto, created_at)
		SELECT ?, t.id, 0, datetime('now') FROM tags t JOIN tag_categories c ON c.id = t.category_id WHERE c.name = 'rating' AND t.name = 'explicit'`, hidden)
	f := addFakePlugin(t, srv, "quality", boxSlot)
	answerWith(f, http.StatusOK, `{"blocks":[{"images":[`+strconv.FormatInt(id, 10)+`,`+strconv.FormatInt(hidden, 10)+`]}]}`)
	link := fmt.Sprintf(`href="/images/%d"`, hidden)
	wantIn(t, do(srv, "GET", panelURL(id)).Body.String(), link)
	wantNotIn(t, do(srv, "GET", panelURL(id), [2]string{"Cookie", "monbooru_rating_ceiling=general"}).Body.String(), link)
}

func TestAStartingPluginsPanelWaitsForItsHello(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	addFakePlugin(t, srv, "quality", boxSlot)
	srv.cfg.Auth.Tokens[len(srv.cfg.Auth.Tokens)-1].Class = "plugin"
	body := do(srv, "GET", panelURL(id)).Body.String()
	wantIn(t, body, `<p class="field-hint">`+plugins.Starting+`</p>`)
	wantIn(t, body, "plugin-off")
	wantIn(t, body, `data-refresh="2"`)
}
