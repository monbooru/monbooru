package web

import (
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/plugins/plugintest"
	"github.com/monbooru/monbooru/internal/core/web"
)

const settingKeys = readWrite + `
[settings.below]
type = "int"
label = "Below"
default = 1600
min = 64
max = 9000
[settings.word]
type = "text"
label = "Word"
pattern = "^[a-z]+$"
default = "abc"
[settings.key]
type = "secret"
label = "Key"
[settings.on]
type = "bool"
label = "On"
default = true
[settings.kind]
type = "choice"
label = "Kind"
choices = ["fast", "good"]
default = "fast"
[settings.tags]
type = "tags"
label = "Tags"
[settings.what]
type = "search"
label = "What"
[settings.where]
type = "gallery"
label = "Where"
[settings.folder]
type = "folder"
label = "Folder"
[settings.pool]
type = "collection"
label = "Pool"
[settings.must]
type = "text"
label = "Must"
required = true
default = "x"
`

func settingsForm(change ...string) url.Values {
	form := url.Values{"set_below": {"100"}, "set_word": {"word"}, "set_on": {"1"}, "set_kind": {"good"}, "set_must": {"y"}}
	for i := 0; i+1 < len(change); i += 2 {
		form.Set(change[i], change[i+1])
	}
	return form
}

func settingsServer(t *testing.T, options ...string) (*Server, string) {
	t.Helper()
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", settingKeys, options...)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)
	return srv, folder
}

func save(t *testing.T, srv *Server, form url.Values) string {
	t.Helper()
	w := postForm(t, srv, "/settings/plugins/quality/settings", form)
	mustCode(t, w, http.StatusOK)
	return w.Body.String()
}

func sent(t *testing.T, folder string, n int) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if calls := plugintest.Calls(folder); len(calls) >= n {
			call := calls[n-1]
			if call.Method != "POST" || call.Path != "/settings" || call.Auth != "Bearer "+plugintest.Runs(folder)[0].Peer {
				t.Errorf("call = %+v", call)
			}
			var body struct{ Values map[string]any }
			mustUnmarshal(t, []byte(call.Body), &body)
			return body.Values
		}
	}
	t.Fatalf("%d settings calls never came", n)
	return nil
}

func TestSettingsGoOutAfterTheHelloAndEachSave(t *testing.T) {
	srv, folder := settingsServer(t)
	defaults := map[string]any{"below": 1600.0, "word": "abc", "key": "", "on": true, "kind": "fast", "tags": []any{}, "what": "", "where": "", "folder": "", "pool": "", "must": "x"}
	if got := sent(t, folder, 1); !reflect.DeepEqual(got, defaults) {
		t.Errorf("after the hello = %v", got)
	}
	var reply web.HelloAnswer
	mustUnmarshal(t, plugintest.Runs(folder)[0].Reply, &reply)
	if !reflect.DeepEqual(reply.Settings, defaults) {
		t.Errorf("the hello's answer = %v", reply.Settings)
	}

	w := postForm(t, srv, "/settings/plugins/quality/settings", settingsForm("replace_key", "1", "set_key", " s3cret ", "set_tags", "a  b", "set_on", ""))
	wantIn(t, w.Body.String(), "Settings of quality saved.")
	wantIn(t, w.Header().Get("HX-Trigger"), "plugin-dialog")
	want := map[string]any{"below": 100.0, "word": "word", "key": " s3cret ", "on": false, "kind": "good", "tags": []any{"a", "b"}, "what": "", "where": "", "folder": "", "pool": "", "must": "y"}
	if got := sent(t, folder, 2); !reflect.DeepEqual(got, want) {
		t.Errorf("after the save = %v", got)
	}

	var read struct{ Values map[string]any }
	secret := plugintest.Runs(folder)[0].Env["MONBOORU_TOKEN"]
	rr := send(srv, "GET", "/api/v1/plugin/settings", "Bearer "+secret, nil)
	mustUnmarshal(t, rr.Body.Bytes(), &read)
	if !reflect.DeepEqual(read.Values, want) || rr.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("read = %v, %v", read.Values, rr.Header())
	}
	made := send(srv, "GET", "/api/v1/plugin/settings", "Bearer nope", nil)
	refusedWith(t, made, http.StatusUnauthorized, "unauthorized")

	again, err := config.File().Load(srv.ConfigPath, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := again.FindPlugin("quality"); p.Settings["below"] != int64(100) || p.Settings["on"] != false || p.Settings["key"] != " s3cret " {
		t.Errorf("monbooru.toml holds %v", p.Settings)
	}
}

func TestASettingIsRefusedByItsName(t *testing.T) {
	srv, folder := settingsServer(t)
	sent(t, folder, 1)
	cx := srv.Active()
	mustMkdirAll(t, filepath.Join(cx.GalleryPath, "sub"), 0o755)
	addRemovableGallery(t, srv, "second", filepath.Join(t.TempDir(), "second"))
	id := seedImage(t, srv, "one.png", 4, 4)
	if err := collections.AddCollectionMembership(cx.DB, id, "Pages", nil); err != nil {
		t.Fatal(err)
	}
	name := srv.ActiveGallery()
	for _, tc := range []struct {
		change []string
		want   string
	}{
		{[]string{"set_below", "63"}, "Below: 64 at least"},
		{[]string{"set_below", "9001"}, "Below: 9000 at most"},
		{[]string{"set_below", "12.5"}, "Below: it takes a whole number"},
		{[]string{"set_below", ""}, ""},
		{[]string{"set_word", "Word"}, "Word: it must match"},
		{[]string{"set_kind", "best"}, "Kind: one of fast, good"},
		{[]string{"set_must", " "}, "Must: it is needed"},
		{[]string{"set_what", `"open`}, "What: the search does not read: unterminated quote"},
		{[]string{"set_what", "width:>100 -cat"}, ""},
		{[]string{"set_where", "third"}, "Where: there is no gallery &#34;third&#34;"},
		{[]string{"set_where", "second"}, ""},
		{[]string{"set_folder", "nowhere"}, "Folder: no gallery has a folder &#34;nowhere&#34;"},
		{[]string{"set_folder", "../gallery"}, "Folder: no gallery has a folder"},
		{[]string{"set_folder", "one.png"}, "Folder: no gallery has a folder"},
		{[]string{"set_folder", "sub"}, ""},
		{[]string{"set_folder", "sub", "set_where", "second"}, "Folder: second has no folder &#34;sub&#34;"},
		{[]string{"set_folder", "sub", "set_where", name}, ""},
		{[]string{"set_pool", "pages"}, ""},
		{[]string{"set_pool", "Nothing"}, "Pool: no gallery has a collection &#34;Nothing&#34;"},
		{[]string{"set_pool", "Pages", "set_where", "second"}, "Pool: second has no collection"},
		{[]string{"set_tags", strings.Repeat("tag ", 2000)}, "Tags: it takes a list of tags"},
	} {
		before, _ := srv.Plugin("quality")
		got := save(t, srv, settingsForm(tc.change...))
		after, _ := srv.Plugin("quality")
		if tc.want == "" {
			wantIn(t, got, "Settings of quality saved.")
			continue
		}
		wantIn(t, got, tc.want)
		if !reflect.DeepEqual(before.Settings, after.Settings) {
			t.Errorf("%v: a refused save changed %v to %v", tc.change, before.Settings, after.Settings)
		}
	}
}

func TestASecretIsNeverShownAgain(t *testing.T) {
	var buf syncBuffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	srv, folder := settingsServer(t)
	save(t, srv, settingsForm("replace_key", "1", "set_key", "hunter2hunter2"))
	if got := sent(t, folder, 2); got["key"] != "hunter2hunter2" {
		t.Fatalf("sent = %v", got)
	}
	form := dialog(t, srv, "quality", "settings")
	wantIn(t, form, ">set</span>")
	wantIn(t, form, "Replace")

	save(t, srv, settingsForm("set_key", "ignored"))
	if got := sent(t, folder, 3); got["key"] != "hunter2hunter2" {
		t.Errorf("key = %v", got["key"])
	}
	for _, page := range []string{form, do(srv, "GET", "/settings").Body.String(), dialog(t, srv, "quality", "enable"), do(srv, "GET", "/internal/plugins/pairing").Body.String(), buf.String()} {
		wantNotIn(t, page, "hunter2hunter2")
		wantNotIn(t, page, plugintest.Runs(folder)[0].Peer+"\"")
	}
	save(t, srv, settingsForm("replace_key", "1"))
	if got := sent(t, folder, 4); got["key"] != "" {
		t.Errorf("key = %v", got["key"])
	}
	wantNotIn(t, dialog(t, srv, "quality", "settings"), "Replace")
}

func TestAnIntFieldIsAsWideAsItsMax(t *testing.T) {
	srv, _ := settingsServer(t)
	form := dialog(t, srv, "quality", "settings")
	wantIn(t, form, `id="plugin-setting-below" value="1600" min="64" max="9000" class="int-field" style="--digits:4">`)
	wantIn(t, form, `<input type="text" name="set_word" id="plugin-setting-word" value="abc">`)
	if d := (web.SettingField{}).Digits(); d != 10 {
		t.Errorf("an int with no max is %d digits wide", d)
	}
}

func TestASecretNeverSavedKeepsItsDefault(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite+`
[settings.key]
type = "secret"
label = "Key"
default = "shipped"
required = true
[settings.other]
type = "secret"
label = "Other"
`)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)
	for i, tc := range []struct {
		form  url.Values
		key   string
		saved map[string]any
	}{
		{url.Values{"replace_key": {"0"}, "replace_other": {"1"}}, "shipped", map[string]any{}},
		{url.Values{"replace_key": {"1"}, "replace_other": {"1"}}, "shipped", map[string]any{}},
		{url.Values{"replace_key": {"1"}, "set_key": {"mine"}}, "mine", map[string]any{"key": "mine"}},
		{url.Values{"replace_key": {"0"}}, "mine", map[string]any{"key": "mine"}},
		{url.Values{"replace_key": {"1"}}, "shipped", map[string]any{}},
	} {
		wantIn(t, save(t, srv, tc.form), "Settings of quality saved.")
		if got := sent(t, folder, i+2); got["key"] != tc.key || got["other"] != "" {
			t.Errorf("%v sent %v", tc.form, got)
		}
		if p, _ := srv.Plugin("quality"); !reflect.DeepEqual(p.Settings, tc.saved) {
			t.Errorf("%v saved %v, want %v", tc.form, p.Settings, tc.saved)
		}
	}
}

func TestAnUpdateKeepsTheSettingsItStillHas(t *testing.T) {
	srv, folder := settingsServer(t)
	save(t, srv, settingsForm("replace_key", "1", "set_key", "kept", "set_below", "5000"))
	sent(t, folder, 2)
	plugintest.Write(t, srv.PluginsDir(), "quality", readWrite+`
[settings.key]
type = "secret"
label = "Key"
[settings.below]
type = "int"
label = "Below"
default = 7
max = 10
[settings.fresh]
type = "text"
label = "Fresh"
default = "new"
`)
	mustCode(t, postForm(t, srv, "/settings/plugins/quality/restart", url.Values{}), http.StatusOK)
	plugintest.WaitRun(t, folder, 2)
	p, _ := srv.Plugin("quality")
	if !reflect.DeepEqual(p.Settings, map[string]any{"key": "kept"}) {
		t.Errorf("settings = %v", p.Settings)
	}
	var reply web.HelloAnswer
	mustUnmarshal(t, plugintest.Runs(folder)[1].Reply, &reply)
	if !reflect.DeepEqual(reply.Settings, map[string]any{"key": "kept", "below": 7.0, "fresh": "new"}) {
		t.Errorf("values = %v", reply.Settings)
	}
}

func TestAnUpdateThatMakesASecretATextDropsItsValue(t *testing.T) {
	srv, folder := settingsServer(t)
	save(t, srv, settingsForm("replace_key", "1", "set_key", "hunter2hunter2"))
	sent(t, folder, 2)
	plugintest.Write(t, srv.PluginsDir(), "quality", strings.Replace(settingKeys, `type = "secret"`, `type = "text"`, 1))
	mustCode(t, postForm(t, srv, "/settings/plugins/quality/restart", url.Values{}), http.StatusOK)
	plugintest.WaitRun(t, folder, 2)
	wantNotIn(t, dialog(t, srv, "quality", "settings"), "hunter2hunter2")
	if p, _ := srv.Plugin("quality"); p.Settings["key"] != nil || p.Settings["word"] != "word" {
		t.Errorf("settings = %v", p.Settings)
	}
}

func TestAPluginThatDoesNotTakeItsSettingsSaysSoOnItsRow(t *testing.T) {
	srv, folder := settingsServer(t, plugintest.Silent)
	run := plugintest.Runs(folder)[0]
	up := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings" {
			panic(http.ErrAbortHandler)
		}
	}))
	defer up.Close()
	mustCode(t, hello(srv, run.Env["MONBOORU_TOKEN"], up.URL, "127.0.0.1:1"), http.StatusOK)
	for range 200 {
		if row := rowOf(t, srv, "quality"); row.V2.Fault != nil {
			if row.V2.Fault.Call != "settings" || !strings.HasPrefix(row.V2.Fault.Text, "no answer") {
				t.Errorf("fault = %+v", row.V2.Fault)
			}
			wantIn(t, do(srv, "GET", "/settings").Body.String(), " settings: no answer")
			disable(t, srv, "quality")
			enable(t, srv, "quality")
			if row := rowOf(t, srv, "quality"); row.V2.Fault != nil {
				t.Errorf("the last run's fault stays: %+v", row.V2.Fault)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no fault on the row")
}

func TestAPluginWithoutSettingsIsSentNone(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	run := plugintest.WaitRun(t, folder, 1)
	srv.SendSettings("quality")
	if calls := plugintest.Calls(folder); len(calls) != 0 {
		t.Errorf("calls = %+v", calls)
	}
	if !strings.Contains(string(run.Reply), `"settings":{}`) {
		t.Errorf("the hello answers %s", run.Reply)
	}
}

func TestASelfManagedContract2PluginGetsItsSettingsOnceItPairs(t *testing.T) {
	got := make(chan string, 4)
	up := newRecorder(t, got)
	srv := newTestServer(t)
	manifest := `{"contract":2,"settings":{"key":{"type":"secret","label":"Key"},"word":{"type":"text","label":"Word","default":"w"}}}`
	req := `{"app":"notes","url":"` + up + `","contract":2,"peer_token":"mine","manifest":` + manifest + `}`
	r := httptest.NewRequest("POST", "/api/v1/pair/request", strings.NewReader(req))
	r.RemoteAddr = "127.0.0.1:9"
	w := serve(srv, r)
	mustCode(t, w, http.StatusOK)
	var accepted struct {
		RequestID string `json:"request_id"`
	}
	mustUnmarshal(t, w.Body.Bytes(), &accepted)
	pairApprove(srv, accepted.RequestID)
	_, st := pairStatus(t, srv, accepted.RequestID)
	want := func(body string) {
		t.Helper()
		select {
		case line := <-got:
			if line != "Bearer mine "+body {
				t.Errorf("the plugin got %s, want %s", line, body)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the plugin got no settings")
		}
	}
	want(`{"values":{"key":"","word":"w"}}`)
	mustCode(t, postForm(t, srv, "/settings/plugins/notes/settings", url.Values{"set_word": {"v"}, "replace_key": {"1"}, "set_key": {"open-sesame"}}), http.StatusOK)
	want(`{"values":{"key":"open-sesame","word":"v"}}`)

	mustCode(t, offerAs(srv, req), http.StatusOK)
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), "open-sesame")
	rr := send(srv, "GET", "/api/v1/plugin/settings", "Bearer "+st["token"], nil)
	mustCode(t, rr, http.StatusOK)
	var read struct{ Values map[string]any }
	if err := json.Unmarshal(rr.Body.Bytes(), &read); err != nil || read.Values["key"] != "open-sesame" {
		t.Errorf("read = %s, %v", rr.Body.String(), err)
	}
}
