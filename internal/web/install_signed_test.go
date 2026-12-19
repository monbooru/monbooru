package web

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/registry"
	"github.com/monbooru/monbooru/internal/shared/manifest"
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger"
)

var signedAt = time.Now().UTC().Truncate(time.Second)

func useTestKey(t *testing.T, srv *Server) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srv.signed = registry.OpenSigned(srv.configSubdir("registry.json"), pub)
	return pub, priv
}

func signedBundle(t *testing.T, priv ed25519.PrivateKey, at time.Time, files map[string]string, withdrawn ...manifest.Withdrawn) []byte {
	t.Helper()
	m := manifest.Manifest{Format: 1, At: at, Files: map[string]string{}, Withdrawn: withdrawn}
	b := manifest.Bundle{Files: map[string][]byte{}}
	for p, data := range files {
		sum := sha256.Sum256([]byte(data))
		m.Files[p], b.Files[p] = hex.EncodeToString(sum[:]), []byte(data)
	}
	body, _ := json.Marshal(m)
	b.Signed = manifest.Signed{Manifest: body, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body))}
	out, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func pluginJSON(archive []byte) string {
	sum := sha256.Sum256(archive)
	return fmt.Sprintf(`{"format":1,"assets":{%q:{"url":"https://github.com/monbooru/registry/releases/download/x/a.tar.gz","size":%d,"sha256":%q}}}`,
		runtime.GOOS+"_"+runtime.GOARCH, len(archive), hex.EncodeToString(sum[:]))
}

const manifestPath = "/api/v1/install/manifest"

func TestAPluginOnlyTheSignedManifestListsInstallsDisabled(t *testing.T) {
	srv, tok := installServer(t, true)
	listing(t, nil)
	pub, priv := useTestKey(t, srv)
	archive := pluginTarGz(t, goodPlugin...)
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusUnprocessableEntity)
	bundle := signedBundle(t, priv, signedAt, map[string]string{"plugins/simple-edit.json": pluginJSON(archive)})
	mustCode(t, send(srv, "PUT", manifestPath, tok.handMade, bundle), http.StatusForbidden)
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, bundle), http.StatusNoContent)
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
	if p, ok := srv.effective("simple-edit"); !ok || !p.Installed || p.Enabled {
		t.Errorf("plugin = %+v, %v: installed and not enabled", p, ok)
	}
	srv.signed = registry.OpenSigned(srv.configSubdir("registry.json"), pub)
	mustCode(t, send(srv, "POST", "/api/v1/install/plugins/simple-edit/remove", tok.monloader, nil), http.StatusNoContent)
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
}

func TestAManifestThatDoesNotCheckIsRefused(t *testing.T) {
	srv, tok := installServer(t, true)
	pub, priv := useTestKey(t, srv)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	files := map[string]string{"plugins/simple-edit.json": pluginJSON([]byte("x"))}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, files)), http.StatusNoContent)
	var tampered manifest.Bundle
	_ = json.Unmarshal(signedBundle(t, priv, signedAt, files), &tampered)
	tampered.Files["plugins/simple-edit.json"] = []byte(pluginJSON([]byte("y")))
	tamperedBody, _ := json.Marshal(tampered)
	for name, tc := range map[string]struct {
		body   []byte
		status int
		code   string
	}{
		"not a bundle":      {[]byte("{"), http.StatusBadRequest, "invalid_request"},
		"a file changed":    {tamperedBody, http.StatusUnprocessableEntity, "bad_manifest"},
		"another key":       {signedBundle(t, other, signedAt, files), http.StatusUnprocessableEntity, "bad_manifest"},
		"an older manifest": {signedBundle(t, priv, signedAt.Add(-time.Hour), files), http.StatusConflict, "older_manifest"},
	} {
		if w := send(srv, "PUT", manifestPath, tok.monloader, tc.body); w.Code != tc.status || !strings.Contains(w.Body.String(), `"`+tc.code+`"`) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	srv.signed = registry.OpenSigned(srv.configSubdir("registry.json"), pub)
	if w := send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt.Add(-time.Hour), files)); w.Code != http.StatusConflict {
		t.Errorf("an older manifest after a restart: %d %s", w.Code, w.Body.String())
	}
}

func TestAPluginTheSignedManifestDoesNotVouchForIsRefused(t *testing.T) {
	srv, tok := installServer(t, true)
	listing(t, nil)
	_, priv := useTestKey(t, srv)
	archive := pluginTarGz(t, goodPlugin...)
	other := pluginTarGz(t, append(goodPlugin, pluginEntry{name: "simple-edit/extra", body: "x", mode: 0o644})...)
	at := signedAt
	for _, tc := range []struct {
		name      string
		files     map[string]string
		withdrawn []manifest.Withdrawn
		code      string
	}{
		{"another archive's sha256", map[string]string{"plugins/simple-edit.json": pluginJSON(other)}, nil, "hash_mismatch"},
		{"withdrawn", map[string]string{"plugins/simple-edit.json": pluginJSON(archive)}, []manifest.Withdrawn{{Kind: "plugins", Name: "simple-edit"}}, "withdrawn"},
		{"another plugin's entry", map[string]string{"plugins/other.json": pluginJSON(archive)}, nil, "not_listed"},
	} {
		at = at.Add(time.Minute)
		mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, at, tc.files, tc.withdrawn...)), http.StatusNoContent)
		if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"`+tc.code+`"`) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
		if _, err := os.Stat(filepath.Join(srv.pluginsDir(), "simple-edit")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left a folder", tc.name)
		}
	}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, at.Add(time.Minute), nil)), http.StatusNoContent)
	listing(t, map[string][]byte{"simple-edit": archive})
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
}

func TestAWithdrawalWinsOverTheReleasesOwnList(t *testing.T) {
	srv, tok := installServer(t, true)
	archive := pluginTarGz(t, goodPlugin...)
	listing(t, map[string][]byte{"simple-edit": archive})
	_, priv := useTestKey(t, srv)
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, nil, manifest.Withdrawn{Kind: "plugins", Name: "simple-edit"})), http.StatusNoContent)
	if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"withdrawn"`) {
		t.Errorf("a withdrawn plugin the release lists: %d %s", w.Code, w.Body.String())
	}
}

func TestTheInstallStateSaysItTakesTheSignedManifest(t *testing.T) {
	srv, tok := installServer(t, true)
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `"signed":true`)
}

func newTagger(size int64) map[string]string {
	return map[string]string{
		"taggers/new-tagger/model.json":            fmt.Sprintf(`{"version":1,"description":"new","files":[{"url":"https://huggingface.co/x/model.onnx","filename":"model.onnx","size":%d,"sha256":%q}]}`, size, sumOf(zeros{}, size)),
		"taggers/new-tagger/dispatch_default.json": `{"version":1,"rules":[]}`,
		"plugins/simple-edit.json":                 pluginJSON([]byte("x")),
	}
}

const newTaggerPath = "/api/v1/install/workers/NAS/models/new-tagger"

func TestATaggerTheWorkersReleaseLacksGoesWithItsRegistryFiles(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	pub, priv := useTestKey(t, srv)
	var got manifest.Bundle
	f.Mu.Lock()
	f.Registry = func(body []byte) error {
		if err := json.Unmarshal(body, &got); err != nil {
			return err
		}
		var doc worker.ModelFile
		if err := json.Unmarshal(got.Files["taggers/new-tagger/model.json"], &doc); err != nil {
			return err
		}
		f.Catalog = append(f.Catalog, doc.Entry("new-tagger"))
		return nil
	}
	f.Mu.Unlock()
	if w := put(srv, newTaggerPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024); w.Code != http.StatusNotFound {
		t.Fatalf("without a manifest: %d %s", w.Code, w.Body.String())
	}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, newTagger(1024))), http.StatusNoContent)
	if w := put(srv, newTaggerPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024); w.Code != http.StatusNoContent {
		t.Fatalf("with the manifest: %d %s", w.Code, w.Body.String())
	}
	if paths := slices.Sorted(maps.Keys(got.Files)); !slices.Equal(paths, []string{"taggers/new-tagger/dispatch_default.json", "taggers/new-tagger/model.json"}) {
		t.Errorf("the worker got %v, want the tagger's files alone", paths)
	}
	if _, err := (manifest.Bundle{Signed: got.Signed, Files: got.Files}).Verify(pub); err != nil {
		t.Errorf("the worker got a bundle that does not check: %v", err)
	}
	f.Mu.Lock()
	f.Models = append(f.Models, worker.Model{Name: "new-tagger", Kind: worker.KindTagger, Digest: "d", Input: worker.Input{Size: 8}, Labels: 1, Ready: true})
	f.Labels["new-tagger"] = worker.Labels{Model: "new-tagger", Labels: []worker.Label{{Name: "smile"}}}
	puts := slices.Clone(f.Puts)
	f.Mu.Unlock()
	if !slices.Equal(puts, []string{"new-tagger/model.onnx"}) {
		t.Errorf("puts = %v", puts)
	}
	w := send(srv, "POST", newTaggerPath+"/check", tok.monloader, nil)
	mustCode(t, w, http.StatusOK)
	if strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Errorf("check: %s", w.Body.String())
	}
}

func TestAnOlderWorkerIsToldItNeedsANewerMonworker(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	_, priv := useTestKey(t, srv)
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, newTagger(1024))), http.StatusNoContent)
	w := put(srv, newTaggerPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "NAS needs monworker v1.1.0 to take a model its release does not list") {
		t.Errorf("an older worker: %d %s", w.Code, w.Body.String())
	}
	f.Mu.Lock()
	defer f.Mu.Unlock()
	if len(f.Puts) != 0 {
		t.Errorf("the file went to the worker: %v", f.Puts)
	}
}

func TestAWorkersRefusalOfTheManifestReachesMonloader(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	_, priv := useTestKey(t, srv)
	f.Mu.Lock()
	f.Registry = func([]byte) error { return errors.New("the registry withdrew it") }
	f.Mu.Unlock()
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, newTagger(1024))), http.StatusNoContent)
	w := put(srv, newTaggerPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "the registry withdrew it") {
		t.Errorf("a refusal: %d %s", w.Code, w.Body.String())
	}
}

func keepStale(t *testing.T, srv *Server, pub ed25519.PublicKey, priv ed25519.PrivateKey, files map[string]string) {
	t.Helper()
	if err := os.WriteFile(srv.configSubdir("registry.json"), signedBundle(t, priv, time.Now().Add(-manifest.MaxAge-time.Hour), files), 0o644); err != nil {
		t.Fatal(err)
	}
	srv.signed = registry.OpenSigned(srv.configSubdir("registry.json"), pub)
}

func TestAManifestMoreThanAWeekOldIsRefused(t *testing.T) {
	srv, tok := installServer(t, true)
	_, priv := useTestKey(t, srv)
	old := signedBundle(t, priv, time.Now().Add(-manifest.MaxAge-time.Hour), map[string]string{"plugins/simple-edit.json": pluginJSON([]byte("x"))})
	if w := send(srv, "PUT", manifestPath, tok.monloader, old); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"stale_manifest"`) || !strings.Contains(w.Body.String(), "more than 7 days old") {
		t.Errorf("a stale manifest: %d %s", w.Code, w.Body.String())
	}
}

func TestAStaleKeptManifestNoLongerVouchesForAPlugin(t *testing.T) {
	srv, tok := installServer(t, true)
	listing(t, nil)
	pub, priv := useTestKey(t, srv)
	archive := pluginTarGz(t, goodPlugin...)
	keepStale(t, srv, pub, priv, map[string]string{"plugins/simple-edit.json": pluginJSON(archive)})
	if w := send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"stale_manifest"`) {
		t.Errorf("a plugin only a stale manifest lists: %d %s", w.Code, w.Body.String())
	}
	listing(t, map[string][]byte{"simple-edit": archive})
	mustCode(t, send(srv, "PUT", "/api/v1/install/plugins/simple-edit", tok.monloader, archive), http.StatusNoContent)
}

func TestAStaleKeptManifestNoLongerVouchesForATagger(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	pub, priv := useTestKey(t, srv)
	f.Mu.Lock()
	f.Registry = func([]byte) error { return nil }
	f.Mu.Unlock()
	keepStale(t, srv, pub, priv, newTagger(1024))
	if w := put(srv, newTaggerPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"stale_manifest"`) {
		t.Errorf("a tagger only a stale manifest holds: %d %s", w.Code, w.Body.String())
	}
}

func TestTheInstallStatePassesOnTheRegistryHashesAWorkerReports(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	f.Mu.Lock()
	f.Catalog[0].Registry = map[string]string{"model.json": "ab", "dispatch_default.json": "cd"}
	f.Mu.Unlock()
	tagger.CurrentPool().Refresh(context.Background())
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `"registry":{"dispatch_default.json":"cd","model.json":"ab"}`)
}

const updatePath = modelPath + "/registry"

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func takeRegistry(f *worker.Fake, got *manifest.Bundle) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Registry = func(body []byte) error {
		if err := json.Unmarshal(body, got); err != nil {
			return err
		}
		for i, e := range f.Catalog {
			prefix := "taggers/" + e.Name + "/"
			for p, data := range got.Files {
				if file, ok := strings.CutPrefix(p, prefix); ok {
					if f.Catalog[i].Registry == nil {
						f.Catalog[i].Registry = map[string]string{}
					}
					f.Catalog[i].Registry[file] = sha(string(data))
				}
			}
		}
		return nil
	}
}

func TestAnUpdateSendsTheKeptRegistryFilesOfATaggerTheWorkerHas(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	pub, priv := useTestKey(t, srv)
	var got manifest.Bundle
	takeRegistry(f, &got)
	if w := send(srv, "POST", updatePath, tok.monloader, nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"not_kept"`) {
		t.Fatalf("without kept files: %d %s", w.Code, w.Body.String())
	}
	mustCode(t, send(srv, "POST", updatePath, tok.handMade, nil), http.StatusForbidden)
	mustCode(t, send(srv, "POST", "/api/v1/install/workers/local/models/wd-swinv2/registry", tok.monloader, nil), http.StatusNotFound)
	files := map[string]string{
		"taggers/wd-swinv2/model.json":            `{"version":1,"description":"wd","files":[]}`,
		"taggers/wd-swinv2/dispatch_default.json": `{"version":1,"rules":[{"source":"x","category":""}]}`,
		"taggers/joytag/model.json":               `{"version":1}`,
	}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, files)), http.StatusNoContent)
	mustCode(t, send(srv, "POST", updatePath, tok.monloader, nil), http.StatusNoContent)
	if paths := slices.Sorted(maps.Keys(got.Files)); !slices.Equal(paths, []string{"taggers/wd-swinv2/dispatch_default.json", "taggers/wd-swinv2/model.json"}) {
		t.Errorf("the worker got %v, want the tagger's files alone", paths)
	}
	if _, err := got.Verify(pub); err != nil {
		t.Errorf("the worker got a bundle that does not check: %v", err)
	}
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(),
		fmt.Sprintf(`"registry":{"dispatch_default.json":%q,"model.json":%q}`, sha(files["taggers/wd-swinv2/dispatch_default.json"]), sha(files["taggers/wd-swinv2/model.json"])))
}

func TestAnUpdateCarriesTheWorkersRefusals(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	pub, priv := useTestKey(t, srv)
	files := map[string]string{"taggers/wd-swinv2/model.json": `{"version":1}`}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, files)), http.StatusNoContent)
	if w := send(srv, "POST", updatePath, tok.monloader, nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"worker_too_old"`) {
		t.Errorf("a worker without the route: %d %s", w.Code, w.Body.String())
	}
	f.Mu.Lock()
	f.Registry = func([]byte) error { return errors.New("the registry withdrew it") }
	f.Mu.Unlock()
	if w := send(srv, "POST", updatePath, tok.monloader, nil); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "the registry withdrew it") {
		t.Errorf("a refusal: %d %s", w.Code, w.Body.String())
	}
	keepStale(t, srv, pub, priv, files)
	if w := send(srv, "POST", updatePath, tok.monloader, nil); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"stale_manifest"`) {
		t.Errorf("a stale kept manifest: %d %s", w.Code, w.Body.String())
	}
}

func upscalerBundle(size int64) map[string]string {
	return map[string]string{
		"plugins/viewer.json":      fmt.Sprintf(`{"format":2,"models":[{"name":"new-x4","kind":"upscaler","scale":4,"description":"new","files":[{"url":"https://huggingface.co/x/model.onnx","filename":"model.onnx","size":%d,"sha256":%q}]}]}`, size, sumOf(zeros{}, size)),
		"plugins/simple-edit.json": pluginJSON([]byte("x")),
	}
}

func TestAnUpscalerInstallsAndIsRemovedAsATagger(t *testing.T) {
	const path = "/api/v1/install/workers/NAS/models/new-x4"
	srv, tok, f := installPool(t, 1024)
	_, priv := useTestKey(t, srv)
	var got manifest.Bundle
	f.Mu.Lock()
	f.Registry = func(body []byte) error {
		if err := json.Unmarshal(body, &got); err != nil {
			return err
		}
		models, err := worker.PluginModels(got.Files["plugins/viewer.json"])
		if err != nil || len(models) != 1 {
			return fmt.Errorf("models %v, %v", models, err)
		}
		f.Catalog = append(f.Catalog, models[0].ModelFile().Entry("new-x4"))
		return nil
	}
	f.Mu.Unlock()
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, upscalerBundle(1024))), http.StatusNoContent)
	mustCode(t, put(srv, path+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024), http.StatusNoContent)
	if len(got.Files) != 1 {
		t.Errorf("the worker got %d files, want the file of the plugin that declares the upscaler alone", len(got.Files))
	}
	mustCode(t, send(srv, "POST", path+"/registry", tok.monloader, nil), http.StatusNoContent)
	f.Mu.Lock()
	f.Models = append(f.Models, worker.Model{Name: "new-x4", Kind: worker.KindUpscaler, Scale: 4, Digest: "d", Input: worker.Input{Size: 576, Fill: [3]uint8{255, 255, 255}}, Ready: true})
	f.Mu.Unlock()
	check := send(srv, "POST", path+"/check", tok.monloader, nil)
	mustCode(t, check, http.StatusOK)
	if strings.TrimSpace(check.Body.String()) != `{"ok":true}` || len(f.Calls) != 0 {
		t.Errorf("check = %s, %d tag calls", check.Body.String(), len(f.Calls))
	}
	state := send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String()
	wantIn(t, state, `{"name":"new-x4","kind":"upscaler","state":"installed","enabled":false}`)
	wantIn(t, state, `{"name":"wd-swinv2","state":"installed","enabled":true}`)
	for _, tg := range srv.cfgSnapshot().Tagger.Taggers {
		if tg.Name == "new-x4" {
			t.Error("the upscaler was enabled as a tagger")
		}
	}

	up, err := tagger.CurrentPool().TakeUpscaler("new-x4", tagger.UpscaleAsk{})
	if err != nil {
		t.Fatal(err)
	}
	refusedWith(t, send(srv, "POST", path+"/remove", tok.monloader, nil), http.StatusConflict, "in_use")
	up.Release()
	mustCode(t, send(srv, "POST", path+"/remove", tok.monloader, nil), http.StatusNoContent)
	wantNotIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `"kind":"upscaler","state"`)
}

func TestAnOnDemandWorkerIsReadAgainAtEachStep(t *testing.T) {
	const path = "/api/v1/install/workers/NAS/models/new-x4"
	srv, tok, f := installPool(t, 1024)
	_, priv := useTestKey(t, srv)
	p := tagger.CurrentPool()
	p.Set([]tagger.WorkerDef{{Name: "NAS", URL: p.Workers()[0].URL, Token: "tok", OnDemand: true}})
	f.Mu.Lock()
	f.Registry = func([]byte) error {
		e := f.Catalog[0]
		e.Name, e.Kind, e.Scale, e.Command = "new-x4", worker.KindUpscaler, 4, "curl ..."
		f.Catalog = append(f.Catalog, e)
		return nil
	}
	f.Mu.Unlock()
	state := func() string { return send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String() }
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, upscalerBundle(1024))), http.StatusNoContent)
	mustCode(t, put(srv, path+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024), http.StatusNoContent)
	f.Mu.Lock()
	f.Catalog[1].Command = ""
	f.Models = append(f.Models, worker.Model{Name: "new-x4", Kind: worker.KindUpscaler, Scale: 4, Digest: "d", Input: worker.Input{Size: 576}, Ready: true})
	f.Mu.Unlock()
	check := send(srv, "POST", path+"/check", tok.monloader, nil)
	if strings.TrimSpace(check.Body.String()) != `{"ok":true}` {
		t.Errorf("check = %s", check.Body.String())
	}
	wantIn(t, state(), `{"name":"new-x4","kind":"upscaler","state":"installed","enabled":false}`)
	mustCode(t, send(srv, "POST", path+"/remove", tok.monloader, nil), http.StatusNoContent)
	wantNotIn(t, state(), `"kind":"upscaler","state"`)
	wantIn(t, postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {"NAS"}}).Header().Get("HX-Trigger"), "wd-swinv2 deleted from NAS")
	wantIn(t, state(), `"models":[]`)
}
