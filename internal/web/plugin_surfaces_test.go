package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/monwire/plugin"
)

type pluginCall struct {
	Method, Path, Auth string
	Ceiling            []string
	Body               map[string]any
}

type fakePlugin struct {
	*httptest.Server
	mu    sync.Mutex
	calls []pluginCall

	answer func(w http.ResponseWriter, r *http.Request) bool
}

func (f *fakePlugin) seen() []pluginCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pluginCall{}, f.calls...)
}

func (f *fakePlugin) last(t *testing.T) pluginCall {
	t.Helper()
	calls := f.seen()
	if len(calls) == 0 {
		t.Fatal("the plugin was not called")
	}
	return calls[len(calls)-1]
}

func addFakePlugin(t *testing.T, srv *Server, name, slots string) *fakePlugin {
	t.Helper()
	f := &fakePlugin{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := pluginCall{Method: r.Method, Path: r.URL.RequestURI(), Auth: r.Header.Get("Authorization"), Ceiling: r.Header.Values(plugins.CeilingHeader())}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &call.Body)
		f.mu.Lock()
		f.calls = append(f.calls, call)
		answer := f.answer
		f.mu.Unlock()
		if answer == nil || !answer(w, r) {
			_, _ = io.WriteString(w, `{"ok":true,"message":"done"}`)
		}
	}))
	t.Cleanup(f.Close)
	manifest := `{"contract":2,"slot":[` + slots + `]}`
	if _, r := plugins.Host().ParseJSON([]byte(manifest)); r.Err() != nil {
		t.Fatal(r.Err())
	}
	editConfig(srv, func(c *config.Config) {
		c.Plugins = append(c.Plugins, plugins.PluginConfig{Name: name, Contract: 2, Manifest: manifest, PeerToken: "peer-" + name})
		c.Auth.Tokens = append(c.Auth.Tokens, apitoken.Token{ID: "id-" + name, Name: name, Paired: name,
			Class: apitoken.ClassPluginPaired, PeerURL: f.URL, TokenHash: apitoken.Hash(name), Scopes: config.AllScopes})
	})
	return f
}

func relayButton(id, slot, path string) string {
	return fmt.Sprintf(`{"id":%q,"slot":%q,"label":%q,"mode":"relay","path":%q}`, id, slot, "Do "+id, path)
}

func TestARelayCarriesTheScopeOfItsSlot(t *testing.T) {
	srv := newTestServer(t)
	a, b := seedImage(t, srv, "a.png", 8, 8), seedImage(t, srv, "b.png", 9, 9)
	cat, _, _ := tags.CategoryIDByName(srv.Db(), "character")
	made, err := srv.TagSvc().GetOrCreateTag("hakurei_reimu", cat)
	if err != nil {
		t.Fatal(err)
	}
	tag := made.ID
	if err := collections.AddCollectionMembership(srv.Db(), a, "my set", nil); err != nil {
		t.Fatal(err)
	}
	list, err := collections.ListCollections(srv.Db(), "", "", 1, 0, item.RankCeiling{})
	if err != nil || len(list) != 1 {
		t.Fatalf("collections = %+v, %v", list, err)
	}
	f := addFakePlugin(t, srv, "quality", strings.Join([]string{
		relayButton("img", plugin.SlotViewerActions, "/i/{gallery}/{image_id}"),
		relayButton("tag", plugin.SlotTagActions, "/t/{tag}"),
		relayButton("coll", plugin.SlotCollectionActions, "/c/{collection}"),
		relayButton("pair", plugin.SlotRelationsActions, "/p/{a}/{b}"),
	}, ","))
	for _, tc := range []struct{ name, form, path, scope string }{
		{"an image", fmt.Sprintf("button=img&ids=%d", a), fmt.Sprintf("/i/default/%d", a), fmt.Sprintf(`{"image_ids":[%d]}`, a)},
		{"a tag", fmt.Sprintf("button=tag&tag=%d", tag), "/t/character:hakurei_reimu", fmt.Sprintf(`{"tag":{"category":"character","id":%d,"name":"hakurei_reimu"}}`, tag)},
		{"a collection", fmt.Sprintf("button=coll&collection=%d", list[0].ID), "/c/my%20set", fmt.Sprintf(`{"collection":{"id":%d,"name":"my set"}}`, list[0].ID)},
		{"a pair", fmt.Sprintf("button=pair&a=%d&b=%d", b, a), fmt.Sprintf("/p/%d/%d", b, a), fmt.Sprintf(`{"pair":{"a":%d,"b":%d}}`, b, a)},
	} {
		w := relay(srv, "plugin=quality&"+tc.form)
		wantIn(t, w.Header().Get("HX-Trigger"), `"text":"quality: done"`)
		call := f.last(t)
		scope, _ := json.Marshal(call.Body["scope"])
		if call.Path != tc.path || string(scope) != tc.scope || call.Auth != "Bearer peer-quality" {
			t.Errorf("%s: %s %s, want %s %s", tc.name, call.Path, scope, tc.path, tc.scope)
		}
		if _, ok := call.Body["image_ids"].([]any); !ok {
			t.Errorf("%s: image_ids = %v, want a list", tc.name, call.Body["image_ids"])
		}
	}

	n := len(f.seen())
	for form, want := range map[string]string{
		"button=img&ids=9999":                   "no such image",
		"button=tag&tag=9999":                   "no such tag",
		"button=coll&collection=9999":           "no such collection",
		fmt.Sprintf("button=pair&a=%d&b=99", a): "no such pair",
		"button=img":                            "no images selected",
		"button=nope&ids=1":                     "unknown plugin button",
	} {
		wantIn(t, relay(srv, "plugin=quality&"+form).Header().Get("HX-Trigger"), want)
	}
	if len(f.seen()) != n {
		t.Error("a refused click reached the plugin")
	}
}

func TestAHandleOpensForItsOwnPluginAndSlotAlone(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	panel := `{"id":%q,"slot":"detail-panel","label":"Box","path":"/panel"}`
	f := addFakePlugin(t, srv, "quality", fmt.Sprintf(panel, "box")+","+fmt.Sprintf(panel, "other"))
	addFakePlugin(t, srv, "upscale", fmt.Sprintf(panel, "box"))

	handle := srv.Peers.Seal("quality", "box", plugins.Action{Path: "/drop/7", Label: "drop"})
	form := func(name, slot, handle string) string {
		return fmt.Sprintf("plugin=%s&slot=%s&handle=%s&ids=%d", name, slot, handle, id)
	}
	wantCode(t, relay(srv, form("quality", "box", handle)), http.StatusNoContent)
	if call := f.last(t); call.Path != "/drop/7" || call.Body["button"] != "drop" || call.Body["slot"] != "detail-panel" {
		t.Errorf("relayed %+v", call)
	}
	n := len(f.seen())
	flipped := strings.Replace(handle, handle[:1], map[bool]string{true: "B", false: "A"}[handle[0] == 'A'], 1)
	for name, body := range map[string]string{
		"another slot":       form("quality", "other", handle),
		"another plugin":     form("upscale", "box", handle),
		"one letter changed": form("quality", "box", flipped),
		"made up":            form("quality", "box", "L2Ryb3AvNw"),
		"no base64":          form("quality", "box", "~~"),
		"a slot it lacks":    form("quality", "gone", handle),
	} {
		if w := relay(srv, body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, w.Code)
		}
	}
	if len(f.seen()) != n {
		t.Error("a forged handle reached the plugin")
	}
}

func TestTheMountKeepsItsPagesToThemselves(t *testing.T) {
	srv := newTestServer(t)
	f := addFakePlugin(t, srv, "quality", `{"id":"page","slot":"nav","label":"Quality","path":"/"}`)
	f.answer = func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("Set-Cookie", "monbooru_session=mine")
		w.Header().Set("Service-Worker-Allowed", "/")
		w.Header().Set("X-Own", "kept")
		return false
	}
	w := do(srv, "GET", "/plugins/quality/")
	if h := w.Header(); w.Code != http.StatusOK || h.Get("X-Own") != "kept" || h.Get("Set-Cookie")+h.Get("Service-Worker-Allowed") != "" {
		t.Errorf("mount answered %d %v", w.Code, h)
	}
	wantCode(t, do(srv, "DELETE", "/plugins/quality/copies/7"), http.StatusOK)
	if call := f.last(t); call.Method != "DELETE" || call.Path != "/copies/7" {
		t.Errorf("the plugin saw %+v", call)
	}
	n := len(f.seen())
	wantCode(t, do(srv, "GET", "/plugins/quality/sw.js", [2]string{"Service-Worker", "script"}), http.StatusForbidden)
	if len(f.seen()) != n {
		t.Error("a worker script was fetched from the plugin")
	}
}

func TestACallForAPageCarriesItsCeiling(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "quality", strings.Join([]string{
		relayButton("now", plugin.SlotDetailActions, "/now"),
		`{"id":"box","slot":"detail-panel","label":"Box","path":"/box"}`,
		`{"id":"copy","slot":"viewer-variant","label":"4x","path":"/copy"}`,
		`{"id":"page","slot":"nav","label":"Quality","path":"/"}`,
	}, ","))
	forms := fmt.Sprintf("ids=%d", id)
	for name, ask := range map[string]func(extra ...[2]string){
		"page":  func(extra ...[2]string) { do(srv, "GET", "/plugins/quality/", extra...) },
		"panel": func(extra ...[2]string) { do(srv, "GET", "/internal/plugins/quality/panel?slot=box&"+forms, extra...) },
		"copy": func(extra ...[2]string) {
			do(srv, "GET", "/internal/plugins/quality/variant?slot=copy&"+forms, extra...)
		},
		"leave": func(extra ...[2]string) {
			sendForm(t, srv, "DELETE", "/internal/plugins/quality/variant?slot=copy&"+forms, url.Values{}, extra...)
		},
		"relay": func(extra ...[2]string) {
			postForm(t, srv, "/internal/plugin/relay", url.Values{"plugin": {"quality"}, "button": {"now"}, "ids": {fmt.Sprint(id)}}, extra...)
		},
	} {
		n := len(f.seen())

		ask([2]string{"Cookie", "monbooru_rating_ceiling=sensitive"}, [2]string{plugins.CeilingHeader(), "explicit"})
		ask([2]string{plugins.CeilingHeader(), "general"})
		calls := f.seen()[n:]
		if len(calls) != 2 || !slices.Equal(calls[0].Ceiling, []string{"sensitive"}) || !slices.Equal(calls[1].Ceiling, []string{"explicit"}) {
			t.Errorf("%s: %+v, want sensitive, then explicit", name, calls)
		}
	}
}

func TestABatchButtonIsSentTheMediaItNames(t *testing.T) {
	srv := newTestServer(t)
	png := seedContribImage(t, srv, "shot", models.FileTypePNG)
	clip := seedContribImage(t, srv, "clip", models.FileTypeMP4)
	f := addFakePlugin(t, srv, "quality", `{"id":"go","slot":"batch-bar","label":"Go","mode":"relay","path":"/go","media":"image"}`)
	wantIn(t, do(srv, "GET", "/").Body.String(), `data-button="go"`)

	w := relay(srv, fmt.Sprintf("plugin=quality&button=go&ids=%d&ids=%d", png, clip))
	body := f.last(t).Body
	if got, want := fmt.Sprint(body["image_ids"], body["scope"]), fmt.Sprintf("[%d] map[image_ids:[%d]]", png, png); got != want {
		t.Errorf("sent %s, want %s", got, want)
	}
	wantIn(t, w.Header().Get("HX-Trigger"), "1 of 2 sent; 1 not handled by quality")

	w = relay(srv, fmt.Sprintf("plugin=quality&button=go&ids=%d", clip))
	wantIn(t, w.Header().Get("HX-Trigger"), "nothing selected that quality handles")
	if n := len(f.seen()); n != 1 {
		t.Errorf("%d calls, want none for a selection it does not handle", n)
	}
}

func TestACallThePluginDropsLeavesItUp(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "a.png", 8, 8)
	f := addFakePlugin(t, srv, "quality", relayButton("now", plugin.SlotDetailActions, "/now"))
	f.answer = func(http.ResponseWriter, *http.Request) bool { panic(http.ErrAbortHandler) }
	click := fmt.Sprintf("plugin=quality&button=now&ids=%d", id)
	wantIn(t, relay(srv, click).Header().Get("HX-Trigger"), "did not answer")
	wantCode(t, do(srv, "GET", "/plugins/quality/page"), http.StatusBadGateway)
	if !srv.Peers.Usable(srv.Plugins()[0]) {
		t.Error("a dropped call marked the plugin down")
	}
	f.Close()
	relay(srv, click)
	if srv.Peers.Usable(srv.Plugins()[0]) {
		t.Error("a refused connection left the plugin up")
	}
}

func TestASortOptionNamesItsPluginOnlyWhenTheLabelDoesNot(t *testing.T) {
	srv := newTestServer(t)
	addFakePlugin(t, srv, "quality", `{"id":"by-score","slot":"sort","label":"Quality","key":"score"}`)
	addFakePlugin(t, srv, "speed", `{"id":"by-time","slot":"sort","label":"Time taken","key":"time"}`)
	body := do(srv, "GET", "/?q=sort:data:gone.score").Body.String()
	for _, want := range []string{
		`<optgroup label="plugins">`, `<option value="data:quality.score">Quality</option>`,
		`<option value="data:speed.time">Time taken (speed)</option>`, `<option value="data:gone.score" selected>score (gone)</option>`,
	} {
		wantIn(t, body, want)
	}
}

func TestACopyAndAPageNameTheirPluginWhenAnotherSharesTheLabel(t *testing.T) {
	srv := newTestServer(t)
	seedImage(t, srv, "a.png", 8, 8)
	both := `{"id":"gray","slot":"viewer-variant","label":"gray","path":"/gray"},{"id":"nav","slot":"nav","label":"Everything","path":"/"}`
	addFakePlugin(t, srv, "allslots", both)
	addFakePlugin(t, srv, "selfie", both)
	addFakePlugin(t, srv, "quality", `{"id":"copy","slot":"viewer-variant","label":"4x","path":"/copy"},{"id":"nav","slot":"nav","label":"Quality","path":"/"}`)
	page := do(srv, "GET", "/").Body.String()
	for _, name := range []string{"allslots", "selfie"} {
		wantIn(t, page, `class="reader-counter viewer-variant plugin-named" data-variant="`)
		wantIn(t, page, `data-label="`+name+` gray" aria-pressed="false" hidden>`+name+` gray</button>`)
		wantIn(t, page, `class="nav-plugin plugin-named" title="from `+name+`">`+name+` Everything</a>`)
	}
	wantIn(t, page, `data-label="4x" aria-pressed="false" hidden>4x</button>`)
	wantIn(t, page, `class="nav-plugin" title="from quality">Quality</a>`)
}

func TestAFooterStatusKeepsItsPluginsNameApartFromItsText(t *testing.T) {
	srv := newTestServer(t)
	page := srv.RenderHTML("footer_plugins", web.FooterStates{List: []plugins.Status{{Plugin: "quality", Level: "ok", Text: "0 scored"}}})
	wantIn(t, string(page), `<span class="footer-wide"><span class="ps-name">quality</span><span class="ps-text">: 0 scored</span></span>`)
}

func TestThePageOfAPluginThatIsOffSaysSo(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) {
		c.Plugins = append(c.Plugins, plugins.PluginConfig{Name: "quality", Contract: 2, Manifest: `{"contract":2}`})
	})
	w := do(srv, "GET", "/plugins/quality/look")
	if w.Code != http.StatusServiceUnavailable || strings.TrimSpace(w.Body.String()) != "plugin quality is not available" {
		t.Errorf("page = %d %q", w.Code, w.Body.String())
	}
	wantCode(t, do(srv, "GET", "/plugins/nosuchplugin/look"), http.StatusNotFound)
}
