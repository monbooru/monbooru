package web

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/shared/contract"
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
		if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusRequestEntityTooLarge {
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
