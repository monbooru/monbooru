package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire/worker"
	"github.com/monbooru/monwire/worker/workertest"
)

func deleteLineOf(t *testing.T, srv *Server, name, on string) deleteLine {
	t.Helper()
	enabled := srv.taggerEnabled()[name]
	for _, l := range srv.deleteLines(name, enabled) {
		if l.Worker == on {
			return l
		}
	}
	t.Fatalf("no line for %s in %s's dialog", on, name)
	return deleteLine{}
}

func writable(t *testing.T, ws ...*taggertest.Worker) {
	t.Helper()
	for _, w := range ws {
		f := w.Fake()
		f.Mu.Lock()
		f.Info.ModelsWritable = true
		f.Mu.Unlock()
	}
	tagger.CurrentPool().Refresh(t.Context())
}

func TestTaggerDeleteOnAWorkerKeepsTheEntryWhileAnotherHoldsIt(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true})
	ws := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"}, tagger.WorkerDef{Name: "box"})
	writable(t, ws...)
	if l := deleteLineOf(t, srv, "wd-swinv2", "NAS"); l.Reason != "" {
		t.Fatalf("NAS reads %q with box holding a copy too", l.Reason)
	}

	w := postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {"NAS"}})
	wantIn(t, w.Body.String(), "Tagger wd-swinv2 deleted from NAS.")
	if d := ws[0].Fake().Deletes; len(d) != 1 {
		t.Errorf("NAS deletes = %v", d)
	}
	if got := srv.Conf.Current().Tagger.Taggers; len(got) != 1 || !got[0].Enabled {
		t.Errorf("taggers = %v, want wd-swinv2 kept on", got)
	}
	if l := deleteLineOf(t, srv, "wd-swinv2", "box"); l.Reason != "" || !l.Last {
		t.Errorf("box, now the last copy, reads %+v", l)
	}
	w = postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {"box"}})
	wantIn(t, w.Body.String(), "Tagger wd-swinv2 deleted from box and turned off.")
	if got := srv.Conf.Current().Tagger.Taggers; len(got) != 0 {
		t.Errorf("taggers = %v, want the entry gone with the last copy", got)
	}
}

func TestTaggerDeleteOfTheLastWorkingCopyTurnsTheTaggerOff(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true, ConfidenceThreshold: 0.5})
	ws := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"}, tagger.WorkerDef{Name: "box"})
	writable(t, ws...)
	tagger.CurrentPool().SetFailing("box", "wd-swinv2", "tagged nothing")
	if l := deleteLineOf(t, srv, "wd-swinv2", "NAS"); l.Reason != "" || !l.Last {
		t.Fatalf("NAS, the last working copy, reads %+v", l)
	}
	body := mustGetBody(t, srv, "/settings")
	wantIn(t, body, "No other worker has a working copy, so wd-swinv2 is turned off.")

	held, err := srv.Jobs.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	w := postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {"NAS"}})
	held.Release()
	wantIn(t, w.Body.String(), "A job is running")
	if len(ws[0].Fake().Deletes) != 0 || !srv.taggerEnabled()["wd-swinv2"] {
		t.Fatal("a delete under a running job went through")
	}

	w = postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {"NAS"}})
	wantIn(t, w.Body.String(), "Tagger wd-swinv2 deleted from NAS and turned off.")
	got := srv.Conf.Current().Tagger.Taggers
	if len(got) != 1 || got[0].Enabled || got[0].ConfidenceThreshold != 0.5 {
		t.Errorf("taggers = %+v, want wd-swinv2 kept, turned off, while box holds a copy", got)
	}
}

func TestTaggerDeleteLinesSayWhyAWorkerCannot(t *testing.T) {
	srv, _ := newModelServer(t)
	ws := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"}, tagger.WorkerDef{Name: "box"})
	writable(t, ws[0])
	if l := deleteLineOf(t, srv, "wd-swinv2", "box"); l.Reason != "read-only" {
		t.Errorf("a worker whose models folder is read-only reads %q", l.Reason)
	}
	w := postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {"nope"}})
	wantIn(t, w.Body.String(), "No worker nope.")

	p := tagger.CurrentPool()
	defs := []tagger.WorkerDef{}
	for _, v := range p.Workers() {
		defs = append(defs, tagger.WorkerDef{Name: v.Name, URL: v.URL, Token: "tok", Paused: v.Name == "NAS"})
	}
	p.Set(defs)
	if l := deleteLineOf(t, srv, "wd-swinv2", "NAS"); l.Reason != "paused" {
		t.Errorf("a paused worker reads %q", l.Reason)
	}
	w = postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {"NAS"}})
	wantIn(t, w.Body.String(), "NAS is paused")
	if len(ws[0].Fake().Deletes) != 0 {
		t.Error("a paused worker was asked to delete")
	}
}

func TestTaggerDeleteOnAnOldWorkerSaysItNeedsANewerOne(t *testing.T) {
	srv, _ := newModelServer(t)
	f := &workertest.Fake{Token: "tok", Info: worker.Info{Name: "old", Version: "v1.0.4", ModelsWritable: true},
		Models: []worker.Model{{Name: "wd-swinv2", Kind: worker.KindTagger, Digest: "d", Ready: true, Input: worker.Input{Size: 8}}},
		Labels: map[string]worker.Labels{"wd-swinv2": {Model: "wd-swinv2", Labels: []worker.Label{{Name: "smile"}}}}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			http.NotFound(w, r)
			return
		}
		f.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	p := tagger.NewPool("")
	p.Set([]tagger.WorkerDef{{Name: "old", URL: ts.URL, Token: "tok"}})
	p.Refresh(t.Context())
	tagger.SetPool(p)
	t.Cleanup(func() { tagger.SetPool(tagger.NewPool("")) })

	if l := deleteLineOf(t, srv, "wd-swinv2", "old"); l.Reason != "" {
		t.Fatalf("before any answer the line reads %q", l.Reason)
	}
	w := postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {"old"}})
	wantIn(t, w.Body.String(), "old needs monworker v1.1.0 to delete a model.")
	if l := deleteLineOf(t, srv, "wd-swinv2", "old"); l.Reason != "needs monworker v1.1.0" {
		t.Errorf("after a 404 the line reads %q", l.Reason)
	}
}

func TestTaggerDeleteOnThisMachineWorksWithTheLocalWorkerOff(t *testing.T) {
	srv, modelPath := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2"})
	dir := installTagger(t, modelPath, "wd-swinv2")
	lines := srv.deleteLines("wd-swinv2", false)
	if !slices.ContainsFunc(lines, func(l deleteLine) bool { return l.Worker == tagger.LocalWorker && l.Local && l.Reason == "" }) {
		t.Fatalf("lines = %+v, want this machine's folder offered", lines)
	}
	w := postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {tagger.LocalWorker}})
	wantIn(t, w.Body.String(), "Tagger wd-swinv2 deleted from local.")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder survived: %v", err)
	}
}

func TestTheSettingsPageOffersDeleteOnAnEnabledTagger(t *testing.T) {
	srv, modelPath := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true})
	installTagger(t, modelPath, "wd-swinv2")
	body := mustGetBody(t, srv, "/settings")
	if !strings.Contains(body, `id="model-delete-wd-swinv2"`) || !strings.Contains(body, "No other worker holds wd-swinv2, so its thresholds and galleries go with it.") {
		t.Errorf("the page has no Delete dialog for the enabled tagger, or its only copy's confirm does not say its entry goes")
	}
}

func TestTaggerDeleteLinesForAnOfflineAndAnOnDemandWorker(t *testing.T) {
	srv, _ := newModelServer(t)
	ws := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"})
	writable(t, ws...)
	url0 := tagger.CurrentPool().Workers()[0].URL
	dir := t.TempDir()
	seen := tagger.NewPool(dir)
	seen.Set([]tagger.WorkerDef{{Name: "NAS", URL: url0, Token: "tok"}, {Name: "rented", URL: url0, Token: "tok"}})
	seen.Refresh(t.Context())
	var p *tagger.Pool
	for range 100 {
		p = tagger.NewPool(dir)
		p.Set([]tagger.WorkerDef{{Name: "NAS", URL: "http://127.0.0.1:1", Token: "tok"}, {Name: "rented", URL: url0, Token: "tok", OnDemand: true}})
		if !slices.ContainsFunc(p.Workers(), func(v tagger.WorkerView) bool { return len(v.Models) == 0 }) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.Refresh(t.Context())
	tagger.SetPool(p)
	if l := deleteLineOf(t, srv, "wd-swinv2", "NAS"); l.Reason != "offline" {
		t.Errorf("a worker that does not answer reads %q", l.Reason)
	}
	if l := deleteLineOf(t, srv, "wd-swinv2", "rented"); l.Reason != "" || !l.Asleep || !l.OnDemand {
		t.Errorf("an on-demand worker not started reads %+v, want Delete asking to start it", l)
	}
	w := postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{"worker": {"NAS"}})
	wantIn(t, w.Body.String(), "NAS does not answer")
}

func TestAnAsleepWorkerLastSeenOldStillOffersDelete(t *testing.T) {
	srv, _ := newModelServer(t)
	f := &workertest.Fake{Token: "tok", Info: worker.Info{Name: "rented", Version: "v1.0.4", ModelsWritable: true},
		Models:  []worker.Model{{Name: "wd-swinv2", Kind: worker.KindTagger, Digest: "d", Ready: true, Input: worker.Input{Size: 8}}},
		Labels:  map[string]worker.Labels{"wd-swinv2": {Model: "wd-swinv2", Labels: []worker.Label{{Name: "smile"}}}},
		Catalog: []worker.CatalogEntry{{Name: "wd-swinv2", Files: []worker.CatalogFile{{URL: "https://example.invalid/m.onnx", Filename: "model.onnx"}}}}}
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	dir := t.TempDir()
	seen := tagger.NewPool(dir)
	seen.Set([]tagger.WorkerDef{{Name: "rented", URL: ts.URL, Token: "tok"}})
	seen.Refresh(t.Context())
	tagger.SetPool(seen)
	t.Cleanup(func() { tagger.SetPool(tagger.NewPool("")) })
	if l := deleteLineOf(t, srv, "wd-swinv2", "rented"); l.Reason != "needs monworker v1.1.0" {
		t.Fatalf("up, the old worker reads %q", l.Reason)
	}
	var p *tagger.Pool
	for range 100 {
		p = tagger.NewPool(dir)
		p.Set([]tagger.WorkerDef{{Name: "rented", URL: ts.URL, Token: "tok", OnDemand: true}})
		if len(p.WorkerCatalog("rented")) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	tagger.SetPool(p)
	if l := deleteLineOf(t, srv, "wd-swinv2", "rented"); l.Reason != "" || !l.Asleep {
		t.Errorf("asleep, the worker last seen old reads %+v, want Delete asking to start it", l)
	}
}

func TestTaggerDeleteOfTheOnlyCopySaysTheEntryGoes(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true})
	ws := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"})
	writable(t, ws...)
	body := mustGetBody(t, srv, "/settings")
	wantIn(t, body, "No other worker holds wd-swinv2, so its thresholds and galleries go with it.")
	wantNotIn(t, body, "so wd-swinv2 is turned off")
}
