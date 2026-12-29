package web

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/plugins/plugintest"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/monwire/registry"
)

func dialog(t *testing.T, srv *Server, name, what string) string {
	t.Helper()
	w := do(srv, "GET", "/settings/plugins/"+name+"/"+what)
	mustCode(t, w, http.StatusOK)
	return w.Body.String()
}

func rowOf(t *testing.T, srv *Server, name string) web.PluginRowView {
	t.Helper()
	row, ok := pluginRowNamed(srv, name)
	if !ok || row.V2 == nil {
		t.Fatalf("no contract 2 row for %s", name)
	}
	return row
}

func installState(srv *Server, name string) (state, reason string) {
	for _, p := range srv.installPlugins() {
		if p.Name == name {
			return string(p.State), p.Reason
		}
	}
	return "", ""
}

func TestEnableApprovesWhatItsDialogShowed(t *testing.T) {
	srv := pluginServer(t)
	plugintest.Write(t, srv.PluginsDir(), "quality", readWrite+"events = [\"image.added\"]\n[[slot]]\nid = \"page\"\nslot = \"nav\"\nlabel = \"Quality\"\npath = \"/\"\n")
	text := dialog(t, srv, "quality", "enable")
	for _, want := range []string{"read the library; edit tags and fields, move and rename files", "images added", "&#34;Quality&#34;, page in the top menu"} {
		wantIn(t, text, want)
	}
	if state, _ := installState(srv, "quality"); state != "installed" {
		t.Errorf("state before Enable = %s", state)
	}

	w := postForm(t, srv, "/settings/plugins/quality/start", url.Values{})
	wantIn(t, w.Body.String(), "since you opened the dialog")
	e, _ := srv.Effective("quality")
	seen := e.Seen()
	plugintest.Write(t, srv.PluginsDir(), "quality", strings.Replace(readWrite, `"write"`, `"delete"`, 1))
	postForm(t, srv, "/settings/plugins/quality/start", url.Values{"seen": {seen}})
	if p, ok := srv.Plugin("quality"); ok && (p.Enabled || p.Contract != 0) || srv.Peers.State("quality") != "stopped" {
		t.Errorf("a folder that changed behind the dialog was approved: %+v", p)
	}

	enable(t, srv, "quality")
	p, _ := srv.Plugin("quality")
	m, ok := p.Approved()
	if !ok || p.Contract != 2 || !p.Enabled || strings.Join(m.Grants, " ") != "read delete" {
		t.Errorf("block = %+v", p)
	}
}

func TestAnUpdateThatAsksForMoreWaitsForEnable(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)

	plugintest.Write(t, srv.PluginsDir(), "quality", strings.Replace(readWrite, `"write"`, `"write", "infer"`, 1)+"models = [\"realesrgan-x4\"]\n")
	if state, _ := installState(srv, "quality"); state != "running" {
		t.Errorf("state of the running one = %s", state)
	}
	w := postForm(t, srv, "/settings/plugins/quality/restart", url.Values{})
	wantIn(t, w.Body.String(), "asks for more: infer, realesrgan-x4")
	if p, _ := srv.Plugin("quality"); p.Enabled || srv.Peers.State("quality") != "stopped" || ownToken(srv, "quality") != nil {
		t.Errorf("block = %+v, %s", p, srv.Peers.State("quality"))
	}
	if state, reason := installState(srv, "quality"); state != "asks_more" || reason != "infer, realesrgan-x4" {
		t.Errorf("install state = %s %q", state, reason)
	}
	text := dialog(t, srv, "quality", "enable")
	_, more, _ := strings.Cut(text, `id="plugin-more"`)
	more, all, _ := strings.Cut(more, `id="plugin-asks"`)
	wantIn(t, text, "quality asks for more")
	wantIn(t, text, "A plugin is a program: read its source and make sure you trust it before you run it.")
	wantIn(t, more, "run models on your workers")
	wantIn(t, more, "realesrgan-x4")
	wantNotIn(t, more, "read the library")
	wantIn(t, all, "read the library")

	enable(t, srv, "quality")
	if run := plugintest.WaitRun(t, folder, 2); run.Hello != http.StatusOK {
		t.Errorf("hello after the approval = %d", run.Hello)
	}
	if state, _ := installState(srv, "quality"); state != "running" {
		t.Errorf("state = %s", state)
	}
}

func TestTheFirstPageOfItsOwnIsSomethingToApprove(t *testing.T) {
	srv := pluginServer(t)
	const button = "[[slot]]\nid = \"go\"\nslot = \"tag-actions\"\nlabel = \"Go\"\nmode = \"relay\"\npath = \"/go\"\n"
	const box = "[[slot]]\nid = \"box\"\nslot = \"tag-panel\"\nlabel = \"Box\"\npath = \"/box\"\n"
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite+button)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)

	plugintest.Write(t, srv.PluginsDir(), "quality", readWrite+button+box)
	w := postForm(t, srv, "/settings/plugins/quality/restart", url.Values{})
	wantIn(t, w.Body.String(), "asks for more: pages of its own")
	if p, _ := srv.Plugin("quality"); p.Enabled || srv.Peers.State("quality") != "stopped" {
		t.Errorf("block = %+v", p)
	}
	_, more, _ := strings.Cut(dialog(t, srv, "quality", "enable"), `id="plugin-more"`)
	more, all, _ := strings.Cut(more, `id="plugin-asks"`)
	wantIn(t, more, "pages of its own")
	wantIn(t, all, "&#34;Box&#34;, box on the tag page")
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 2)

	plugintest.Write(t, srv.PluginsDir(), "quality", readWrite+button+box+"[[slot]]\nid = \"page\"\nslot = \"nav\"\nlabel = \"Page\"\npath = \"/\"\n")
	mustCode(t, postForm(t, srv, "/settings/plugins/quality/restart", url.Values{}), http.StatusOK)
	plugintest.WaitRun(t, folder, 3)
}

func TestAnUpdateThatAsksForLessAppliesAtOnce(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)
	plugintest.Write(t, srv.PluginsDir(), "quality", "contract = 2\nversion = \"0.2.0\"\n[[slot]]\nid = \"page\"\nslot = \"status\"\npath = \"/s\"\n")
	mustCode(t, postForm(t, srv, "/settings/plugins/quality/restart", url.Values{}), http.StatusOK)
	plugintest.WaitRun(t, folder, 2)
	p, _ := srv.Plugin("quality")
	m, _ := p.Approved()
	if strings.Join(m.Grants, " ") != "read" || len(m.Slots) != 1 || strings.Join(ownToken(srv, "quality").Scopes, " ") != "read" {
		t.Errorf("approved = %+v, token %+v", m, ownToken(srv, "quality"))
	}
}

func TestABootStartsOnlyWhatWasApproved(t *testing.T) {
	var dir string
	boot := func(block plugins.PluginConfig) *Server {
		return newTestServerAt(t, false, func(c *config.Config) { c.Plugins = []plugins.PluginConfig{block} }, func(d string) string {
			dir = plugintest.Write(t, filepath.Join(d, "plugins"), "quality", readWrite, plugintest.Silent)
			return filepath.Join(d, "monbooru.toml")
		})
	}
	srv := boot(plugins.PluginConfig{Name: "quality", Enabled: true, Contract: 2, Manifest: `{"contract":2,"grants":["read"]}`})
	if p, _ := srv.Plugin("quality"); p.Enabled || srv.Peers.State("quality") != "stopped" {
		t.Errorf("an update that asks for more started at boot: %+v", p)
	}
	if row := rowOf(t, srv, "quality"); row.V2.StateNote() != "asks for more: write" {
		t.Errorf("row = %s", row.V2.StateNote())
	}

	srv = boot(plugins.PluginConfig{Name: "quality", Enabled: true})
	if p, _ := srv.Plugin("quality"); p.Enabled || srv.Peers.State("quality") != "stopped" {
		t.Errorf("a plugin nobody approved started at boot: %+v", p)
	}

	boot(plugins.PluginConfig{Name: "quality", Enabled: true, Contract: 2, Manifest: `{"contract":2,"grants":["read","write"]}`})
	plugintest.WaitRun(t, dir, 1)
}

func TestAPluginAnOlderMonbooruLeftWithoutItsApprovalIsNotApprovedAndCanBeRemoved(t *testing.T) {
	srv := newTestServerAt(t, false, func(c *config.Config) {
		c.Plugins = []plugins.PluginConfig{{Name: "quality", Enabled: true}}
	}, func(d string) string {
		plugintest.Write(t, filepath.Join(d, "plugins"), "quality", readWrite, plugintest.Silent)
		plugintest.Write(t, filepath.Join(d, "plugins"), "fresh", readWrite, plugintest.Silent)
		return filepath.Join(d, "monbooru.toml")
	})
	e, _ := srv.Effective("quality")
	e.Enabled = true
	if err := srv.RunPlugin(e); !errors.Is(err, web.ErrNotApproved) {
		t.Errorf("runPlugin = %v, want %v", err, web.ErrNotApproved)
	}
	for _, name := range []string{"quality", "fresh"} {
		if row := rowOf(t, srv, name); !row.V2.Removable {
			t.Errorf("%s: Remove is not offered", name)
		}
	}
}

func TestTheRowFollowsThePluginToItsHello(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite, plugintest.Silent)
	enable(t, srv, "quality")
	run := plugintest.WaitRun(t, folder, 1)
	if row := rowOf(t, srv, "quality"); row.V2.State != "starting" || row.Address != "" || row.Conn != "" || row.TokenName != "quality (plugin)" {
		t.Errorf("row before the hello = %+v %+v", row, row.V2)
	}
	if state, _ := installState(srv, "quality"); state != "starting" {
		t.Errorf("install state = %s", state)
	}
	mustCode(t, hello(srv, run.Env["MONBOORU_TOKEN"], run.Base, "127.0.0.1:1"), http.StatusOK)
	if row := rowOf(t, srv, "quality"); row.V2.State != "running" || row.Address != run.Base || row.Conn != "ok" {
		t.Errorf("row after it = %+v %+v", row, row.V2)
	}
	run.Crash()
	waitForManaged(t, srv, "quality", "restarting (1)")
	if row := rowOf(t, srv, "quality"); row.V2.StateWord() != "failing" || row.V2.StateNote() != "restarting (1)" || row.Address != "" {
		t.Errorf("row after a crash = %+v %+v", row, row.V2)
	}
	if state, reason := installState(srv, "quality"); state != "failing" || reason != "restarting (1)" {
		t.Errorf("install state = %s %s", state, reason)
	}
}

func TestAWithdrawalEndsThePluginsToken(t *testing.T) {
	srv, tokens := installServer(t, true)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite, plugintest.Silent)
	enable(t, srv, "quality")
	secret := plugintest.WaitRun(t, folder, 1).Env["MONBOORU_TOKEN"]
	if galleriesAs(srv, secret) != http.StatusOK {
		t.Fatal("the token does not open the API")
	}
	withdraw(t, srv, tokens, "plugins", "quality")
	if galleriesAs(srv, secret) != http.StatusUnauthorized || srv.Peers.State("quality") != "stopped" {
		t.Errorf("token answers %d, plugin %s", galleriesAs(srv, secret), srv.Peers.State("quality"))
	}
	wantIn(t, enable(t, srv, "quality").Body.String(), "withdrawn by the registry")
	if err := srv.EnablePlugin("quality", ""); err == nil {
		t.Error("Enable takes a withdrawn plugin")
	}
	if err := srv.RestartPlugin("quality"); err == nil || srv.Peers.State("quality") != "stopped" {
		t.Errorf("Restart runs a withdrawn plugin: %v", err)
	}
	p, _ := srv.Plugin("quality")
	if _, ok := p.Approved(); !ok || p.Enabled {
		t.Errorf("block = %+v, want it kept, off", p)
	}
	row := rowOf(t, srv, "quality")
	if !row.Withdrawn || !row.V2.Removable {
		t.Errorf("row = %+v", row)
	}
}

func TestMonloadersRemoveLeavesTheRestToTheRow(t *testing.T) {
	srv, tokens := installServer(t, true)
	plugintest.Write(t, srv.PluginsDir(), "quality", readWrite, plugintest.Silent)
	enable(t, srv, "quality")
	waitForManaged(t, srv, "quality", "running")
	disable(t, srv, "quality")
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/quality/remove", tokens.monloader, nil), http.StatusNoContent)
	if _, err := os.Stat(filepath.Join(srv.PluginsDir(), "quality")); !os.IsNotExist(err) {
		t.Errorf("the code folder stays: %v", err)
	}
	row := rowOf(t, srv, "quality")
	if !row.V2.Gone || !row.V2.Removable || row.SelfManaged {
		t.Errorf("row = %+v %+v", row, row.V2)
	}
	data, _ := srv.PluginDataDir("quality")
	if _, err := os.Stat(data); err != nil {
		t.Errorf("its data folder went: %v", err)
	}
	wantIn(t, dialog(t, srv, "quality", "uninstall"), data)
	_, html, _ := strings.Cut(mustGetBody(t, srv, "/settings"), `data-plugin="quality"`)
	html, _, _ = strings.Cut(html, "</tbody>")
	wantIn(t, html, "Removed. Its tags, data and settings stay until you press Remove.")
	for _, gone := range []string{"read the library", "may", "shows", "Neither paired"} {
		wantNotIn(t, html, gone)
	}
}

func removeAll(t *testing.T, srv *Server, name string, ticks ...string) string {
	t.Helper()
	form := url.Values{}
	for _, tick := range ticks {
		form.Set(tick, "1")
	}
	w := postForm(t, srv, "/settings/plugins/"+name+"/uninstall", form)
	mustCode(t, w, http.StatusOK)
	if !srv.Jobs.WaitIdle(10 * time.Second) {
		t.Fatal("the removal job never ended")
	}
	return w.Body.String()
}

func TestRemoveStopsARunningPluginFirst(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)
	if !rowOf(t, srv, "quality").V2.Removable {
		t.Error("Remove is not offered while it runs")
	}
	removeAll(t, srv, "quality", "settings")
	if _, ok := srv.Plugin("quality"); ok {
		t.Error("the block stays")
	}
	if state := srv.Peers.State("quality"); state != "stopped" || ownToken(srv, "quality") != nil {
		t.Errorf("state = %s, token %v", state, ownToken(srv, "quality"))
	}
}

func TestRemoveTakesWhatIsTicked(t *testing.T) {
	srv, tagged := serverWithPluginTags(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)
	disable(t, srv, "quality")
	wantNotIn(t, dialog(t, srv, "quality", "uninstall"), "is running")

	data, _ := srv.PluginDataDir("quality")
	if removeAll(t, srv, "quality"); tagged() != 6 {
		t.Errorf("nothing ticked, and %d tags and values are left of 6", tagged())
	}
	if _, ok := srv.Plugin("quality"); !ok {
		t.Fatal("nothing ticked, and the block went")
	}

	if err := srv.Jobs.Start("tag"); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"tags": {"1"}, "folder": {"1"}, "settings": {"1"}}
	wantIn(t, postForm(t, srv, "/settings/plugins/quality/uninstall", form).Body.String(), "a job is running")
	if _, err := os.Stat(data); err != nil {
		t.Errorf("a refused Remove took the data folder: %v", err)
	}
	srv.Jobs.Complete("")

	removeAll(t, srv, "quality", "tags", "data", "folder", "settings")
	if n := tagged(); n != 0 {
		t.Errorf("%d tags and values are left", n)
	}
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Errorf("the data folder is left: %v", err)
	}
	if _, ok := srv.Plugin("quality"); ok {
		t.Error("the block is left")
	}
	if _, err := os.Stat(filepath.Join(folder, "plugin.toml")); err != nil {
		t.Errorf("a folder put by hand went: %v", err)
	}

	enable(t, srv, "quality")
	disable(t, srv, "quality")
	mustWriteFile(t, filepath.Join(folder, plugins.InstalledList), []byte("plugin.toml\n"), 0o644)
	removeAll(t, srv, "quality", "settings")
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("a folder the registry filled stays: %v", err)
	}
	if _, ok := pluginRowNamed(srv, "quality"); ok {
		t.Error("the row is left")
	}
}

func TestRemoveEndsASelfManagedContract2Pairing(t *testing.T) {
	srv := newTestServer(t)
	tok := pairPeer(srv, "notes")
	editConfig(srv, func(c *config.Config) {
		c.Plugins = []plugins.PluginConfig{{Name: "notes", PeerToken: "x", Contract: 2, Manifest: `{"contract":2}`}}
	})
	if row := rowOf(t, srv, "notes"); !row.SelfManaged || !row.V2.Removable || row.TokenName != tok.Name {
		t.Errorf("row = %+v %+v", row, row.V2)
	}
	removeAll(t, srv, "notes")
	if row := rowOf(t, srv, "notes"); ownToken(srv, "notes") != nil || !row.V2.Gone {
		t.Errorf("row = %+v %+v, want the pairing ended and the block left", row, row.V2)
	}
	removeAll(t, srv, "notes", "settings")
	if _, ok := srv.Plugin("notes"); ok {
		t.Error("the block is left")
	}
}

func TestAnUpdateOfARunningPluginStartsItAgain(t *testing.T) {
	srv := pluginServer(t)
	ml, secret := apitoken.New("monloader (paired)", config.AllScopes)
	ml.Paired = "monloader"
	setTokens(srv, append(srv.Conf.Current().Auth.Tokens, ml))
	editConfig(srv, func(c *config.Config) { c.Monloader.InstallsOff = false })
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)
	manifest, err := os.ReadFile(filepath.Join(folder, "plugin.toml"))
	if err != nil {
		t.Fatal(err)
	}
	update := func(toml string) []byte {
		archive := pluginTarGz(t, pluginEntry{name: "quality/", mode: 0o755}, pluginEntry{name: "quality/plugin.toml", body: toml, mode: 0o644})
		listing(t, srv, map[string][]byte{"quality": archive})
		return archive
	}

	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/quality", "Bearer "+secret, update(string(manifest)+"# 0.1.1\n")), http.StatusNoContent)
	if run := plugintest.WaitRun(t, folder, 2); run.Hello != http.StatusOK {
		t.Errorf("hello after the update = %d", run.Hello)
	}
	if p, _ := srv.Plugin("quality"); !p.Enabled {
		t.Errorf("block = %+v, want it still enabled", p)
	}

	more := strings.Replace(string(manifest), `"write"`, `"write", "infer"`, 1) + "models = [\"realesrgan-x4\"]\n"
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/quality", "Bearer "+secret, update(more)), http.StatusNoContent)
	if state, reason := installState(srv, "quality"); state != "asks_more" || reason != "infer, realesrgan-x4" {
		t.Errorf("an update that asks for more = %s %q", state, reason)
	}
}

func TestAnInstallWaitsForWhatThePluginIsDoing(t *testing.T) {
	srv, tokens := installServer(t, true)
	release := srv.Peers.Hold("quality")
	plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	done := make(chan int, 1)
	go func() {
		done <- send(srv, "POST", "/api/v1/install/plugins/quality/remove", tokens.monloader, nil).Code
	}()
	select {
	case code := <-done:
		t.Errorf("the remove answered %d while the plugin was held", code)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	if code := <-done; code != http.StatusNoContent {
		t.Errorf("remove = %d", code)
	}
}

func serverWithPluginTags(t *testing.T) (*Server, func() int) {
	t.Helper()
	srv := pluginServer(t)
	addRemovableGallery(t, srv, "second", filepath.Join(t.TempDir(), "second"))
	galleries := []*gallery.Gallery{srv.Get(srv.ActiveGallery()), srv.Get("second")}
	for _, cx := range galleries {
		id, _, _ := seedMergeTarget(t, srv, cx.Name)
		own, both := tagNamed(t, cx, "low_quality"), tagNamed(t, cx, "kept")
		for _, add := range []struct {
			tags   []int64
			source string
		}{{[]int64{both}, ""}, {[]int64{own, both}, "plugin:quality"}} {
			if _, err := cx.TagSvc.AddTagsToOneImage(id, add.tags, add.source); err != nil {
				t.Fatal(err)
			}
		}
		for _, owner := range []string{"quality", "other"} {
			if _, err := cx.DB.Write.Exec(`INSERT INTO image_plugin_data (image_id, plugin, key, num) VALUES (?, ?, 'score', 1)`, id, owner); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			if n := rowsIn(t, cx, `SELECT COUNT(*) FROM image_tags WHERE tag_id = ?`, both); n != 1 {
				t.Errorf("%s: a tag the user holds too is on %d images, want 1", cx.Name, n)
			}
			if n := rowsIn(t, cx, `SELECT COUNT(*) FROM image_plugin_data WHERE plugin = 'other'`); n != 1 {
				t.Errorf("%s: another plugin's data is %d rows, want 1", cx.Name, n)
			}
		})
	}
	return srv, func() int {
		n := 0
		for _, cx := range galleries {
			n += rowsIn(t, cx, `SELECT COUNT(*) FROM image_tag_sources WHERE source = 'plugin:quality'`)
			n += rowsIn(t, cx, `SELECT COUNT(*) FROM image_plugin_data WHERE plugin = 'quality'`)
		}
		return n
	}
}

func rowsIn(t *testing.T, cx *gallery.Gallery, query string, args ...any) int {
	t.Helper()
	var n int
	if err := cx.DB.Read.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func withdraw(t *testing.T, srv *Server, tokens installTokens, kind, name string) {
	t.Helper()
	_, priv := useTestKey(t, srv)
	mustCode(t, send(srv, "PUT", manifestPath, tokens.monloader, signedBundle(t, priv, signedAt, nil, registry.Withdrawn{Kind: kind, Name: name})), http.StatusNoContent)
}

func TestAPluginWhoseFolderChangedUnderItCanBeStopped(t *testing.T) {
	for name, change := range map[string]func(dir string) error{
		"refused": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte("contract = 2\ngrants = [\"root\"]\n"), 0o644)
		},
		"deleted": os.RemoveAll,
	} {
		t.Run(name, func(t *testing.T) {
			srv := pluginServer(t)
			folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
			enable(t, srv, "quality")
			run := plugintest.WaitRun(t, folder, 1)
			if err := change(folder); err != nil {
				t.Fatal(err)
			}
			row := rowOf(t, srv, "quality")
			if !row.V2.Live || row.V2.State != "running" || row.V2.Gone || row.SelfManaged {
				t.Errorf("row = %+v %+v", row, row.V2)
			}
			page := do(srv, "GET", "/settings").Body.String()
			wantIn(t, page, `hx-post="/settings/plugins/quality/stop"`)
			wantNotIn(t, page, `hx-post="/settings/plugins/quality/pause"`)
			disable(t, srv, "quality")
			if galleriesAs(srv, run.Env["MONBOORU_TOKEN"]) != http.StatusUnauthorized || srv.Peers.State("quality") != "stopped" {
				t.Error("it runs on")
			}
			if row := rowOf(t, srv, "quality"); !row.V2.Removable {
				t.Errorf("row = %+v %+v", row, row.V2)
			}
		})
	}
}

func TestMonloaderStopsAPluginAsItsRowsDisableDoes(t *testing.T) {
	srv, tokens := installServer(t, true)
	plugintest.Write(t, srv.PluginsDir(), "quality", readWrite, plugintest.Silent)
	enable(t, srv, "quality")
	waitForManaged(t, srv, "quality", "running")
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/quality/stop", tokens.monloader, nil), http.StatusNoContent)
	if p, _ := srv.Plugin("quality"); p.Enabled || srv.Peers.State("quality") != "stopped" || ownToken(srv, "quality") != nil {
		t.Errorf("block = %+v, %s", p, srv.Peers.State("quality"))
	}
	if state, _ := installState(srv, "quality"); state != "installed" {
		t.Errorf("install state = %s", state)
	}
	w := send(srv, "POST", "/api/v1/install/plugins/nothere/stop", tokens.monloader, nil)
	mustCode(t, w, http.StatusNotFound)
	wantIn(t, w.Body.String(), `"code":"not_installed"`)
}

func TestEnablingAContract1PluginSaysItIsAProgram(t *testing.T) {
	srv := pluginServer(t)
	plugintest.Write(t, srv.PluginsDir(), "notes", "contract = 1\n")
	wantIn(t, send(srv, "GET", "/settings", "", nil).Body.String(), `data-confirm-note="A plugin is a program: read its source and make sure you trust it before you run it."`)
}
