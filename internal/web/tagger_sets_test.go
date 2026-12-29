package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/worker"
)

func TestTaggingAsksMonloaderForTheSetsRulesOnceAWhile(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"version":"v2.0.0"}`))
		case "/api/v1/rules/taggers":
			calls.Add(1)
			if fail.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"rules":[{"set":"a","tagger":"wd-swinv2","label":"monochrome","category":"medium"},{"set":"a","tagger":"joytag","label":"photo"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(stub.Close)
	srv := newTestServer(t)
	if got := srv.taggerSetRules("wd-swinv2"); got != nil {
		t.Errorf("unpaired: %+v, want none", got)
	}
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
	})
	got := srv.taggerSetRules("wd-swinv2")
	if len(got) != 1 || got[0].Set != "a" || got[0].Source != "monochrome" || got[0].Category != "medium" {
		t.Fatalf("wd-swinv2: %+v", got)
	}
	if got := srv.taggerSetRules("joytag"); len(got) != 1 || got[0].Category != "" {
		t.Errorf("joytag: %+v, want the drop", got)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("monloader asked %d times within the window, want once", n)
	}
	fail.Store(true)
	srv.tsets.at = time.Now().Add(-time.Hour)
	if got := srv.taggerSetRules("wd-swinv2"); len(got) != 1 {
		t.Errorf("a failed call dropped the last answer: %+v", got)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("asked %d times, want a second call once the window passed", n)
	}
}

func TestTheMappingsPanelAsksMonloaderFresh(t *testing.T) {
	var calls atomic.Int32
	var category atomic.Value
	category.Store("medium")
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"version":"v2.0.0"}`))
		case "/api/v1/rules/taggers":
			calls.Add(1)
			_, _ = w.Write([]byte(`{"rules":[{"set":"example","tagger":"wd-swinv2","label":"monochrome","category":"` + category.Load().(string) + `"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(stub.Close)
	srv, _ := newModelServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"monochrome"}})
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
	})
	if got := srv.taggerSetRules("wd-swinv2"); len(got) != 1 || got[0].Category != "medium" {
		t.Fatalf("first answer: %+v", got)
	}
	category.Store("meta")
	body := mustGetBody(t, srv, "/settings/tagger/wd-swinv2/labels?q=monochrome")
	wantIn(t, body, "meta")
	wantIn(t, body, "set example")
	if n := calls.Load(); n != 2 {
		t.Errorf("monloader asked %d times, want the panel to ask again within the window", n)
	}
	if got := srv.taggerSetRules("wd-swinv2"); len(got) != 1 || got[0].Category != "meta" {
		t.Errorf("a tag job after the panel reads %+v, want the panel's answer", got)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("monloader asked %d times, want the tag job to keep the cache", n)
	}
}

func TestASlowCallToMonloaderDoesNotHoldBackTheLastAnswer(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"version":"v2.0.0"}`))
		case "/api/v1/rules/taggers":
			if calls.Add(1) > 1 {
				<-release
			}
			_, _ = w.Write([]byte(`{"rules":[{"set":"a","tagger":"wd-swinv2","label":"monochrome","category":"medium"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(stub.Close)
	t.Cleanup(func() { close(release) })
	srv := newTestServer(t)
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
	})
	if got := srv.taggerSetRules("wd-swinv2"); len(got) != 1 {
		t.Fatalf("first answer: %+v", got)
	}
	go srv.taggerSets(true)
	for calls.Load() < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	got := srv.taggerSetRules("wd-swinv2")
	if d := time.Since(start); d > time.Second || len(got) != 1 {
		t.Errorf("a tag job read %+v after %s while a call was out, want the last answer at once", got, d)
	}
}

func TestTheLastSetRulesServeWhileMonloaderIsAwayAndAcrossARestart(t *testing.T) {
	var fail, older atomic.Bool
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/health":
			_, _ = w.Write([]byte(`{"version":"v2.0.0"}`))
		case r.URL.Path == "/api/v1/rules/taggers" && fail.Load():
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Path == "/api/v1/rules/taggers" && !older.Load():
			_, _ = w.Write([]byte(`{"rules":[{"set":"a","tagger":"wd-swinv2","label":"baozi","category":"general","name":"steamed_bun"}],"off":[{"tagger":"wd-swinv2","label":"jacket","group":"clothes"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(stub.Close)
	srv := newTestServer(t)
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
	})
	read := func() string {
		t.Helper()
		got := srv.taggerSetRules("wd-swinv2")
		if len(got) != 1 {
			return fmt.Sprint(len(got), " rules")
		}
		return fmt.Sprintf("%s kept=%v", got[0].Name, got[0].Kept)
	}
	restart := func() {
		srv.tsets.mu.Lock()
		srv.tsets.last, srv.tsets.at, srv.tsets.read, srv.tsets.away = loader.TaggerRules{}, time.Time{}, false, false
		srv.tsets.mu.Unlock()
	}

	if got := read(); got != "steamed_bun kept=false" {
		t.Fatalf("connected: %s", got)
	}
	editConfig(srv, func(c *config.Config) { c.Monloader.Paused = true })
	if got := read(); got != "steamed_bun kept=true" {
		t.Errorf("paused: %s, want the last answer, kept", got)
	}
	restart()
	if got := read(); got != "steamed_bun kept=true" {
		t.Errorf("paused, after a restart: %s, want the answer kept on disk", got)
	}
	editConfig(srv, func(c *config.Config) { c.Monloader.Paused = false })
	fail.Store(true)
	restart()
	if got := read(); got != "steamed_bun kept=true" {
		t.Errorf("a failed call after a restart: %s, want the answer kept on disk", got)
	}
	if off := srv.taggerRulesOff("wd-swinv2"); off["jacket"] != "clothes" {
		t.Errorf("a failed call after a restart: off = %v, want the rule still switched off", off)
	}
	if _, err := os.Stat(srv.taggerSetsFile()); err != nil {
		t.Errorf("a failed call: %v, want the kept file left in place", err)
	}
	fail.Store(false)
	older.Store(true)
	srv.tsets.at = time.Time{}
	if got := read(); got != "0 rules" {
		t.Errorf("an older monloader: %s, want none", got)
	}
	editConfig(srv, func(c *config.Config) { c.Monloader.Paused = true })
	restart()
	if got := read(); got != "0 rules" {
		t.Errorf("paused after an older monloader answered: %s, want none kept", got)
	}
	setTokens(srv, nil)
	older.Store(false)
	if got := read(); got != "0 rules" {
		t.Errorf("unpaired: %s, want none", got)
	}
}

func TestTheKeptSetRulesGoWithMonloadersPairing(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(stub.Close)
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.Monloader.APIURL = stub.URL })
	keep := func() {
		t.Helper()
		last := loader.TaggerRules{Rules: []loader.TaggerRule{{Set: "a", Tagger: "wd-swinv2", Label: "baozi", Category: "general", Name: "steamed_bun"}}, Off: []loader.TaggerOff{{Tagger: "wd-swinv2", Label: "jacket", Group: "clothes"}}}
		keepTaggerSets(srv.taggerSetsFile(), last)
		srv.tsets.mu.Lock()
		srv.tsets.last, srv.tsets.read = last, true
		srv.tsets.mu.Unlock()
	}
	gone := func(when string) {
		t.Helper()
		if _, err := os.Stat(srv.taggerSetsFile()); !os.IsNotExist(err) {
			t.Errorf("%s: the kept file is still there (%v)", when, err)
		}
		srv.tsets.mu.Lock()
		defer srv.tsets.mu.Unlock()
		if srv.tsets.last.Rules != nil || srv.tsets.last.Off != nil {
			t.Errorf("%s: %+v kept in memory", when, srv.tsets.last)
		}
	}
	pair := func() {
		t.Helper()
		_, out := pairOffer(t, srv, `{"app":"monloader","url":"`+stub.URL+`","requested_scopes":["read","write"],"peer_token":"sek"}`)
		pairApprove(srv, out["request_id"])
		pairStatus(t, srv, out["request_id"])
		if !srv.PairedWith(monloader.App) {
			t.Fatal("pairing did not complete")
		}
	}

	pair()
	keep()
	pair()
	gone("a re-pair")
	keep()
	srv.PluginPairRemove(httptest.NewRecorder(), pluginRemoveRequest(monloader.App))
	gone("an unpairing")
}

func TestAGroupSwitchedOffInMonloaderLeavesYourRuleOut(t *testing.T) {
	var answer atomic.Value
	const set = `{"rules":[{"set":"a","tagger":"wd-swinv2","label":"jacket","category":"meta"}]`
	answer.Store(set + `,"off":[{"tagger":"wd-swinv2","label":"jacket","group":"clothes"}]}`)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"version":"v2.0.0"}`))
		case "/api/v1/rules/taggers":
			_, _ = w.Write([]byte(answer.Load().(string)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(stub.Close)
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true, ConfidenceThreshold: 0.35})
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"jacket", "solo"}})
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
	})
	if err := tagger.SaveDispatchOverlay(srv.dataPath(), "wd-swinv2", []worker.Mapping{{Source: "jacket", Category: "general", Name: "coat"}, {Source: "solo", Category: "meta"}}); err != nil {
		t.Fatal(err)
	}
	panel := func(query string) string { return mustGetBody(t, srv, "/settings/tagger/wd-swinv2/labels?"+query) }
	const says = "yours is off: group clothes, in monloader"

	body := panel("q=jacket")
	wantIn(t, body, says)
	wantIn(t, body, "meta:jacket")
	wantIn(t, body, ">set a<")
	wantIn(t, body, "tc-reset")
	wantNotIn(t, panel("q=solo"), "yours is off")
	wantIn(t, panel("filter=customized"), says)
	tag := mustTag(t, srv.Active().TagSvc, "jacket", categoryIDByName(t, srv, "meta"))
	wantIn(t, do(srv, "GET", fmt.Sprintf("/tags/%d/rules", tag.ID), hxRules).Body.String(), ">yours off<")

	editConfig(srv, func(c *config.Config) { c.Monloader.Paused = true })
	srv.tsets.mu.Lock()
	srv.tsets.last, srv.tsets.read = loader.TaggerRules{}, false
	srv.tsets.mu.Unlock()
	wantIn(t, panel("q=jacket"), says)
	editConfig(srv, func(c *config.Config) { c.Monloader.Paused = false })

	answer.Store(set + `}`)
	body = panel("q=jacket")
	wantNotIn(t, body, "yours is off")
	wantIn(t, body, "general:coat")
}

func TestPagesAskTheirPeerOutsideTheGalleryLock(t *testing.T) {
	entered, release := make(chan struct{}, 8), make(chan struct{})
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"version":"v1.9.0"}`))
		case "/api/v1/rules/taggers":
			entered <- struct{}{}
			<-release
			_, _ = w.Write([]byte(`{"rules":[]}`))
		case "/api/v1/rules":
			_, _ = w.Write([]byte(`{"results":[{"tag":"monochrome","category":"general","sites":[{"site":"danbooru","rule_set":"example"}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(stub.Close)
	srv, _ := newModelServer(t)
	fake := taggertest.Use(t, map[string][]string{"wd-swinv2": {"monochrome"}})
	pairPeer(srv, "monloader")
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL = stub.URL
		c.Monloader.APIToken = "tok"
	})
	srv.ml.Cache.Expire()
	srv.monloaderStatusHandler(httptest.NewRecorder(), httptest.NewRequest("GET", "/internal/monloader-status", nil))
	cx := srv.Active()
	tag := mustTag(t, cx.TagSvc, "monochrome", cx.GeneralCategoryID)

	ask := func(path string, waiting func(), answer func()) {
		t.Helper()
		done := make(chan int)
		go func() { done <- do(srv, "GET", path, hxRules).Code }()
		waiting()
		if srv.Set.TryLock() {
			srv.Set.Unlock()
		} else {
			t.Errorf("%s holds the gallery lock while a peer answers", path)
		}
		answer()
		if code := <-done; code != http.StatusOK {
			t.Errorf("%s = %d", path, code)
		}
	}
	for _, path := range []string{"/settings", "/settings/tagger/wd-swinv2/labels", fmt.Sprintf("/tags/%d/rules", tag.ID)} {
		srv.tsets.mu.Lock()
		srv.tsets.at = time.Time{}
		srv.tsets.mu.Unlock()
		ask(path, func() {
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s never asked monloader", path)
			}
		}, func() { release <- struct{}{} })
	}
	fake.Fake().Mu.Lock()
	ask("/settings", func() { time.Sleep(300 * time.Millisecond) }, fake.Fake().Mu.Unlock)
}
