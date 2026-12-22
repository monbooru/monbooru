package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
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
	srv.cfg.Monloader.APIURL = stub.URL
	srv.cfg.Monloader.APIToken = "tok"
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
	srv.cfg.Monloader.APIURL = stub.URL
	srv.cfg.Monloader.APIToken = "tok"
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
	srv.cfg.Monloader.APIURL = stub.URL
	srv.cfg.Monloader.APIToken = "tok"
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
			_, _ = w.Write([]byte(`{"version":"v1.16.0"}`))
		case r.URL.Path == "/api/v1/rules/taggers" && fail.Load():
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Path == "/api/v1/rules/taggers" && !older.Load():
			_, _ = w.Write([]byte(`{"rules":[{"set":"a","tagger":"wd-swinv2","label":"baozi","category":"general","name":"steamed_bun"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(stub.Close)
	srv := newTestServer(t)
	pairPeer(srv, "monloader")
	srv.cfg.Monloader.APIURL = stub.URL
	srv.cfg.Monloader.APIToken = "tok"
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
		srv.tsets.rules, srv.tsets.at, srv.tsets.read, srv.tsets.away = nil, time.Time{}, false, false
		srv.tsets.mu.Unlock()
	}

	if got := read(); got != "steamed_bun kept=false" {
		t.Fatalf("connected: %s", got)
	}
	srv.cfg.Monloader.Paused = true
	if got := read(); got != "steamed_bun kept=true" {
		t.Errorf("paused: %s, want the last answer, kept", got)
	}
	restart()
	if got := read(); got != "steamed_bun kept=true" {
		t.Errorf("paused, after a restart: %s, want the answer kept on disk", got)
	}
	srv.cfg.Monloader.Paused = false
	fail.Store(true)
	restart()
	if got := read(); got != "steamed_bun kept=true" {
		t.Errorf("a failed call after a restart: %s, want the answer kept on disk", got)
	}
	fail.Store(false)
	older.Store(true)
	srv.tsets.at = time.Time{}
	if got := read(); got != "0 rules" {
		t.Errorf("an older monloader: %s, want none", got)
	}
	srv.cfg.Monloader.Paused = true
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
	srv.cfg.Monloader.APIURL = stub.URL
	keep := func() {
		t.Helper()
		rules := []contract.TaggerRule{{Set: "a", Tagger: "wd-swinv2", Label: "baozi", Category: "general", Name: "steamed_bun"}}
		keepTaggerSets(srv.taggerSetsFile(), rules)
		srv.tsets.mu.Lock()
		srv.tsets.rules, srv.tsets.read = rules, true
		srv.tsets.mu.Unlock()
	}
	gone := func(when string) {
		t.Helper()
		if _, err := os.Stat(srv.taggerSetsFile()); !os.IsNotExist(err) {
			t.Errorf("%s: the kept file is still there (%v)", when, err)
		}
		srv.tsets.mu.Lock()
		defer srv.tsets.mu.Unlock()
		if srv.tsets.rules != nil {
			t.Errorf("%s: %d rules kept in memory", when, len(srv.tsets.rules))
		}
	}
	pair := func() {
		t.Helper()
		_, out := pairOffer(t, srv, `{"app":"monloader","url":"`+stub.URL+`","requested_scopes":["read","write"],"peer_token":"sek"}`)
		pairApprove(srv, out["request_id"])
		pairStatus(t, srv, out["request_id"])
		if !srv.pairedWith(monloader.App) {
			t.Fatal("pairing did not complete")
		}
	}

	pair()
	keep()
	pair()
	gone("a re-pair")
	keep()
	srv.pluginPairRemove(httptest.NewRecorder(), pluginRemoveRequest(monloader.App))
	gone("an unpairing")
}
