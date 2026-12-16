package web

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/pairing"
)

type pluginEntry struct {
	name, body string
	mode       int64
	link       bool
}

func pluginTarGz(t *testing.T, entries ...pluginEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: e.name, Mode: e.mode, Size: int64(len(e.body))}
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

func listing(t *testing.T, archives map[string][]byte) {
	t.Helper()
	old := listedPlugins
	listedPlugins = func() map[string]contract.PluginAsset {
		out := map[string]contract.PluginAsset{}
		for name, data := range archives {
			sum := sha256.Sum256(data)
			out[name] = contract.PluginAsset{URL: "https://github.com/x", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
		}
		return out
	}
	t.Cleanup(func() { listedPlugins = old })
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
			listing(t, map[string][]byte{"simple-edit": archive})
			mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
			dir := filepath.Join(srv.pluginsDir(), "simple-edit")
			if _, err := os.Stat(filepath.Join(dir, "plugin.toml")); err != nil {
				t.Fatal("no manifest in the folder")
			}
			info, err := os.Stat(filepath.Join(dir, "simple-edit"))
			if err != nil || info.Mode()&0o100 == 0 {
				t.Errorf("the binary is not executable: %v %v", info, err)
			}
			if p, ok := srv.effective("simple-edit"); !ok || !p.Installed || p.Enabled {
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
	listing(t, map[string][]byte{"simple-edit": archive})
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
	srv.setPluginEnabled("simple-edit", true)
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
	if p, ok := srv.effective("simple-edit"); !ok || !p.Installed || p.Enabled {
		t.Errorf("plugin = %+v, %v: installed again and not enabled", p, ok)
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
	}
	listing(t, map[string][]byte{"simple-edit": good})
	if w := send(srv, "PUT", "/api/v1/install/plugins/other", tok.monloader, unlisted); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "not_listed") {
		t.Errorf("unlisted: %d %s", w.Code, w.Body.String())
	}
	if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, unlisted); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "hash_mismatch") {
		t.Errorf("another archive: %d %s", w.Code, w.Body.String())
	}
	for name, archive := range bad {
		listing(t, map[string][]byte{"simple-edit": archive})
		if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"bad_archive"`) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
		if _, err := os.Stat(filepath.Join(srv.pluginsDir(), "simple-edit")); !os.IsNotExist(err) {
			t.Fatalf("%s left a folder", name)
		}
	}
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/monbooru", tok.monloader, good), http.StatusUnprocessableEntity)
}

func TestTheAnswerListsTheReleasesPlugins(t *testing.T) {
	srv, tok := installServer(t, true)
	listing(t, map[string][]byte{"simple-edit": []byte("x")})
	w := send(srv, "GET", "/api/v1/install", tok.monloader, nil)
	wantIn(t, w.Body.String(), `"listed_plugins":{"simple-edit":{"url":"https://github.com/x","size":1,"sha256":"`)
}

func TestRemovingARestartingPluginStopsItFirst(t *testing.T) {
	srv, tok := installServer(t, true)
	dir := installPluginFolder(t, srv, "flaky", "command = \"./run.sh\"\n", "exit 1\n")
	srv.cfg.Plugins = []config.PluginConfig{{Name: "flaky", Enabled: true}}
	srv.peers.StartManaged(srv.effectivePlugins())
	defer srv.peers.Stop("flaky")
	waitForManaged(t, srv, "flaky", "restarting (1)")
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/flaky/remove", tok.monloader, nil), http.StatusNoContent)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("remove left the folder")
	}
	if got := srv.peers.State("flaky"); got != "stopped" {
		t.Errorf("state = %q, want stopped", got)
	}
	if p := srv.cfgSnapshot().FindPlugin("flaky"); p == nil || p.Enabled {
		t.Errorf("block = %+v, want enabled = false", p)
	}
}

func TestAPluginItsManifestRefusesIsListedFailingAndRemoved(t *testing.T) {
	srv, tok := installServer(t, true)
	future := pluginTarGz(t, goodPlugin[0], pluginEntry{name: "simple-edit/plugin.toml", body: "command = \"./simple-edit\"\ncontract = 99\n", mode: 0o644}, goodPlugin[2])
	listing(t, map[string][]byte{"simple-edit": future})
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, future), http.StatusNoContent)
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `"plugins":[{"name":"simple-edit","state":"failing","reason":"it needs plugin contract 99, this monbooru speaks 2"}]`)
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/simple-edit/remove", tok.monloader, nil), http.StatusNoContent)
	if _, err := os.Stat(filepath.Join(srv.pluginsDir(), "simple-edit")); !os.IsNotExist(err) {
		t.Error("remove left the folder")
	}
}

func TestAPluginArchiveWithoutAManifestIsRefused(t *testing.T) {
	srv, tok := installServer(t, true)
	bare := pluginTarGz(t, goodPlugin[0], goodPlugin[2])
	listing(t, map[string][]byte{"simple-edit": bare})
	if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, bare); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"bad_archive"`) || !strings.Contains(w.Body.String(), "plugin.toml") {
		t.Errorf("no plugin.toml: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(srv.pluginsDir(), "simple-edit")); !os.IsNotExist(err) {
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
	for i := range srv.cfg.Auth.Tokens {
		if srv.cfg.Auth.Tokens[i].Paired == "monedit" {
			srv.cfg.Auth.Tokens[i].PeerURL = stub.URL
		}
	}
	srv.cfg.Plugins = []config.PluginConfig{{Name: "monedit", PeerToken: "edit-secret", Enabled: true,
		Buttons: []config.PluginButton{{Slot: config.SlotDetailActions, Label: "rotate 90", Mode: config.ModeRelay, Path: "/rotate"}}}}
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/monedit/remove", tok.monloader, nil), http.StatusNoContent)
	if srv.pairedWith("monedit") {
		t.Error("the paired token survived the removal")
	}
	mustCode(t, send(srv, "GET", "/api/v1/tags", tok.plugin, nil), http.StatusUnauthorized)
	if p := srv.cfgSnapshot().FindPlugin("monedit"); p != nil && (p.PeerToken != "" || len(p.Buttons) > 0 || p.Enabled) {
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
	srv.cfg.Plugins = []config.PluginConfig{{Name: "monedit", Enabled: true}}
	srv.peers.StartManaged(srv.effectivePlugins())
	defer srv.peers.Stop("monedit")
	waitForManaged(t, srv, "monedit", "running")
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `{"name":"monedit","state":"running"}`)
	if _, ok := srv.pairs.Create(peer.Req{Request: pairing.Request{App: "monedit"}, URL: "http://127.0.0.1:1"}); !ok {
		t.Fatal("offer refused")
	}
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `{"name":"monedit","state":"waiting"}`)
}

func TestRemovingAPluginDropsTheOfferItLeftWaiting(t *testing.T) {
	srv, tok := installServer(t, true)
	installPluginFolder(t, srv, "monedit", "command = \"./run.sh\"\n", "cat > /dev/null\n")
	if _, ok := srv.pairs.Create(peer.Req{Request: pairing.Request{App: "monedit"}, URL: "http://127.0.0.1:1"}); !ok {
		t.Fatal("offer refused")
	}
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/monedit/remove", tok.monloader, nil), http.StatusNoContent)
	if pending := srv.pairs.ListPending(); len(pending) != 0 {
		t.Errorf("pending = %+v, want the removed plugin's offer dropped", pending)
	}
}
