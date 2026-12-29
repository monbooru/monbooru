package web

import (
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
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
	sha := shaOf(t, srv.Active(), id)
	if _, err := srv.TagSvc().GetOrCreateTag("known_tag", 1); err != nil {
		t.Fatal(err)
	}
	f := addFakePlugin(t, srv, "quality", boxSlot)
	answerWith(f, http.StatusOK, fmt.Sprintf(`{"refresh":5,"blocks":[
		{"pair":["4x copy","<script>alert(1)</script>"]},{"meter":0.82,"label":"Score"},
		{"link":"show them","search":"data:quality.score:<20 \"a b\""},{"link":"all of them","search":"x"},
		{"tags":["known_tag","nobody_knows"],"label":"Would add"},
		{"images":[%d,9999]},
		{"button":"view","mode":"open","path":"/view/12"},{"button":"drop","mode":"relay","path":"/drop","confirm":"Drop the copy?"},
		{"form":[{"key":"below","type":"int","label":"Below","value":1600},{"key":"pass","type":"secret","label":"Pass","value":"given"},{"key":"pin","type":"secret","label":"Pin"}],"submit":"Save","path":"/save"},
		{"text":"<img src=x onerror=alert(1)>"},{"meter":0.4}]}`, id))
	w := do(srv, "GET", panelURL(id))
	mustCode(t, w, http.StatusOK)
	body := w.Body.String()
	if call := f.last(t); call.Method != "GET" || call.Path != fmt.Sprintf("/panel/default/%d/%s", id, sha) || call.Auth != "Bearer peer-quality" {
		t.Errorf("the plugin saw %+v", call)
	}
	for _, want := range []string{
		`Upscaled copy<span class="plugin-by">quality</span>`, `data-refresh="5"`,
		`&lt;script&gt;alert(1)&lt;/script&gt;`, `&lt;img src=x onerror=alert(1)&gt;`,
		`<span class="plugin-meter-value">82%</span></span><a href="/?q=data%3Aquality.score%3A%3C20&#43;%22a&#43;b%22">show them</a></td>`, `<p class="plugin-text"><a href="/?q=x">all of them</a></p>`,
		`width:82%`, `<span class="plugin-meter-value">40%</span></span></p>`, `>known_tag</a>`, `<span class="plugin-tag">nobody_knows</span>`,
		fmt.Sprintf(`href="/images/%d"`, id), `data-href="/plugins/quality/view/12"`, `data-confirm="Drop the copy?"`, `value="1600"`,
	} {
		wantIn(t, body, want)
	}
	for _, no := range []string{"<script", "<img src=x", "/images/9999", `"/drop"`, `"/save"`, "0.82"} {
		wantNotIn(t, body, no)
	}

	handle := regexp.MustCompile(`<form[^>]*data-handle="([^"]+)"`).FindStringSubmatch(body)
	if handle == nil {
		t.Fatal("the form has no handle")
	}
	f.answer = nil
	took := `"plugin-relayed":{"handle":"` + handle[1] + `","plugin":"quality"}`
	wantIn(t, relay(srv, fmt.Sprintf("plugin=quality&slot=box&ids=%d&set_below=640&replace_pass=0&replace_pin=1&handle=%s", id, handle[1])).Header().Get("HX-Trigger"), took)
	call := f.last(t)
	if form, _ := call.Body["form"].(map[string]any); call.Path != "/save" || call.Body["button"] != "Save" || form["below"] != float64(640) || form["pass"] != "given" || form["pin"] != "" {
		t.Errorf("the form relayed %+v", call)
	}
	answerWith(f, http.StatusOK, `{"ok":false,"message":"too small"}`)
	wantNotIn(t, relay(srv, fmt.Sprintf("plugin=quality&slot=box&ids=%d&set_below=1&handle=%s", id, handle[1])).Header().Get("HX-Trigger"), "plugin-relayed")
	n := len(f.seen())
	wantIn(t, relay(srv, fmt.Sprintf("plugin=quality&slot=box&ids=%d&set_below=many&handle=%s", id, handle[1])).Header().Get("HX-Trigger"), "quality: Below: it takes a whole number")
	if len(f.seen()) != n {
		t.Error("a value of the wrong type reached the plugin")
	}
}

func TestAPanelThatFailsSaysSoOnThePageAndTheRow(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "quality", boxSlot)
	fault := func() string {
		f, _ := srv.Peers.Fault("quality")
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
	go func() { srv.Set.Lock(); defer srv.Set.Unlock(); close(locked) }()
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
	editConfig(srv, func(c *config.Config) { c.Plugins[0].Paused = true })
	wantIn(t, do(srv, "GET", panelURL(id)).Body.String(), `<p class="field-hint">paused</p>`)
	if n := len(f.seen()); n != 0 {
		t.Errorf("%d requests reached the plugin", n)
	}
}

func TestAPanelHidesImagesAboveTheViewersCeiling(t *testing.T) {
	srv := newTestServer(t)
	id, hidden := seedImage(t, srv, "a.png", 8, 8), seedImage(t, srv, "b.png", 9, 9)
	mustExec(t, srv.Db().Write, `INSERT INTO image_tags (image_id, tag_id, is_auto, created_at)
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
	editConfig(srv, func(c *config.Config) { c.Auth.Tokens[len(c.Auth.Tokens)-1].Class = "plugin" })
	body := do(srv, "GET", panelURL(id)).Body.String()
	wantIn(t, body, `<p class="field-hint">`+plugins.Starting+`</p>`)
	wantIn(t, body, "plugin-off")
	wantIn(t, body, `data-refresh="2"`)
}

func TestASlashInABlocksPathReachesThePluginEscaped(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "quality", boxSlot)
	for path, want := range map[string]string{
		"/add/fate%2Fstay_night": "/add/fate%2Fstay_night",
		"/add?tag=a%2Fb":         "/add?tag=a%2Fb",
		"/x/%2Fy":                "/x/%2Fy",
		"/x/%2f%2fevil.example/": "/x/%2f%2fevil.example/",
		"/add/é%2Fb":             "/add/%C3%A9%2Fb",
		"/add/a|b%2Fc":           "/add/a%7Cb%2Fc",
		"/add/{z}%2Fc":           "/add/%7Bz%7D%2Fc",
	} {
		answerWith(f, http.StatusOK, fmt.Sprintf(`{"blocks":[{"button":"go","mode":"relay","path":%q},{"button":"see","mode":"open","path":%q},{"form":[{"key":"a","type":"text","label":"A"}],"submit":"Save","path":%q}]}`, path, path, path))
		body := do(srv, "GET", panelURL(id)).Body.String()
		handles := regexp.MustCompile(`data-handle="([^"]+)"`).FindAllStringSubmatch(body, -1)
		href := regexp.MustCompile(`data-href="([^"]+)"`).FindStringSubmatch(body)
		if len(handles) != 2 || href == nil {
			t.Fatalf("%s: the box is %s", path, body)
		}
		f.answer = nil
		for _, h := range handles {
			relay(srv, fmt.Sprintf("plugin=quality&slot=box&ids=%d&set_a=x&handle=%s", id, h[1]))
			if call := f.last(t); call.Method != "POST" || call.Path != want {
				t.Errorf("%s relayed to %s %s, want %s", path, call.Method, call.Path, want)
			}
		}
		wantCode(t, do(srv, "GET", html.UnescapeString(href[1])), http.StatusOK)
		if call := f.last(t); call.Method != "GET" || call.Path != want {
			t.Errorf("%s opened %s %s, want %s", path, call.Method, call.Path, want)
		}
	}
}

func TestAFailedCallCarriesNoSecret(t *testing.T) {
	var buf syncBuffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "quality", boxSlot+`,{"id":"go","slot":"detail-actions","label":"Go","mode":"relay","path":"/go"}`)
	editConfig(srv, func(c *config.Config) { c.Plugins[0].PeerToken = `open"sesame` })
	answerWith(f, http.StatusOK, `{"blocks":[{"button":"x","mode":"open\"sesame","path":"/x"}]}`)
	page := do(srv, "GET", panelURL(id)).Body.String() + do(srv, "GET", "/settings").Body.String()
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	go func() {
		for {
			c, err := raw.Accept()
			if err != nil {
				return
			}
			_, _ = c.Read(make([]byte, 4096))
			_, _ = io.WriteString(c, "HTTP/1.1 500 open\"sesame\r\nContent-Length: 0\r\n\r\n")
			_ = c.Close()
		}
	}()
	editConfig(srv, func(c *config.Config) { c.Auth.Tokens[len(c.Auth.Tokens)-1].PeerURL = "http://" + raw.Addr().String() })
	answer := relay(srv, fmt.Sprintf("plugin=quality&button=go&ids=%d", id)).Header().Get("HX-Trigger")
	page += do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, "box box: block 1 left out")
	wantIn(t, page, "relay Go")
	for where, text := range map[string]string{"page": page, "log": buf.String(), "flash": answer} {
		if strings.Contains(text, "sesame") || !strings.Contains(text, "***") {
			t.Errorf("%s: %s", where, text)
		}
	}
}

func TestAPluginsImagePageButtonsAreInItsBox(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "quality", boxSlot+","+relayButton("now", "detail-actions", "/now"))
	addFakePlugin(t, srv, "rotate", relayButton("turn", "detail-actions", "/turn"))
	alone := addFakePlugin(t, srv, "only-box", strings.Replace(boxSlot, "Upscaled copy", "Box", 1))

	page := do(srv, "GET", fmt.Sprintf("/images/%d", id)).Body.String()
	wantNotIn(t, page, `class="plugin-card"`)
	wantIn(t, page, fmt.Sprintf(`<div class="plugin-line">
<span class="plugin-inline" data-scope="ids=%d"><span class="plugin-card-title">rotate</span>`, id))
	box := page[strings.Index(page, `data-panel="quality/box"`):]
	wantIn(t, box[:strings.Index(box, "</details>")], `<div class="plugin-row plugin-own">`)
	wantIn(t, box[:strings.Index(box, "</details>")], `data-button="now"`)

	answerWith(f, http.StatusNoContent, "")
	answerWith(alone, http.StatusNoContent, "")
	body := do(srv, "GET", panelURL(id)).Body.String()
	wantIn(t, body, `data-panel="quality/box"`)
	wantIn(t, body, `data-plugin="quality"
        data-button="now"`)
	wantNotIn(t, body, "field-hint")
	if w := do(srv, "GET", strings.Replace(panelURL(id), "quality", "only-box", 1)); strings.TrimSpace(w.Body.String()) != "" {
		t.Errorf("a box with no buttons and nothing to show drew %q", w.Body.String())
	}

	answerWith(f, http.StatusOK, `{"blocks":[{"text":"fine"}]}`)
	body = do(srv, "GET", panelURL(id)).Body.String()
	if own, text := strings.Index(body, "plugin-own"), strings.Index(body, "fine"); own < 0 || text < own {
		t.Errorf("the buttons are not the box's first row: %s", body)
	}

	editConfig(srv, func(c *config.Config) { c.Plugins[0].Paused = true })
	body = do(srv, "GET", panelURL(id)).Body.String()
	wantIn(t, body, `disabled title="quality is paused"`)
	wantIn(t, body, `<p class="field-hint">paused</p>`)
}
