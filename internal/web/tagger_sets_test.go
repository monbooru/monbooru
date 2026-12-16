package web

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/tagger/taggertest"
)

func TestTaggingAsksMonloaderForTheSetsRulesOnceAWhile(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"version":"v1.16.0"}`))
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
			_, _ = w.Write([]byte(`{"version":"v1.16.0"}`))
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
			_, _ = w.Write([]byte(`{"version":"v1.16.0"}`))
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
