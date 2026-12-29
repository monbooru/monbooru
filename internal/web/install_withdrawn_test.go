package web

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/monwire/registry"
)

func TestAWithdrawalTurnsOffAnEnabledPlugin(t *testing.T) {
	srv, tok := installServer(t, true)
	_, priv := useTestKey(t, srv)
	installPluginFolder(t, srv, "simple-edit", "command = \"./run.sh\"\n", "cat > /dev/null\n")
	editConfig(srv, func(c *config.Config) { c.Plugins = []plugins.PluginConfig{{Name: "simple-edit", Enabled: true}} })
	srv.Peers.StartManaged(srv.EffectivePlugins())
	defer srv.Peers.Stop("simple-edit")
	waitForManaged(t, srv, "simple-edit", "running")

	withdrawn := registry.Withdrawn{Kind: "plugins", Name: "simple-edit"}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, nil, withdrawn)), http.StatusNoContent)
	waitForManaged(t, srv, "simple-edit", "stopped")
	if p := srv.Conf.Current().FindPlugin("simple-edit"); p == nil || p.Enabled {
		t.Errorf("block = %+v, want enabled false", p)
	}
	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, "Withdrawn by the registry.")
	if strings.Contains(page, "/settings/plugins/simple-edit/start") {
		t.Error("a withdrawn plugin's row offers Enable")
	}
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `{"name":"simple-edit","state":"installed","reason":"withdrawn by the registry"}`)

	w := postForm(t, srv, "/settings/plugins/simple-edit/start", url.Values{})
	wantIn(t, w.Body.String(), "simple-edit is withdrawn by the registry")
	time.Sleep(50 * time.Millisecond)
	if p := srv.Conf.Current().FindPlugin("simple-edit"); p == nil || p.Enabled || srv.Peers.State("simple-edit") != "stopped" {
		t.Errorf("Enable on a withdrawn plugin: block %+v, state %s", p, srv.Peers.State("simple-edit"))
	}

	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt.Add(time.Minute), nil)), http.StatusNoContent)
	if strings.Contains(do(srv, "GET", "/settings").Body.String(), "Withdrawn by the registry.") {
		t.Error("the note stays once the registry no longer withdraws it")
	}
	postForm(t, srv, "/settings/plugins/simple-edit/start", url.Values{})
	waitForManaged(t, srv, "simple-edit", "running")
}

func TestAWithdrawnTaggerIsTurnedOff(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "fresh", Enabled: true})
	taggertest.Use(t, map[string][]string{"fresh": {"red"}, "other": {"blue"}})
	ml, secret := apitoken.New("monloader (paired)", config.AllScopes)
	ml.Paired = "monloader"
	setTokens(srv, []apitoken.Token{ml})
	editConfig(srv, func(c *config.Config) { c.Monloader.InstallsOff = false })
	_, priv := useTestKey(t, srv)

	bundle := signedBundle(t, priv, signedAt, nil, registry.Withdrawn{Kind: "taggers", Name: "fresh"}, registry.Withdrawn{Kind: "taggers", Name: "other"})
	mustCode(t, send(srv, "PUT", manifestPath, "Bearer "+secret, bundle), http.StatusNoContent)
	if taggerEnabled(srv, "fresh") {
		t.Error("a withdrawn tagger stays enabled")
	}
	_, page := getBody(t, srv, "/settings")
	wantIn(t, page, "withdrawn by the registry")
	if strings.Contains(page, "/settings/tagger/fresh/enable") || strings.Contains(page, "/settings/tagger/other/enable") {
		t.Error("a withdrawn tagger's row offers Enable")
	}
	if taggerEnabled(srv, "other") {
		t.Error("a withdrawn tagger a worker holds was turned on as a new one")
	}
	wantIn(t, send(srv, "GET", "/api/v1/install", "Bearer "+secret, nil).Body.String(), `{"name":"fresh","state":"installed","reason":"withdrawn by the registry","enabled":false}`)

	w := postForm(t, srv, "/settings/tagger/fresh/enable", url.Values{})
	wantIn(t, w.Body.String(), "fresh is withdrawn by the registry")
	if taggerEnabled(srv, "fresh") {
		t.Error("Enable turned a withdrawn tagger on")
	}
}

func TestANewerManifestGoesOnToEveryWorkerOnline(t *testing.T) {
	srv, tok := installServer(t, true)
	workers := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"}, tagger.WorkerDef{Name: "old"}, tagger.WorkerDef{Name: "away"})
	away := workers[2].Fake()
	away.Mu.Lock()
	away.Token = "another"
	away.Mu.Unlock()
	tagger.CurrentPool().Refresh(context.Background())
	if states := installWorkers(srv); states != "NAS online, old online, away offline" {
		t.Fatalf("workers: %s", states)
	}
	pub, priv := useTestKey(t, srv)
	var got []registry.Bundle
	f := workers[0].Fake()
	f.Mu.Lock()
	f.Registry = func(body []byte) error {
		var b registry.Bundle
		if err := json.Unmarshal(body, &b); err != nil {
			return err
		}
		got = append(got, b)
		return nil
	}
	f.Mu.Unlock()
	taken := func() []registry.Bundle {
		f.Mu.Lock()
		defer f.Mu.Unlock()
		return slices.Clone(got)
	}

	withdrawn := registry.Withdrawn{Kind: "taggers", Name: "new-tagger"}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, newTagger(1024), withdrawn)), http.StatusNoContent)
	b := taken()
	if len(b) != 1 || len(b[0].Files) != 0 {
		t.Fatalf("the worker got %+v, want the manifest once without files", b)
	}
	m, err := registry.Verify(pub, b[0].Signed)
	if err != nil || !m.IsWithdrawn("taggers", "new-tagger") {
		t.Errorf("the manifest passed on: %+v, %v", m, err)
	}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, newTagger(1024), withdrawn)), http.StatusNoContent)
	if n := len(taken()); n != 1 {
		t.Errorf("the same manifest went on again: %d", n)
	}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt.Add(time.Minute), nil)), http.StatusNoContent)
	if n := len(taken()); n != 2 {
		t.Errorf("a newer manifest did not go on: %d", n)
	}
}

func TestAWorkerThatMissedTheManifestGetsItOnceItAnswers(t *testing.T) {
	srv, tok := installServer(t, true)
	_, priv := useTestKey(t, srv)
	workers := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"}, tagger.WorkerDef{Name: "rented", OnDemand: true}, tagger.WorkerDef{Name: "away"})
	away := workers[2].Fake()
	away.Mu.Lock()
	away.Token = "another"
	away.Mu.Unlock()
	pool := tagger.CurrentPool()
	pool.Refresh(context.Background())
	counts := make([]func() int, len(workers))
	for i, w := range workers {
		f := w.Fake()
		var n int
		f.Mu.Lock()
		f.Registry = func([]byte) error { n++; return nil }
		f.Mu.Unlock()
		counts[i] = func() int {
			f.Mu.Lock()
			defer f.Mu.Unlock()
			return n
		}
	}
	got := func() string { return fmt.Sprint(counts[0](), counts[1](), counts[2]()) }

	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, nil, registry.Withdrawn{Kind: "taggers", Name: "gone"})), http.StatusNoContent)
	if g := got(); g != "1 0 0" {
		t.Fatalf("passes after the PUT: %s, want the online worker alone", g)
	}
	if err := pool.Wake(context.Background(), []string{"rented"}, nil); err != nil {
		t.Fatal(err)
	}
	away.Mu.Lock()
	away.Token = "tok"
	away.Mu.Unlock()
	pool.Refresh(context.Background())
	if g := got(); g != "1 1 1" {
		t.Errorf("passes once the two answered: %s, want the manifest once each", g)
	}
	pool.Refresh(context.Background())
	if err := pool.Wake(context.Background(), []string{"rented"}, nil); err != nil {
		t.Fatal(err)
	}
	if g := got(); g != "1 1 1" {
		t.Errorf("passes after another refresh and start: %s, want none again", g)
	}
}

func installWorkers(srv *Server) string {
	var out []string
	for _, w := range srv.installWorkers() {
		out = append(out, w.Name+" "+string(w.State))
	}
	return strings.Join(out, ", ")
}

func TestAWithdrawnTaggerReadsWithdrawnWhenItCannotRun(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "fresh"})
	w := taggertest.Use(t, map[string][]string{"fresh": {"red"}})
	f := w.Fake()
	f.Mu.Lock()
	f.Models[0].Ready, f.Models[0].Reason = false, "no labels"
	f.Mu.Unlock()
	w.Refresh()
	_, priv := useTestKey(t, srv)
	var b registry.Bundle
	if err := json.Unmarshal(signedBundle(t, priv, signedAt, nil, registry.Withdrawn{Kind: "taggers", Name: "fresh"}), &b); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.signed.Accept(b); err != nil {
		t.Fatal(err)
	}
	_, page := getBody(t, srv, "/settings")
	wantIn(t, page, "withdrawn by the registry")
}

func TestAStartTurnsOffWhatTheKeptManifestWithdraws(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	was := registryKey
	registryKey = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { registryKey = was })
	srv := newTestServerAt(t, false, func(c *config.Config) {
		c.Plugins = []plugins.PluginConfig{{Name: "simple-edit", Enabled: true}}
		c.Tagger.Taggers = []config.TaggerInstance{{Name: "fresh", Enabled: true}}
	}, func(dir string) string {
		plugin := filepath.Join(dir, "plugins", "simple-edit")
		mustMkdirAll(t, plugin, 0o755)
		mustWriteFile(t, filepath.Join(plugin, "plugin.toml"), []byte("command = \"./run.sh\"\n"), 0o644)
		mustWriteFile(t, filepath.Join(plugin, "run.sh"), []byte("#!/bin/sh\ncat > /dev/null\n"), 0o755)
		kept := signedBundle(t, priv, signedAt, nil, registry.Withdrawn{Kind: "plugins", Name: "simple-edit"}, registry.Withdrawn{Kind: "taggers", Name: "fresh"})
		mustWriteFile(t, filepath.Join(dir, "registry.json"), kept, 0o644)
		return filepath.Join(dir, "monbooru.toml")
	})
	defer srv.Peers.Stop("simple-edit")
	time.Sleep(100 * time.Millisecond)
	if state := srv.Peers.State("simple-edit"); state == "running" || state == "starting" {
		t.Errorf("a withdrawn plugin enabled by hand started: %s", state)
	}
	if p := srv.Conf.Current().FindPlugin("simple-edit"); p == nil || p.Enabled {
		t.Errorf("block = %+v, want enabled false", p)
	}
	if taggerEnabled(srv, "fresh") {
		t.Error("a withdrawn tagger enabled by hand stays enabled")
	}
}

func TestAWithdrawnSelfManagedPluginSaysSoOnItsRow(t *testing.T) {
	srv, _ := selfManaged(t, "upscale", upscaleManifest)
	_, priv := useTestKey(t, srv)
	row := func() string {
		_, after, _ := strings.Cut(mustGetBody(t, srv, "/settings"), `data-plugin="upscale"`)
		row, _, _ := strings.Cut(after, "cell-action")
		return row
	}
	wantNotIn(t, row(), "withdrawn")
	var b registry.Bundle
	if err := json.Unmarshal(signedBundle(t, priv, signedAt, nil, registry.Withdrawn{Kind: "plugins", Name: "upscale"}), &b); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.signed.Accept(b); err != nil {
		t.Fatal(err)
	}
	wantIn(t, row(), "Withdrawn by the registry.")
}

func TestAWithdrawalArrivesWithInstallsOff(t *testing.T) {
	srv, tok := installServer(t, false)
	_, priv := useTestKey(t, srv)
	installPluginFolder(t, srv, "simple-edit", "command = \"./run.sh\"\n", "cat > /dev/null\n")
	installPluginFolder(t, srv, "byhand", "command = \"./run.sh\"\n", "cat > /dev/null\n")
	sum := strings.Repeat("a", 64)
	if err := os.WriteFile(filepath.Join(srv.PluginsDir(), "simple-edit", plugins.InstalledList), []byte(plugins.ArchiveSum+sum+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	editConfig(srv, func(c *config.Config) { c.Plugins = []plugins.PluginConfig{{Name: "simple-edit", Enabled: true}} })
	srv.Peers.StartManaged(srv.EffectivePlugins())
	defer srv.Peers.Stop("simple-edit")
	waitForManaged(t, srv, "simple-edit", "running")
	if body := send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(); !strings.Contains(body, `"plugins":[{"name":"simple-edit","state":"running","sha256":"`+sum+`"}]`) {
		t.Errorf("installs off: %s", body)
	}

	entry := map[string]string{"plugins/simple-edit.json": "{}"}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, signedBundle(t, priv, signedAt, entry)), http.StatusForbidden)
	withdrawn := registry.Withdrawn{Kind: "plugins", Name: "simple-edit"}
	list := signedBundle(t, priv, signedAt, nil, withdrawn)
	for _, bearer := range []string{tok.handMade, tok.plugin} {
		mustCode(t, send(srv, "PUT", manifestPath, bearer, list), http.StatusForbidden)
	}
	mustCode(t, send(srv, "PUT", manifestPath, tok.monloader, list), http.StatusNoContent)
	waitForManaged(t, srv, "simple-edit", "stopped")
}
