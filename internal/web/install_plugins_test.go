package web

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire/install"
	"github.com/monbooru/monwire/plugin"
	"github.com/monbooru/monwire/registry"
)

type pluginEntry struct {
	name, body string
	mode       int64
	link       bool

	size int64
}

func pluginTarGz(t *testing.T, entries ...pluginEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: e.name, Mode: e.mode, Size: cmp.Or(e.size, int64(len(e.body)))}
		if e.link {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, "/etc/passwd", 0
		}
		_ = tw.WriteHeader(h)
		if !e.link {
			_, _ = tw.Write([]byte(e.body))
		}
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

func pluginZip(t *testing.T, entries ...pluginEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(os.FileMode(e.mode))
		w, _ := zw.CreateHeader(h)
		_, _ = w.Write([]byte(e.body))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func listing(t *testing.T, srv *Server, archives map[string][]byte) {
	t.Helper()
	_, priv := useTestKey(t, srv)
	files := map[string]string{}
	for name, data := range archives {
		files["plugins/"+name+".json"] = pluginJSON(data)
	}
	var b registry.Bundle
	if err := json.Unmarshal(signedBundle(t, priv, time.Now().UTC().Truncate(time.Second), files), &b); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.signed.Accept(b); err != nil {
		t.Fatal(err)
	}
}

var goodPlugin = []pluginEntry{
	{name: "simple-edit/", mode: 0o755},
	{name: "simple-edit/plugin.toml", body: "name = \"simple-edit\"\ncommand = \"./simple-edit\"\n", mode: 0o644},
	{name: "simple-edit/simple-edit", body: "\x7fELF", mode: 0o755},
}

func TestAListedPluginIsUnpackedAndLeftDisabled(t *testing.T) {
	for form, archive := range map[string][]byte{"tar.gz": pluginTarGz(t, goodPlugin...), "zip": pluginZip(t, goodPlugin[1:]...)} {
		t.Run(form, func(t *testing.T) {
			srv, tok := installServer(t, true)
			listing(t, srv, map[string][]byte{"simple-edit": archive})
			mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
			dir := filepath.Join(srv.PluginsDir(), "simple-edit")
			if _, err := os.Stat(filepath.Join(dir, "plugin.toml")); err != nil {
				t.Fatal("no manifest in the folder")
			}
			info, err := os.Stat(filepath.Join(dir, "simple-edit"))
			if err != nil || info.Mode()&0o100 == 0 {
				t.Errorf("the binary is not executable: %v %v", info, err)
			}
			if p, ok := srv.Effective("simple-edit"); !ok || !p.Installed || p.Enabled {
				t.Errorf("plugin = %+v, %v: installed and not enabled", p, ok)
			}
			mustCode(t, send(srv, "POST", "/api/v1/install/plugins/simple-edit/remove", tok.monloader, nil), http.StatusNoContent)
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Error("remove left the folder")
			}
		})
	}
}

func TestAPluginInstalledAgainLandsDisabled(t *testing.T) {
	srv, tok := installServer(t, true)
	archive := pluginTarGz(t, goodPlugin...)
	listing(t, srv, map[string][]byte{"simple-edit": archive})
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
	_ = srv.SetPluginEnabled("simple-edit", true)
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
	if p, ok := srv.Effective("simple-edit"); !ok || !p.Installed || p.Enabled {
		t.Errorf("plugin = %+v, %v: installed again and not enabled", p, ok)
	}
}

func TestAPluginTurnedOffForMonloaderSaysItCouldNotSave(t *testing.T) {
	archive := pluginTarGz(t, goodPlugin...)
	for name, tc := range map[string]struct {
		method, path string
		body         []byte
		runs         bool
	}{
		"stop":    {"POST", "/api/v1/install/plugins/simple-edit/stop", nil, true},
		"remove":  {"POST", "/api/v1/install/plugins/simple-edit/remove", nil, false},
		"install": {"PUT", "/api/v1/install/plugins/simple-edit", archive, false},
	} {
		t.Run(name, func(t *testing.T) {
			srv, tok := installServer(t, true)
			listing(t, srv, map[string][]byte{"simple-edit": archive})
			dir := installPluginFolder(t, srv, "simple-edit", "command = \"./run.sh\"\n", "cat > /dev/null\n")
			before := folderFiles(t, dir)
			editConfig(srv, func(c *config.Config) { c.Plugins = []plugins.PluginConfig{{Name: "simple-edit", Enabled: true}} })
			if tc.runs {
				srv.Peers.StartManaged(srv.EffectivePlugins())
				defer srv.Peers.Stop("simple-edit")
				waitForManaged(t, srv, "simple-edit", "running")
			}
			unwritableConfig(t, srv)
			w := send(srv, tc.method, tc.path, tok.monloader, tc.body)
			mustCode(t, w, http.StatusInternalServerError)
			wantIn(t, w.Body.String(), "could not save: ")
			if state := srv.Peers.State("simple-edit"); state != "stopped" {
				t.Errorf("the plugin is %s, want stopped", state)
			}
			if after := folderFiles(t, dir); !maps.Equal(after, before) {
				t.Errorf("folder = %v, want it as it was", after)
			}
		})
	}
}

func TestAnInstalledPluginSaysWhichArchiveItCameFrom(t *testing.T) {
	srv, tok := installServer(t, true)
	installPluginFolder(t, srv, "by-hand", "command = \"./run.sh\"\n", "")
	of := func() map[string]string {
		t.Helper()
		var st install.View
		if err := json.Unmarshal(send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, p := range st.Plugins {
			out[p.Name] = p.SHA256
		}
		return out
	}
	for _, body := range []string{"one", "two"} {
		archive := pluginTarGz(t, append(goodPlugin, pluginEntry{name: "simple-edit/notes.txt", body: body, mode: 0o644})...)
		listing(t, srv, map[string][]byte{"simple-edit": archive})
		mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
		sum := sha256.Sum256(archive)
		if got, want := of(), map[string]string{"by-hand": "", "simple-edit": hex.EncodeToString(sum[:])}; !maps.Equal(got, want) {
			t.Errorf("%s: archives = %v, want %v", body, got, want)
		}
	}
}

func TestAPluginArchiveIsRefusedWhole(t *testing.T) {
	srv, tok := installServer(t, true)
	good := pluginTarGz(t, goodPlugin...)
	unlisted := pluginTarGz(t, pluginEntry{name: "other/plugin.toml", body: "x"})
	bad := map[string][]byte{
		"a path out": pluginTarGz(t, append(goodPlugin, pluginEntry{name: "simple-edit/../../x", body: "x"})...),
		"a link":     pluginTarGz(t, append(goodPlugin, pluginEntry{name: "simple-edit/lib", link: true})...),
		"outside":    pluginTarGz(t, append(goodPlugin, pluginEntry{name: "other/x", body: "x"})...),
		"too large":  pluginTarGz(t, append(goodPlugin, pluginEntry{name: "simple-edit/big", body: strings.Repeat("\x00", maxPluginUnpacked+1)})...),
		"a file and a folder": pluginTarGz(t, append(goodPlugin, pluginEntry{name: "simple-edit/a", body: "x", mode: 0o644},
			pluginEntry{name: "simple-edit/a/b", body: "x", mode: 0o644})...),
		"a file and a folder by case": pluginTarGz(t, append(goodPlugin, pluginEntry{name: "simple-edit/A", body: "x", mode: 0o644},
			pluginEntry{name: "simple-edit/a/b", body: "x", mode: 0o644})...),
		"one name by case": pluginZip(t, append(goodPlugin, pluginEntry{name: "simple-edit/PLUGIN.TOML", body: "command = \"./other\"\n", mode: 0o644})...),
	}
	for _, name := range []string{"e\u0301", "run.", "run ", "con", "Aux.txt", "lpt1", "a:b", "a?b", "tab\tname", "lib/nul/x"} {
		bad[name] = pluginTarGz(t, append(goodPlugin, pluginEntry{name: "simple-edit/" + name, body: "x", mode: 0o644})...)
	}
	listing(t, srv, map[string][]byte{"simple-edit": good})
	if w := send(srv, "PUT", "/api/v1/install/plugins/other", tok.monloader, unlisted); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "not_listed") {
		t.Errorf("unlisted: %d %s", w.Code, w.Body.String())
	}
	if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, unlisted); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "hash_mismatch") {
		t.Errorf("another archive: %d %s", w.Code, w.Body.String())
	}
	for name, archive := range bad {
		listing(t, srv, map[string][]byte{"simple-edit": archive})
		if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"bad_archive"`) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
		if _, err := os.Stat(filepath.Join(srv.PluginsDir(), "simple-edit")); !os.IsNotExist(err) {
			t.Fatalf("%s left a folder", name)
		}
	}
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/monbooru", tok.monloader, good), http.StatusUnprocessableEntity)
}

func TestAnArchiveCutOnItsWayIsNotSaidTooLarge(t *testing.T) {
	srv, tok := installServer(t, true)
	listing(t, srv, map[string][]byte{"simple-edit": pluginTarGz(t, goodPlugin...)})
	for name, tc := range map[string]struct {
		body io.Reader
		code int
		want string
	}{
		"cut":       {io.MultiReader(strings.NewReader("half"), iotest.ErrReader(io.ErrUnexpectedEOF)), http.StatusUnprocessableEntity, "the archive is cut"},
		"too large": {io.LimitReader(zeros{}, maxPluginArchive+1), http.StatusRequestEntityTooLarge, "64 MiB at most"},
	} {
		req := httptest.NewRequest("PUT", "/api/v1/install/plugins/simple-edit", tc.body)
		req.Header.Set("Authorization", tok.monloader)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s, want %d %q", name, w.Code, w.Body.String(), tc.code, tc.want)
		}
	}
}

func TestAnArchivePastItsBudgetIsRefusedBeforeTheReadOfAFile(t *testing.T) {
	archive := pluginTarGz(t, append(goodPlugin, pluginEntry{name: "simple-edit/a", body: "x", size: maxPluginUnpacked, mode: 0o644})...)
	if _, err := unpackPlugin("simple-edit", archive); err == nil || !strings.Contains(err.Error(), "more than 256 MiB") {
		t.Errorf("err = %v, want the budget before the file was read", err)
	}
}

func TestTheAnswerListsNoPluginOfItsOwn(t *testing.T) {
	srv, tok := installServer(t, true)
	w := send(srv, "GET", "/api/v1/install", tok.monloader, nil)
	wantIn(t, w.Body.String(), `"signed":true`)
	wantNotIn(t, w.Body.String(), "listed_plugins")
}

func TestRemovingARestartingPluginStopsItFirst(t *testing.T) {
	srv, tok := installServer(t, true)
	dir := installPluginFolder(t, srv, "flaky", "command = \"./run.sh\"\n", "exit 1\n")
	editConfig(srv, func(c *config.Config) { c.Plugins = []plugins.PluginConfig{{Name: "flaky", Enabled: true}} })
	srv.Peers.StartManaged(srv.EffectivePlugins())
	defer srv.Peers.Stop("flaky")
	waitForManaged(t, srv, "flaky", "restarting (1)")
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/flaky/remove", tok.monloader, nil), http.StatusNoContent)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("remove left the folder")
	}
	if got := srv.Peers.State("flaky"); got != "stopped" {
		t.Errorf("state = %q, want stopped", got)
	}
	if p := srv.Conf.Current().FindPlugin("flaky"); p == nil || p.Enabled {
		t.Errorf("block = %+v, want enabled = false", p)
	}
}

func TestAPluginItsManifestRefusesIsListedFailingAndRemoved(t *testing.T) {
	srv, tok := installServer(t, true)
	future := pluginTarGz(t, goodPlugin[0], pluginEntry{name: "simple-edit/plugin.toml", body: "command = \"./simple-edit\"\ncontract = 99\n", mode: 0o644}, goodPlugin[2])
	listing(t, srv, map[string][]byte{"simple-edit": future})
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, future), http.StatusNoContent)
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `"plugins":[{"name":"simple-edit","state":"failing","reason":"it needs plugin contract 99, this monbooru speaks 2","sha256":"`)
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/simple-edit/remove", tok.monloader, nil), http.StatusNoContent)
	if _, err := os.Stat(filepath.Join(srv.PluginsDir(), "simple-edit")); !os.IsNotExist(err) {
		t.Error("remove left the folder")
	}
}

func TestAPluginArchiveWithoutAManifestIsRefused(t *testing.T) {
	srv, tok := installServer(t, true)
	bare := pluginTarGz(t, goodPlugin[0], goodPlugin[2])
	listing(t, srv, map[string][]byte{"simple-edit": bare})
	if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, bare); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"bad_archive"`) || !strings.Contains(w.Body.String(), "plugin.toml") {
		t.Errorf("no plugin.toml: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(srv.PluginsDir(), "simple-edit")); !os.IsNotExist(err) {
		t.Error("the refusal left a folder")
	}
}

func TestRemovingAPairedPluginEndsItsPairing(t *testing.T) {
	var notified atomic.Bool
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		notified.Store(r.URL.Path == "/api/v1/pair/remove")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer stub.Close()
	srv, tok := installServer(t, true)
	installPluginFolder(t, srv, "monedit", "command = \"./run.sh\"\n", "cat > /dev/null\n")
	for i := range srv.Conf.Current().Auth.Tokens {
		if srv.Conf.Current().Auth.Tokens[i].Paired == "monedit" {
			editConfig(srv, func(c *config.Config) { c.Auth.Tokens[i].PeerURL = stub.URL })
		}
	}
	editConfig(srv, func(c *config.Config) {
		c.Plugins = []plugins.PluginConfig{{Name: "monedit", PeerToken: "edit-secret", Enabled: true,
			Buttons: []plugin.Button{{Slot: plugin.SlotDetailActions, Label: "rotate 90", Mode: plugin.ModeRelay, Path: "/rotate"}}}}
	})
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/monedit/remove", tok.monloader, nil), http.StatusNoContent)
	if srv.PairedWith("monedit") {
		t.Error("the paired token survived the removal")
	}
	mustCode(t, send(srv, "GET", "/api/v1/tags", tok.plugin, nil), http.StatusUnauthorized)
	if p := srv.Conf.Current().FindPlugin("monedit"); p != nil && (p.PeerToken != "" || len(p.Buttons) > 0 || p.Enabled) {
		t.Errorf("block = %+v, want no pairing, no buttons, not enabled", p)
	}
	if _, ok := pluginRowNamed(srv, "monedit"); ok {
		t.Error("the removed plugin still has a row")
	}
	if !notified.Load() {
		t.Error("the plugin was not told")
	}
}

func TestAPluginWhoseOfferWaitsReadsWaiting(t *testing.T) {
	srv, tok := installServer(t, true)
	installPluginFolder(t, srv, "monedit", "command = \"./run.sh\"\n", "cat > /dev/null\n")
	editConfig(srv, func(c *config.Config) { c.Plugins = []plugins.PluginConfig{{Name: "monedit", Enabled: true}} })
	srv.Peers.StartManaged(srv.EffectivePlugins())
	defer srv.Peers.Stop("monedit")
	waitForManaged(t, srv, "monedit", "running")
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `{"name":"monedit","state":"running"}`)
	if _, ok := srv.Answer.Pairs.Create(link.Offer{Request: pairing.Request{App: "monedit", URL: "http://127.0.0.1:1"}}); !ok {
		t.Fatal("offer refused")
	}
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `{"name":"monedit","state":"waiting"}`)
}

func TestRemovingAPluginDropsTheOfferItLeftWaiting(t *testing.T) {
	srv, tok := installServer(t, true)
	installPluginFolder(t, srv, "monedit", "command = \"./run.sh\"\n", "cat > /dev/null\n")
	if _, ok := srv.Answer.Pairs.Create(link.Offer{Request: pairing.Request{App: "monedit", URL: "http://127.0.0.1:1"}}); !ok {
		t.Fatal("offer refused")
	}
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/monedit/remove", tok.monloader, nil), http.StatusNoContent)
	if pending := srv.Answer.Pairs.ListPending(); len(pending) != 0 {
		t.Errorf("pending = %+v, want the removed plugin's offer dropped", pending)
	}
}

func folderFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		data, err := os.ReadFile(path)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAnInstallKeepsWhatThePluginPutInItsFolder(t *testing.T) {
	dir := t.TempDir()
	at := func(rel string) string { return filepath.Join(dir, "simple-edit", filepath.FromSlash(rel)) }
	first := map[string]unpackedFile{"plugin.toml": {data: []byte("one")}, "gone.txt": {data: []byte("one")}, "lib/a.txt": {data: []byte("one")}, "x": {data: []byte("one")}}
	if err := writePlugin(dir, "simple-edit", "a1", first); err != nil {
		t.Fatal(err)
	}
	mustMkdirAll(t, at("cache/deep"), 0o755)
	mustMkdirAll(t, at("taken"), 0o755)
	for rel, mode := range map[string]os.FileMode{"credentials.json": 0o600, "cache/deep/1.bin": 0o644, "lib/mine.txt": 0o644, "taken/by-the-archive": 0o644, "folder": 0o644} {
		mustWriteFile(t, at(rel), []byte("mine"), mode)
	}
	if err := os.Symlink("cache", at("link")); err != nil {
		t.Skip("no links here")
	}

	second := map[string]unpackedFile{"plugin.toml": {data: []byte("two")}, "lib/b.txt": {data: []byte("two")}, "taken": {data: []byte("two")}, "folder/new.txt": {data: []byte("two")}}
	if err := writePlugin(dir, "simple-edit", "a2", second); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(at("link")); err != nil || target != "cache" {
		t.Errorf("link = %q, %v", target, err)
	}
	if err := os.Remove(at("link")); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"plugin.toml": "two", "lib/b.txt": "two", "taken": "two", "folder/new.txt": "two",
		"credentials.json": "mine", "cache/deep/1.bin": "mine", "lib/mine.txt": "mine",
		".installed": "sha256:a2\nfolder/new.txt\nlib/b.txt\nplugin.toml\ntaken\n"}
	if got := folderFiles(t, at("")); !maps.Equal(got, want) {
		t.Errorf("folder = %v\nwant %v", got, want)
	}
	if fi, err := os.Stat(at("credentials.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("credentials.json = %v, %v, want its own mode", fi, err)
	}

	if err := writePlugin(dir, "simple-edit", "a3", map[string]unpackedFile{"plugin.toml": {data: []byte("three")}}); err != nil {
		t.Fatal(err)
	}
	got := folderFiles(t, at(""))
	if got["credentials.json"] != "mine" || got["plugin.toml"] != "three" || got["lib/b.txt"] != "" || got["taken"] != "" {
		t.Errorf("folder = %v", got)
	}
}

func TestAnInstallOverAFolderPutByHandKeepsItsFiles(t *testing.T) {
	srv, tok := installServer(t, true)
	archive := pluginTarGz(t, goodPlugin...)
	listing(t, srv, map[string][]byte{"simple-edit": archive})
	dir := installPluginFolder(t, srv, "simple-edit", "command = \"./old\"\n", "")
	mustWriteFile(t, filepath.Join(dir, "credentials.json"), []byte("{}"), 0o600)
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
	got := folderFiles(t, dir)
	if got["credentials.json"] != "{}" || strings.Contains(got["plugin.toml"], "./old") {
		t.Errorf("folder = %v", got)
	}
}

func TestAnInstallThatFailsLeavesTheFolderWhole(t *testing.T) {
	dir := t.TempDir()
	at := filepath.Join(dir, "simple-edit")
	if err := writePlugin(dir, "simple-edit", "a3", map[string]unpackedFile{"plugin.toml": {data: []byte("one")}}); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(at, "locked")
	mustWriteFile(t, secret, []byte("mine"), 0o000)
	if f, err := os.Open(secret); err == nil {
		_ = f.Close()
		t.Skip("this user reads every file")
	}
	if err := writePlugin(dir, "simple-edit", "a3", map[string]unpackedFile{"plugin.toml": {data: []byte("two")}}); err == nil {
		t.Fatal("a file that cannot be read was left behind in silence")
	}
	if err := os.Chmod(secret, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := folderFiles(t, at); got["plugin.toml"] != "one" || got["locked"] != "mine" {
		t.Errorf("folder = %v", got)
	}
	left, err := os.ReadDir(dir)
	if err != nil || len(left) != 1 {
		t.Errorf("the plugins folder holds %v, %v", left, err)
	}
}
