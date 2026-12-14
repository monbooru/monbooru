package web

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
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
