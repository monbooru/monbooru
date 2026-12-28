package web

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire/worker"
	"github.com/monbooru/monwire/worker/workertest"
)

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func sumOf(r io.Reader, n int64) string {
	h := sha256.New()
	_, _ = io.CopyN(h, r, n)
	return hex.EncodeToString(h.Sum(nil))
}

func installPool(t *testing.T, size int64) (*Server, installTokens, *workertest.Fake) {
	t.Helper()
	srv, tok := installServer(t, true)
	w := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"})[0]
	f := w.Fake()
	f.Mu.Lock()
	f.Catalog = []worker.CatalogEntry{{Name: "wd-swinv2", Files: []worker.CatalogFile{{Filename: "model.onnx", Size: size, SHA256: sumOf(zeros{}, size)}}}}
	f.Mu.Unlock()
	w.Refresh()
	return srv, tok, f
}

func put(srv *Server, path, bearer string, body io.Reader, size int64) *httptest.ResponseRecorder {
	req := httptest.NewRequest("PUT", path, body)
	req.ContentLength = size
	req.Header.Set("Authorization", bearer)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

const modelPath = "/api/v1/install/workers/NAS/models/wd-swinv2"

func TestAModelFileIsCheckedHereThenPassedOn(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	for path, want := range map[string]int{
		"/api/v1/install/workers/local/models/wd-swinv2/files/model.onnx":  http.StatusNotFound,
		"/api/v1/install/workers/NAS/models/joytag/files/model.onnx":       http.StatusNotFound,
		modelPath + "/files/tags.csv":                                      http.StatusNotFound,
		modelPath + "/files/..%2Fx":                                        http.StatusNotFound,
		"/api/v1/install/workers/..%2Fx/models/wd-swinv2/files/model.onnx": http.StatusNotFound,
	} {
		if w := put(srv, path, tok.monloader, io.LimitReader(zeros{}, 1024), 1024); w.Code != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), -1); w.Code != http.StatusLengthRequired {
		t.Errorf("no length: %d", w.Code)
	}
	if len(f.Puts) != 0 {
		t.Fatalf("the worker was called: %v", f.Puts)
	}
	if w := put(srv, modelPath+"/files/model.onnx", tok.monloader, bytes.NewReader(bytes.Repeat([]byte{1}, 1024)), 1024); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "bad_hash") {
		t.Errorf("a wrong hash: %d %s", w.Code, w.Body.String())
	}
	free := int64(10)
	f.Mu.Lock()
	f.Info.FreeBytes = &free
	f.Mu.Unlock()
	if w := put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024); w.Code != http.StatusInsufficientStorage {
		t.Errorf("no space: %d %s", w.Code, w.Body.String())
	}
	f.Mu.Lock()
	f.Info.FreeBytes = nil
	f.Mu.Unlock()
	if w := put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024); w.Code != http.StatusNoContent {
		t.Fatalf("a good file: %d %s", w.Code, w.Body.String())
	}
	if len(f.Puts) != 1 || f.Puts[0] != "wd-swinv2/model.onnx" {
		t.Errorf("puts = %v", f.Puts)
	}
}

func TestOnlyACheckThatPassesClearsTheFailingMark(t *testing.T) {
	srv, tok, _ := installPool(t, 1024)
	tagger.CurrentPool().SetFailing("NAS", "wd-swinv2", "x")
	if w := put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024); w.Code != http.StatusNoContent {
		t.Fatalf("a good file: %d %s", w.Code, w.Body.String())
	}
	if tagger.CurrentPool().Failing("NAS", "wd-swinv2") == "" {
		t.Error("a file kept cleared the failing mark before the check")
	}
	mustCode(t, send(srv, "POST", modelPath+"/check", tok.monloader, nil), http.StatusOK)
	if why := tagger.CurrentPool().Failing("NAS", "wd-swinv2"); why != "" {
		t.Errorf("a check that passes left the mark %q", why)
	}
}

type stall struct{ first bool }

func (s *stall) Read(p []byte) (int, error) {
	if !s.first {
		s.first = true
		clear(p[:10])
		return 10, nil
	}
	time.Sleep(time.Second)
	return 0, io.EOF
}

func TestASendThatStopsMovingEnds(t *testing.T) {
	srv, tok, _ := installPool(t, 1024)
	old := installIdle
	installIdle = 100 * time.Millisecond
	t.Cleanup(func() { installIdle = old })
	if w := put(srv, modelPath+"/files/model.onnx", tok.monloader, &stall{}, 1024); w.Code != http.StatusRequestTimeout {
		t.Errorf("a stalled send: %d %s", w.Code, w.Body.String())
	}
}

func TestAWorkerSlowToKeepTheLastByteIsWaitedFor(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	old := installIdle
	installIdle = 100 * time.Millisecond
	t.Cleanup(func() { installIdle = old })

	f.Mu.Lock()
	done := make(chan *httptest.ResponseRecorder)
	go func() {
		done <- put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024)
	}()
	time.Sleep(5 * installIdle)
	f.Mu.Unlock()
	if w := <-done; w.Code != http.StatusNoContent {
		t.Errorf("a slow write after the last byte: %d %s", w.Code, w.Body.String())
	}
}

func TestAPausedOrAsleepWorkerIsAnswered(t *testing.T) {
	srv, tok, _ := installPool(t, 1024)
	srv.cfgMu.Lock()
	srv.cfg.Workers = append(srv.cfg.Workers, config.WorkerConfig{Name: "NAS"})
	srv.cfgMu.Unlock()
	p := tagger.CurrentPool()
	views := p.Workers()
	def := tagger.WorkerDef{Name: "NAS", URL: views[0].URL, Token: "tok", Paused: true}
	p.Set([]tagger.WorkerDef{def})
	if w := put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "worker_paused") {
		t.Errorf("paused: %d %s", w.Code, w.Body.String())
	}
	old := installWake
	installWake = 200 * time.Millisecond
	t.Cleanup(func() { installWake = old })
	dir := t.TempDir()
	seen := tagger.NewPool(dir)
	seen.Set([]tagger.WorkerDef{{Name: "NAS", URL: views[0].URL, Token: "tok"}})
	seen.Refresh(t.Context())
	for i := 0; i < 100; i++ {
		p = tagger.NewPool(dir)
		p.Set([]tagger.WorkerDef{{Name: "NAS", URL: "http://127.0.0.1:1", Token: "tok", OnDemand: true}})
		if len(p.WorkerCatalog("NAS")) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	tagger.SetPool(p)
	if v := p.Workers()[0]; installWorkerState(v) != "asleep" || len(p.WorkerCatalog("NAS")) == 0 {
		t.Fatalf("the worker reads %s with %d catalog entries", installWorkerState(v), len(p.WorkerCatalog("NAS")))
	}
	if w := put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024); w.Code != http.StatusGatewayTimeout {
		t.Errorf("asleep: %d %s", w.Code, w.Body.String())
	}
}

func TestACheckMarksAFailingCopy(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	w := send(srv, "POST", modelPath+"/check", tok.monloader, nil)
	mustCode(t, w, http.StatusOK)
	if strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatalf("check: %s", w.Body.String())
	}
	f.Mu.Lock()
	f.Models[0].Ready, f.Models[0].Reason = false, "the model does not load"
	f.Mu.Unlock()
	w = send(srv, "POST", modelPath+"/check", tok.monloader, nil)
	var ans struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &ans)
	if ans.OK || ans.Reason == "" || tagger.CurrentPool().Failing("NAS", "wd-swinv2") == "" {
		t.Errorf("a failing check: %s", w.Body.String())
	}
	f.Mu.Lock()
	f.Models[0].Ready, f.Models[0].Reason = true, ""
	f.Mu.Unlock()
	tagger.CurrentPool().Refresh(t.Context())
	for _, jw := range tagger.CurrentPool().JobWorkers() {
		for _, h := range jw.Holds {
			if h == "wd-swinv2" {
				t.Error("a failing copy is offered for a tag job")
			}
		}
	}
}

func TestRemovingTheLastEnabledCopyTurnsTheTaggerOff(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	srv.cfgMu.Lock()
	srv.cfg.Tagger.Taggers = []config.TaggerInstance{{Name: "wd-swinv2", Enabled: true}}
	srv.cfgMu.Unlock()
	res, err := srv.Jobs.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	if w := send(srv, "POST", modelPath+"/remove", tok.monloader, nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "job_running") {
		t.Errorf("under a job: %d %s", w.Code, w.Body.String())
	}
	res.Release()
	if len(f.Deletes) != 0 {
		t.Fatalf("removed under a job: %v", f.Deletes)
	}
	mustCode(t, send(srv, "POST", modelPath+"/remove", tok.monloader, nil), http.StatusNoContent)
	if len(f.Deletes) != 1 || len(srv.cfgSnapshot().Tagger.Taggers) != 0 {
		t.Errorf("deletes %v, taggers %v", f.Deletes, srv.cfgSnapshot().Tagger.Taggers)
	}
}

func TestRemovingTheLastWorkingCopyKeepsTheTaggerOffWhileABrokenOneStays(t *testing.T) {
	srv, tok := installServer(t, true)
	ws := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"}, tagger.WorkerDef{Name: "box"})
	ws[0].Refresh()
	tagger.CurrentPool().SetFailing("box", "wd-swinv2", "the model does not load")
	srv.cfgMu.Lock()
	srv.cfg.Tagger.Taggers = []config.TaggerInstance{{Name: "wd-swinv2", Enabled: true}}
	srv.cfgMu.Unlock()
	mustCode(t, send(srv, "POST", modelPath+"/remove", tok.monloader, nil), http.StatusNoContent)
	if got := srv.cfgSnapshot().Tagger.Taggers; len(got) != 1 || got[0].Enabled {
		t.Errorf("taggers %v, want wd-swinv2 kept and off", got)
	}
}

func rss(t *testing.T) int64 {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		t.Skip("no /proc/self/statm")
	}
	pages, _ := strconv.ParseInt(strings.Fields(string(data))[1], 10, 64)
	return pages * int64(os.Getpagesize())
}

func TestTwoGiBGoThroughWithoutBeingHeld(t *testing.T) {
	if testing.Short() {
		t.Skip("sends 2 GiB")
	}
	const size = 2 << 30
	srv, tok, f := installPool(t, size)
	before := rss(t)
	var peak atomic.Int64
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
				if r := rss(t); r > peak.Load() {
					peak.Store(r)
				}
			}
		}
	}()
	w := put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, size), size)
	close(done)
	mustCode(t, w, http.StatusNoContent)
	if grew := peak.Load() - before; grew > 64<<20 {
		t.Errorf("resident memory grew %d MiB", grew>>20)
	}
	if len(f.Puts) != 1 {
		t.Errorf("puts = %v", f.Puts)
	}
}

func TestAStalledCallerOverTheNetworkGetsItsTimeout(t *testing.T) {
	srv, tok, _ := installPool(t, 1024)
	old := installIdle
	installIdle = 200 * time.Millisecond
	t.Cleanup(func() { installIdle = old })
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "PUT %s/files/model.onnx HTTP/1.1\r\nHost: %s\r\nAuthorization: %s\r\nContent-Length: 1024\r\n\r\n%s",
		modelPath, ts.Listener.Addr(), tok.monloader, strings.Repeat("\x00", 100))
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer to a stalled send: %v", err)
	}
	if res.StatusCode != http.StatusRequestTimeout {
		body, _ := io.ReadAll(res.Body)
		t.Errorf("a stalled send: %d %s", res.StatusCode, body)
	}
}

func TestTheLastFileLeavesTheModelReadingNotPartial(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	f.Mu.Lock()
	f.Models[0].Ready, f.Models[0].Reason = false, "model.onnx missing"
	f.Catalog[0].Command = "curl ..."
	f.Mu.Unlock()
	tagger.CurrentPool().Refresh(t.Context())
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `"models":[{"name":"wd-swinv2","state":"partial","enabled":false}]`)
	f.Mu.Lock()
	f.Models[0].Reason = "reading the weights"
	f.Catalog[0].Command = ""
	f.Mu.Unlock()
	mustCode(t, put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024), http.StatusNoContent)
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `"models":[{"name":"wd-swinv2","state":"installed","reason":"reading the weights","enabled":false}]`)
}

func TestAnOnDemandWorkerReadOnceIsWokenForTheInstall(t *testing.T) {
	srv, tok, f := installPool(t, 1024)
	p := tagger.CurrentPool()
	p.Set([]tagger.WorkerDef{{Name: "NAS", URL: p.Workers()[0].URL, Token: "tok", OnDemand: true}})
	if err := p.Wake(t.Context(), []string{"NAS"}, nil); err != nil {
		t.Fatal(err)
	}
	wantIn(t, send(srv, "GET", "/api/v1/install", tok.monloader, nil).Body.String(), `"name":"NAS","state":"asleep"`)
	mustCode(t, put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024), http.StatusNoContent)
	f.Mu.Lock()
	defer f.Mu.Unlock()
	if len(f.Puts) != 1 {
		t.Errorf("puts = %v", f.Puts)
	}
}

func TestAWorkerThatStopsAnsweringIsNamedNotQuoted(t *testing.T) {
	srv, tok, _ := installPool(t, 1024)
	p := tagger.CurrentPool()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	defer ln.Close()
	p.Set([]tagger.WorkerDef{{Name: "NAS", URL: "http://" + ln.Addr().String(), Token: "tok"}})
	w := put(srv, modelPath+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 1024), 1024)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "NAS stopped answering") || strings.Contains(w.Body.String(), ln.Addr().String()) {
		t.Errorf("a worker gone mid-send: %d %s", w.Code, w.Body.String())
	}
}

func TestACheckLeftMidwayMarksNothing(t *testing.T) {
	srv, tok, _ := installPool(t, 1024)
	w := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"})[0]
	w.AddUpscaler(x4, 4)
	w.Hold(true)
	blocked := w.Block()
	for model, checking := range map[string]func() bool{
		"wd-swinv2": func() bool {
			select {
			case <-blocked:
				return true
			default:
				return false
			}
		},
		x4: func() bool { return len(w.Upscales()) == 1 },
	} {
		ctx, leave := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			req := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/install/workers/NAS/models/"+model+"/check", nil)
			req.Header.Set("Authorization", tok.monloader)
			srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
		}()
		for end := time.Now().Add(5 * time.Second); !checking(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: the check did not start", model)
			}
		}
		leave()
		<-done
		if why := tagger.CurrentPool().Failing("NAS", model); why != "" {
			t.Errorf("%s reads %q once the check was left", model, why)
		}
	}
}

func TestACheckThatPassedCountsOnceItsCallerLeft(t *testing.T) {
	srv, tok, _ := installPool(t, 1024)
	taggertest.UsePool(t, nil, tagger.WorkerDef{Name: "NAS"})[0].AddUpscaler(x4, 4)
	tagger.CurrentPool().SetFailing("NAS", x4, "an older failure")
	ctx, leave := context.WithCancel(t.Context())
	through(t, "NAS", func(next http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				leave()
			}
			next.ServeHTTP(w, r)
		}
	})
	req := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/install/workers/NAS/models/"+x4+"/check", nil)
	req.Header.Set("Authorization", tok.monloader)
	srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
	if why := tagger.CurrentPool().Failing("NAS", x4); ctx.Err() == nil || why != "" {
		t.Errorf("left %v, the copy reads %q", ctx.Err(), why)
	}
}

func TestACheckTheWorkerLeavesNamesItNotItsAddress(t *testing.T) {
	srv, tok, _ := installPool(t, 1024)
	w := taggertest.UsePool(t, map[string][]string{"wd-swinv2": {"smile"}}, tagger.WorkerDef{Name: "NAS"})[0]
	w.AddUpscaler(x4, 4)
	w.Cut()
	at := strings.TrimPrefix(tagger.CurrentPool().Workers()[0].URL, "http://")
	for _, model := range []string{"wd-swinv2", x4} {
		body := send(srv, "POST", "/api/v1/install/workers/NAS/models/"+model+"/check", tok.monloader, nil).Body.String()
		why := tagger.CurrentPool().Failing("NAS", model)
		if !strings.Contains(body, "NAS stopped answering") || why != "NAS stopped answering" || strings.Contains(body+why, at) {
			t.Errorf("%s: %s, marked %q", model, body, why)
		}
	}
}

func TestAnOldWorkerNeedsANewerOneToTakeOrRemoveAModel(t *testing.T) {
	srv, tok := installServer(t, true)
	f := &workertest.Fake{Token: "tok", Info: worker.Info{Name: "old", Version: "v1.0.4", ModelsWritable: true},
		Models:  []worker.Model{{Name: "wd-swinv2", Kind: worker.KindTagger, Digest: "d", Ready: true, Input: worker.Input{Size: 8}}},
		Labels:  map[string]worker.Labels{"wd-swinv2": {Model: "wd-swinv2", Labels: []worker.Label{{Name: "smile"}}}},
		Catalog: []worker.CatalogEntry{{Name: "wd-swinv2", Files: []worker.CatalogFile{{Filename: "model.onnx"}}}}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut || r.Method == http.MethodDelete {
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

	path := "/api/v1/install/workers/old/models/wd-swinv2"
	w := put(srv, path+"/files/model.onnx", tok.monloader, io.LimitReader(zeros{}, 4), 4)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"worker_too_old"`) {
		t.Errorf("a file: %d %s", w.Code, w.Body.String())
	}
	wantIn(t, w.Body.String(), "old needs monworker v1.1.0 to take a model file")
	w = send(srv, "POST", path+"/remove", tok.monloader, nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"worker_too_old"`) {
		t.Errorf("a removal: %d %s", w.Code, w.Body.String())
	}
	wantIn(t, w.Body.String(), "old needs monworker v1.1.0 to remove a model")
}
