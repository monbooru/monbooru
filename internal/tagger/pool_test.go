package tagger

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/worker"
	"github.com/monbooru/monwire/worker/workertest"
)

func tagOne(t *testing.T, p *Pool, priority string) (worker.TagResponse, error) {
	t.Helper()
	resp, _, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Priority: priority, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 8*8*3)}, nil)
	return resp, err
}

type counting struct {
	f     *workertest.Fake
	mu    sync.Mutex
	calls int
	gate  chan struct{}
}

func (c *counting) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == worker.PathTag {
		c.mu.Lock()
		c.calls++
		gate := c.gate
		c.mu.Unlock()
		if gate != nil {
			<-gate
		}
	}
	c.f.ServeHTTP(w, r)
}

func (c *counting) n() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func wd() fakeModel { return fakeModel{name: "wd", labels: labelsOf("a")} }

func TestATransportFailureGoesToAnotherWorker(t *testing.T) {
	gone := &counting{f: newFake(t, wd())}
	dead := serve(t, gone)
	good := &counting{f: newFake(t, wd())}
	p := usePool(t, "", WorkerDef{Name: "a", URL: dead, Token: "tok"}, WorkerDef{Name: "b", URL: serve(t, good), Token: "tok"})
	p.retryWait = time.Millisecond

	p.mu.Lock()
	p.workers[0].client.BaseURL = "http://127.0.0.1:1"
	p.mu.Unlock()
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
		t.Fatalf("tag: %v", err)
	}
	if good.n() != 1 {
		t.Errorf("b served %d calls, want 1", good.n())
	}
	for _, w := range p.Workers() {
		if w.Name == "a" && w.Up {
			t.Error("a is still up after its call failed")
		}
	}
}

type resetting struct {
	f     *workertest.Fake
	fail  int
	calls atomic.Int32
}

func (r *resetting) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path == worker.PathTag && int(r.calls.Add(1)) <= r.fail {
		_, _ = io.Copy(io.Discard, req.Body)
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.(*net.TCPConn).SetLinger(0)
		_ = conn.Close()
		return
	}
	r.f.ServeHTTP(w, req)
}

func TestAResetCallIsTriedAgainOnTheSameWorker(t *testing.T) {
	a := &resetting{f: newFake(t, wd()), fail: 1}
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, a), Token: "tok"})
	p.retryWait = time.Millisecond
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
		t.Fatalf("tag: %v", err)
	}
	if n := a.calls.Load(); n != 2 {
		t.Errorf("a served %d calls, want 2", n)
	}
	if !p.Workers()[0].Up {
		t.Error("a is down after a call it answered on the retry")
	}
}

func TestAWorkerThatKeepsResettingIsDownAfterItsRetries(t *testing.T) {
	a := &resetting{f: newFake(t, wd()), fail: 1 << 30}
	good := &counting{f: newFake(t, wd())}
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, a), Token: "tok"}, WorkerDef{Name: "b", URL: serve(t, good), Token: "tok"})
	p.retryWait = time.Millisecond
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
		t.Fatalf("tag: %v", err)
	}
	if n := a.calls.Load(); n != 1+sameWorkerRetries {
		t.Errorf("a served %d calls, want %d", n, 1+sameWorkerRetries)
	}
	if good.n() != 1 {
		t.Errorf("b served %d calls, want 1", good.n())
	}
	if p.Workers()[0].Up {
		t.Error("a is still up after its retries failed")
	}
}

type infoDropping struct {
	h     http.Handler
	drops atomic.Int32
}

func (d *infoDropping) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == worker.PathInfo && d.drops.Add(-1) >= 0 {
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.(*net.TCPConn).SetLinger(0)
		_ = conn.Close()
		return
	}
	d.h.ServeHTTP(w, r)
}

func TestARefreshThatLosesItsConnectionOnceLeavesTheWorkerUp(t *testing.T) {
	d := &infoDropping{h: newFake(t, wd())}
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, d), Token: "tok"})
	p.retryWait = time.Millisecond
	d.drops.Store(sameWorkerRetries)
	p.Refresh(context.Background())
	if !p.Workers()[0].Up {
		t.Fatal("a is down after a refresh it answered on the last retry")
	}
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
		t.Errorf("tag: %v", err)
	}
}

func TestARefreshThatFindsTheOnlyWorkerDownEndsTheCallWaitingForIt(t *testing.T) {
	c := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	c.f.Info.Slots = 1
	d := &infoDropping{h: c}
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, d), Token: "tok"})
	p.retryWait = time.Millisecond
	first := make(chan error, 1)
	go func() { _, err := tagOne(t, p, worker.PriorityBatch); first <- err }()
	waitFor(t, func() bool { return c.n() == 1 })
	second := make(chan error, 1)
	go func() { _, err := tagOne(t, p, worker.PriorityBatch); second <- err }()
	waitFor(t, func() bool { return p.Load().Waiting == 1 })
	d.drops.Store(1 << 30)
	p.Refresh(context.Background())
	select {
	case err := <-second:
		if err == nil || err.Error() != "worker a stopped answering" {
			t.Errorf("the waiting call: %v, want worker a stopped answering", err)
		}
	case <-time.After(time.Second):
		t.Error("the waiting call still waits for the slot of a worker that is down")
	}
	close(c.gate)
	if err := <-first; err != nil {
		t.Errorf("the call in flight: %v", err)
	}
}

func TestAWorkerThatStopsAnsweringIsDownAndItsCallGoesToAnother(t *testing.T) {
	silent := newFake(t, wd())
	good := &counting{f: newFake(t, wd())}
	p := usePool(t, "",
		WorkerDef{Name: "a", URL: serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == worker.PathTag {

				_, _ = io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
				return
			}
			silent.ServeHTTP(w, r)
		})), Token: "tok"},
		WorkerDef{Name: "b", URL: serve(t, good), Token: "tok"})
	p.httpClient.Timeout = 100 * time.Millisecond
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
		t.Fatalf("tag: %v", err)
	}
	if good.n() != 1 {
		t.Errorf("b served %d calls, want 1", good.n())
	}
	if w := p.Workers()[0]; w.Up {
		t.Error("a is still up after its call timed out")
	}
}

func TestTheLocalWorkerTakesItsCallsWhileThePairedOneHoldsNoModel(t *testing.T) {
	local := &counting{f: newFake(t, wd())}
	remote := &counting{f: newFake(t)}
	p := usePool(t, "",
		WorkerDef{Name: "gpu-box", URL: serve(t, remote), Token: "tok"},
		WorkerDef{Name: LocalWorker, Local: true, URL: serve(t, local), Token: "tok"})
	if v := p.Workers()[0]; v.Name != LocalWorker || v.Standby {
		t.Errorf("local = %+v, want it not standing by", v)
	}
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil || local.n() != 1 || remote.n() != 0 {
		t.Errorf("tag err=%v, local %d, remote %d, want the call on the local worker", err, local.n(), remote.n())
	}
}

func TestACallLostInTransportIsTriedAgainOnItsWorkerThoughAnotherHasMoreSlotsFree(t *testing.T) {
	var pool atomic.Pointer[Pool]
	a := &resetting{f: newFake(t, wd()), fail: 1}
	good := &counting{f: newFake(t, wd())}
	p := usePool(t, "",
		WorkerDef{Name: "a", URL: serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p := pool.Load(); r.URL.Path == worker.PathTag && p != nil {
				p.mu.Lock()
				p.workers[1].cache.Info.Slots = 8
				p.mu.Unlock()
			}
			a.ServeHTTP(w, r)
		})), Token: "tok"},
		WorkerDef{Name: "b", URL: serve(t, good), Token: "tok"})
	p.retryWait = time.Millisecond
	pool.Store(p)
	if _, name, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 192)}, nil); err != nil || name != "a" {
		t.Errorf("the retry went to %q, %v, want a", name, err)
	}
	if a.calls.Load() != 2 || good.n() != 0 {
		t.Errorf("a served %d calls, b %d, want a 2", a.calls.Load(), good.n())
	}
}

type lockedLog struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (l *lockedLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(b)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func TestACallOfAJobThatStopsIsNotTriedAgain(t *testing.T) {
	out := &lockedLog{}
	log.SetOutput(out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	prev := logx.Get()
	logx.Set("info")
	t.Cleanup(func() { logx.Set(prev) })
	c := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, c), Token: "tok"})
	t.Cleanup(func() { close(c.gate) })
	ctx, stop := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := p.Tag(ctx, worker.TagRequest{Models: []string{"wd"}, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 192)}, nil)
		done <- err
	}()
	waitFor(t, func() bool { return c.n() == 1 })
	stop(errors.New("image 7: no worker holds wd"))
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("tag = %v, want the job's end", err)
	}
	if strings.Contains(out.String(), "trying it again") || !p.Workers()[0].Up {
		t.Errorf("a call of a stopped job was taken for the worker's fault: up %v, log %q", p.Workers()[0].Up, out.String())
	}
}

func TestAWorkersRefusalIsFinal(t *testing.T) {
	f := newFake(t, wd())
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, f), Token: "tok"})
	f.Mu.Lock()
	f.Models = nil
	f.Mu.Unlock()
	var se *worker.StatusError
	if _, err := tagOne(t, p, worker.PriorityBatch); !errors.As(err, &se) || se.Status != http.StatusConflict {
		t.Errorf("tag: %v, want the worker's 409", err)
	}
}

func TestACallGoesToAnotherWorkerWhileOneReceivesTheModel(t *testing.T) {
	receiving, whole := newFake(t, wd()), newFake(t, wd())
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, receiving), Token: "tok"}, WorkerDef{Name: "b", URL: serve(t, whole), Token: "tok"})
	for _, f := range []*workertest.Fake{receiving, whole} {
		if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
			t.Fatalf("with a worker that is ready: %v", err)
		}
		f.Mu.Lock()
		f.Models = nil
		f.Mu.Unlock()
	}
	var se *worker.StatusError
	if _, err := tagOne(t, p, worker.PriorityBatch); !errors.As(err, &se) || se.Code != worker.CodeNotReady {
		t.Errorf("with none ready: %v, want the worker's not_ready", err)
	}
	if ws := p.Workers(); !ws[0].Up || !ws[1].Up {
		t.Error("a worker that is not ready was marked down")
	}
}

func TestTheLocalWorkerStandsByWhileARemoteHoldsTheModel(t *testing.T) {
	local := &counting{f: newFake(t, wd())}
	remote := &counting{f: newFake(t, wd())}
	p := usePool(t, "",
		WorkerDef{Name: "gpu-box", URL: serve(t, remote), Token: "tok"},
		WorkerDef{Name: LocalWorker, Local: true, URL: serve(t, local), Token: "tok"})
	if p.Workers()[0].Name != LocalWorker || !p.Workers()[0].Standby {
		t.Fatalf("workers = %+v, want the local one first, standing by", p.Workers())
	}
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil || remote.n() != 1 || local.n() != 0 {
		t.Fatalf("with the remote up: %v, remote %d, local %d", err, remote.n(), local.n())
	}
	remote.f.Mu.Lock()
	remote.f.Token = "changed"
	remote.f.Mu.Unlock()
	p.Refresh(context.Background())
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil || local.n() != 1 {
		t.Errorf("with the remote down: %v, local %d", err, local.n())
	}
}

func TestOneNameWithTwoDigestsRunsOnTheFirst(t *testing.T) {
	first := &counting{f: newFake(t, wd())}
	other := newFake(t, wd())
	other.Models[0].Digest = "d-other"
	second := &counting{f: other}
	p := usePool(t, "",
		WorkerDef{Name: "a", URL: serve(t, first), Token: "tok"},
		WorkerDef{Name: "b", URL: serve(t, second), Token: "tok"})
	for range 3 {
		if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
			t.Fatal(err)
		}
	}
	if first.n() != 3 || second.n() != 0 {
		t.Errorf("calls a %d, b %d, want every call on a", first.n(), second.n())
	}
	if ws := p.Workers(); ws[0].Differs != nil || ws[1].Differs["wd"] != "a" {
		t.Errorf("differs a %v, b %v, want b's wd against a", ws[0].Differs, ws[1].Differs)
	}
	if n, _ := p.JobSlots([][]string{{"wd"}}, nil); n != 2 {
		t.Errorf("slots = %d, want only a's 2", n)
	}
}

func TestACopyStillReadingItsWeightsLeavesAReadyOneInUse(t *testing.T) {
	reading := newFake(t, wd())
	reading.Models[0].Digest, reading.Models[0].Ready, reading.Models[0].Reason = "", false, reasonReading
	ready := &counting{f: newFake(t, wd())}
	p := usePool(t, "",
		WorkerDef{Name: LocalWorker, Local: true, URL: serve(t, reading), Token: "tok"},
		WorkerDef{Name: "gpu-box", URL: serve(t, ready), Token: "tok"})
	if s := statusOf(t, "wd"); !s.Available {
		t.Errorf("wd = %+v, want it available on gpu-box", s)
	}
	if jw := p.JobWorkers(); !slices.ContainsFunc(jw, func(w JobWorker) bool { return w.Name == "gpu-box" && slices.Contains(w.Holds, "wd") }) {
		t.Errorf("job workers = %+v, want gpu-box holding wd", jw)
	}
	for _, v := range p.Workers() {
		if v.Differs != nil {
			t.Errorf("%s differs %v, want no copy flagged", v.Name, v.Differs)
		}
	}
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil || ready.n() != 1 {
		t.Errorf("tag err=%v, gpu-box calls %d, want one call on gpu-box", err, ready.n())
	}
}

func TestACheckWaitsForTheWorkerToReadTheWeights(t *testing.T) {
	old := readingPoll
	readingPoll = 20 * time.Millisecond
	t.Cleanup(func() { readingPoll = old })
	f := newFake(t, wd())
	f.Models[0].Digest, f.Models[0].Ready, f.Models[0].Reason = "", false, reasonReading
	p := usePool(t, "", WorkerDef{Name: "box", URL: serve(t, f), Token: "tok"})
	time.AfterFunc(150*time.Millisecond, func() {
		f.Mu.Lock()
		f.Models[0].Digest, f.Models[0].Ready, f.Models[0].Reason = "d-wd", true, ""
		f.Mu.Unlock()
	})
	if err := p.CheckModel(context.Background(), "box", "wd", image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Errorf("the check: %v", err)
	}
	f.Mu.Lock()
	f.Models[0].Digest, f.Models[0].Ready, f.Models[0].Reason = "", false, reasonReading
	f.Mu.Unlock()
	p.Reread(context.Background(), "box", time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := p.CheckModel(ctx, "box", "wd", image.NewRGBA(image.Rect(0, 0, 8, 8))); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a check left while the weights are read: %v", err)
	}
}

func TestWhatAWorkerSaidSurvivesARestartWithItOff(t *testing.T) {
	dir := t.TempDir()
	f := newFake(t, fakeModel{name: "wd", labels: labelsOf("1girl", "solo"), mappings: []worker.Mapping{{Source: "solo", Category: ""}}})
	url := serve(t, f)
	first := usePool(t, dir, WorkerDef{Name: "a", URL: url, Token: "tok"})
	f.Mu.Lock()
	f.Token = "changed"
	f.Mu.Unlock()
	waitFor(t, func() bool { _, err := os.Stat(first.cachePath("a")); return err == nil })

	usePool(t, dir, WorkerDef{Name: "a", URL: url, Token: "tok"})
	if _, all := WorkersDescribed(); !all {
		t.Error("the restarted pool does not know what a holds")
	}
	views, err := BrowseLabels(t.TempDir(), "wd", canonicalCatIDs)
	if err != nil || len(views) != 2 {
		t.Fatalf("labels with the worker off: %+v, %v", views, err)
	}
	if s := statusOf(t, "wd"); s.Available || s.Missing {
		t.Errorf("wd = %+v, want held but unavailable", s)
	}
}

func TestTheCacheFileIsWrittenWhenTheAnswerChanged(t *testing.T) {
	dir := t.TempDir()
	f := newFake(t, wd())
	p := usePool(t, dir, WorkerDef{Name: "a", URL: serve(t, f), Token: "tok"})
	path := p.cachePath("a")
	saved := func() time.Time {
		t.Helper()
		var c workerCache
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, &c)
		}
		if err != nil {
			return time.Time{}
		}
		return c.Seen
	}
	waitFor(t, func() bool { return !saved().IsZero() })
	first := saved()

	free := int64(7 << 30)
	f.Mu.Lock()
	f.Info.FreeBytes, f.Info.Busy, f.Info.Loaded = &free, true, []string{"wd"}
	f.Mu.Unlock()
	p.Refresh(context.Background())
	p.mu.Lock()
	scheduled := p.workers[0].seenSaved
	p.mu.Unlock()
	if !scheduled.Equal(first) || !saved().Equal(first) {
		t.Fatalf("the same answer was saved again: file seen %v, scheduled %v, first %v", saved(), scheduled, first)
	}
	if got := p.Workers()[0].Info; got.FreeBytes == nil || *got.FreeBytes != free || !got.Busy || len(got.Loaded) != 1 {
		t.Errorf("the pool holds %+v, want the worker's last answer", got)
	}

	f.Mu.Lock()
	f.Info.Slots = 5
	f.Mu.Unlock()
	p.Refresh(context.Background())
	waitFor(t, func() bool { return saved().After(first) })
	second := saved()

	old := seenSaveEvery
	seenSaveEvery = 0
	t.Cleanup(func() { seenSaveEvery = old })
	p.Refresh(context.Background())
	waitFor(t, func() bool { return saved().After(second) })
}

func TestARefreshUnderWayWhenTheWorkerIsRemovedLeavesNoCacheFile(t *testing.T) {
	dir := t.TempDir()
	f := newFake(t, wd())
	reached, slow := make(chan struct{}), make(chan struct{})
	url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == worker.PathCatalog {
			close(reached)
			<-slow
		}
		f.ServeHTTP(w, r)
	}))
	p := NewPool(dir)
	p.Set([]WorkerDef{{Name: "gpu", URL: url, Token: "tok"}})
	done := make(chan struct{})
	go func() { p.Refresh(context.Background()); close(done) }()
	<-reached
	p.Set(nil)
	p.Forget("gpu")
	close(slow)
	<-done
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "gpu.json")); err == nil {
		t.Error("the removed worker's cache file is back")
	}
}

func TestOnlyTheWorkersTheRefreshAsksHoldBackWhatTheTaggersReadAs(t *testing.T) {
	url := serve(t, newFake(t, wd()))
	for _, extra := range []WorkerDef{
		{Name: "rented", URL: "http://127.0.0.1:1", Token: "x", OnDemand: true},
		{Name: "laptop", URL: "http://127.0.0.1:1", Token: "x", Paused: true},
	} {
		usePool(t, "", WorkerDef{Name: "a", URL: url, Token: "tok"}, extra)
		if asked, all := WorkersDescribed(); !asked || all {
			t.Errorf("a described, %s never asked: asked %v, all %v", extra.Name, asked, all)
		}
	}
	usePool(t, "", WorkerDef{Name: "a", URL: url, Token: "tok"}, WorkerDef{Name: "gone", URL: "http://127.0.0.1:1", Token: "x"})
	if asked, _ := WorkersDescribed(); asked {
		t.Error("a worker the refresh asks and that never answered holds nothing back")
	}
}

func TestAnInteractiveCallPassesTheBatchOnes(t *testing.T) {
	c := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	c.f.Info.Slots = 1
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, c), Token: "tok"})

	order := make(chan string, 3)
	var wg sync.WaitGroup
	call := func(name, priority string) {
		wg.Go(func() {
			if _, err := tagOne(t, p, priority); err != nil {
				t.Error(err)
			}
			order <- name
		})
	}
	call("first", worker.PriorityBatch)
	waitFor(t, func() bool { return c.n() == 1 })
	call("batch", worker.PriorityBatch)
	waitFor(t, func() bool { return p.Load().Waiting == 1 })
	call("interactive", worker.PriorityInteractive)
	waitFor(t, func() bool { return p.Load().Waiting == 2 })
	close(c.gate)
	wg.Wait()
	close(order)
	var got []string
	for n := range order {
		got = append(got, n)
	}
	if strings.Join(got, " ") != "first interactive batch" {
		t.Errorf("served %v", got)
	}
}

func TestAnInteractiveCallHoldsBackOnlyTheWorkersItMayGoTo(t *testing.T) {
	joytag := fakeModel{name: "joytag", labels: labelsOf("a")}
	a, b := newFake(t, wd()), newFake(t, wd(), joytag)
	a.Info.Slots, b.Info.Slots = 1, 1
	p := usePool(t, "",
		WorkerDef{Name: "a", URL: serve(t, a), Token: "tok"},
		WorkerDef{Name: "b", URL: serve(t, b), Token: "tok"})
	take := func(ctx context.Context, model string, interactive bool, only ...string) chan *poolWorker {
		got := make(chan *poolWorker, 1)
		go func() {
			w, _ := p.acquire(ctx, []string{model}, interactive, nil, only, nil)
			got <- w
		}()
		return got
	}
	held := func(got chan *poolWorker) *poolWorker {
		t.Helper()
		select {
		case w := <-got:
			return w
		case <-time.After(5 * time.Second):
			t.Fatal("the call is still waiting")
			return nil
		}
	}

	onA := held(take(t.Context(), "wd", false, "a"))
	ctx, cancel := context.WithCancel(t.Context())
	person := take(ctx, "wd", true, "a")
	waitFor(t, func() bool { return p.Load().Waiting == 1 })
	onB := held(take(t.Context(), "joytag", false))
	if onB.def.Name != "b" {
		t.Fatalf("the batch call went to %s, want the idle b", onB.def.Name)
	}

	cancel()
	held(person)
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	person = take(ctx, "wd", true)
	waitFor(t, func() bool { return p.Load().Waiting == 1 })
	batch := take(t.Context(), "joytag", false)
	waitFor(t, func() bool { return p.Load().Waiting == 2 })
	p.release(onB)
	w := held(person)
	if w == nil || w.def.Name != "b" {
		t.Fatalf("the person's call got %v, want b ahead of the batch call", w)
	}
	p.release(w)
	p.release(held(batch))
	p.release(onA)
}

func TestABatchCallTakesTheSlotAnInteractiveOneLeaves(t *testing.T) {
	a := newFake(t, wd())
	a.Info.Slots = 2
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, a), Token: "tok"})
	take := func(interactive bool, got chan<- *poolWorker) {
		w, _ := p.acquire(t.Context(), []string{"wd"}, interactive, nil, nil, nil)
		got <- w
	}

	for range 50 {
		full := make(chan *poolWorker, 2)
		take(false, full)
		take(false, full)
		got := make(chan *poolWorker, 2)
		go take(false, got)
		waitFor(t, func() bool { return p.Load().Waiting == 1 })
		go take(true, got)
		waitFor(t, func() bool { return p.Load().Waiting == 2 })

		p.mu.Lock()
		p.workers[0].inUse = 0
		p.free.Broadcast()
		p.mu.Unlock()
		for range 2 {
			select {
			case <-got:
			case <-time.After(2 * time.Second):
				t.Fatal("a call waits beside a free slot")
			}
		}
		p.mu.Lock()
		p.workers[0].inUse = 0
		p.mu.Unlock()
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestNoWorkerHoldingTheModelIsAnErrorAtOnce(t *testing.T) {
	p := usePool(t, "")
	start := time.Now()
	if _, err := tagOne(t, p, worker.PriorityBatch); err == nil || time.Since(start) > time.Second {
		t.Errorf("tag with no worker: %v after %s", err, time.Since(start))
	}
}

func TestAGlanceShowsANewModelAndLeavesTheStateAlone(t *testing.T) {
	f := newFake(t, wd())
	slow := newFake(t, wd())
	hold := make(chan struct{})
	var held atomic.Bool
	p := usePool(t, "",
		WorkerDef{Name: "a", URL: serve(t, f), Token: "tok"},
		WorkerDef{Name: "slow", URL: serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if held.Load() {
				<-hold
			}
			slow.ServeHTTP(w, r)
		})), Token: "tok"})
	t.Cleanup(func() { close(hold) })
	f.Mu.Lock()
	f.Models = append(f.Models, worker.Model{Name: "joytag", Kind: worker.KindTagger, Digest: "d-joytag", Ready: true})
	f.Mu.Unlock()
	held.Store(true)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	p.Glance(ctx)
	ws := p.Workers()
	if len(ws[0].Models) != 2 {
		t.Errorf("a holds %d models after a glance, want the new one too", len(ws[0].Models))
	}
	if !ws[1].Up {
		t.Error("a glance that timed out marked the worker down")
	}
}

func TestAGlanceLeavesAWorkerThatIsTaggingAlone(t *testing.T) {
	c := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, c), Token: "tok"})
	done := make(chan error, 1)
	go func() {
		_, err := tagOne(t, p, worker.PriorityBatch)
		done <- err
	}()
	waitFor(t, func() bool { return c.n() > 0 })
	c.f.Mu.Lock()
	c.f.Models = append(c.f.Models, worker.Model{Name: "joytag", Kind: worker.KindTagger, Digest: "d-joytag", Ready: true})
	c.f.Mu.Unlock()

	p.Glance(context.Background())
	if n := len(p.Workers()[0].Models); n != 1 {
		t.Errorf("a glance read a tagging worker: %d models, want 1", n)
	}
	close(c.gate)
	if err := <-done; err != nil {
		t.Fatalf("tag: %v", err)
	}
	p.Glance(context.Background())
	if n := len(p.Workers()[0].Models); n != 2 {
		t.Errorf("a glance after the call: %d models, want 2", n)
	}
}

func TestAPeekReadsTheLoadedModelsAndOnlyThat(t *testing.T) {
	f := newFake(t, wd())
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, f), Token: "tok"})
	f.Mu.Lock()
	f.Info.Loaded, f.Info.Busy = []string{"wd-swinv2"}, true
	f.Models = append(f.Models, worker.Model{Name: "joytag", Kind: worker.KindTagger, Digest: "d-joytag", Ready: true})
	f.Mu.Unlock()

	p.Peek(context.Background())
	w := p.Workers()[0]
	if !slices.Equal(w.Info.Loaded, []string{"wd-swinv2"}) || !w.Info.Busy {
		t.Errorf("after a peek: loaded %v busy %v, want wd-swinv2 and busy", w.Info.Loaded, w.Info.Busy)
	}
	if len(w.Models) != 1 {
		t.Errorf("a peek read the models too: %d", len(w.Models))
	}
}

func TestAWorkerAddedWhileRunningIsLookedAtAtOnce(t *testing.T) {
	p := usePool(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go p.Run(ctx, time.Hour)
	p.Set([]WorkerDef{{Name: "a", URL: serve(t, newFake(t, wd())), Token: "tok"}})
	waitFor(t, func() bool { ws := p.Workers(); return len(ws) == 1 && ws[0].Up })
}

func TestAJobNamingItsWorkersSharesThemTheLocalOneIncluded(t *testing.T) {
	local := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	left := &counting{f: newFake(t, wd())}
	named := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	p := usePool(t, "",
		WorkerDef{Name: LocalWorker, Local: true, URL: serve(t, local), Token: "tok"},
		WorkerDef{Name: "left-out", URL: serve(t, left), Token: "tok"},
		WorkerDef{Name: "gpu-box", URL: serve(t, named), Token: "tok"})
	open := sync.OnceFunc(func() { close(local.gate); close(named.gate) })
	t.Cleanup(open)
	only := []string{LocalWorker, "gpu-box"}
	if n, _ := p.JobSlots([][]string{{"wd"}}, only); n != 4 {
		t.Errorf("slots of the named workers = %d, want 2 + 2", n)
	}
	if n, _ := p.JobSlots([][]string{{"wd"}}, nil); n != 4 {
		t.Errorf("slots with no name = %d, want the two remote workers' only", n)
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, _, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Priority: worker.PriorityBatch, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 8*8*3)}, only); err != nil {
				t.Error(err)
			}
		})
	}
	waitFor(t, func() bool { return named.n() == 2 && local.n() == 1 })
	open()
	wg.Wait()
	if left.n() != 0 {
		t.Errorf("the worker left out took %d calls", left.n())
	}
}

func TestAJobWhoseWorkersHoldNoneOfItsModelsFails(t *testing.T) {
	p := usePool(t, "",
		WorkerDef{Name: "a", URL: serve(t, newFake(t, wd())), Token: "tok"},
		WorkerDef{Name: "b", URL: serve(t, newFake(t, fakeModel{name: "joytag", labels: labelsOf("a")})), Token: "tok"})
	_, _, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 8*8*3)}, []string{"b"})
	if !errors.Is(err, errNoWorker) {
		t.Errorf("tag on b only: %v, want no worker", err)
	}
}

func TestAJobWhoseOnlyWorkerStopsAnsweringSaysSo(t *testing.T) {
	p := usePool(t, "",
		WorkerDef{Name: "a", URL: serve(t, newFake(t, wd())), Token: "tok"},
		WorkerDef{Name: "beta", URL: serve(t, newFake(t, wd())), Token: "tok"})
	p.mu.Lock()
	p.workers[1].client.BaseURL = "http://127.0.0.1:1"
	p.mu.Unlock()
	_, _, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 8*8*3)}, []string{"beta"})
	if err == nil || err.Error() != "worker beta stopped answering" {
		t.Errorf("tag on beta only: %v, want worker beta stopped answering", err)
	}
}

func TestJobWorkersAreTheOnesUpWithWhatTheyCanRun(t *testing.T) {
	gone := serve(t, newFake(t, wd()))
	p := usePool(t, "",
		WorkerDef{Name: LocalWorker, Local: true, URL: serve(t, newFake(t, wd())), Token: "tok"},
		WorkerDef{Name: "both", URL: serve(t, newFake(t, wd(), fakeModel{name: "joytag", labels: labelsOf("a")})), Token: "tok"},
		WorkerDef{Name: "paused", URL: serve(t, newFake(t, wd())), Token: "tok", Paused: true},
		WorkerDef{Name: "gone", URL: gone, Token: "tok"})
	p.markDown(p.workers[3], errors.New("gone"))
	got := p.JobWorkers()
	var names []string
	for _, w := range got {
		names = append(names, w.Name+":"+strings.Join(w.Holds, "+"))
	}
	if want := []string{"local:wd", "both:wd+joytag"}; !slices.Equal(names, want) {
		t.Errorf("job workers = %v, want %v", names, want)
	}
	if !got[0].Local || got[1].Slots != 2 {
		t.Errorf("job workers = %+v", got)
	}
}

func TestACallGoesToTheWorkerWithTheMostFreeSlots(t *testing.T) {
	busy := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	other := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	p := usePool(t, "",
		WorkerDef{Name: "a", URL: serve(t, busy), Token: "tok"},
		WorkerDef{Name: "b", URL: serve(t, other), Token: "tok"})
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
				t.Error(err)
			}
		})
	}
	waitFor(t, func() bool { return busy.n()+other.n() == 2 })
	if busy.n() != 1 || other.n() != 1 {
		t.Errorf("calls a %d, b %d, want one each", busy.n(), other.n())
	}
	close(busy.gate)
	close(other.gate)
	wg.Wait()
}

func TestAJobsSlotsCountEveryWorkerThatTakesOneOfItsCalls(t *testing.T) {
	joytag := fakeModel{name: "joytag", labels: labelsOf("a")}
	pixai := fakeModel{name: "pixai", size: 16, labels: labelsOf("a")}
	p := usePool(t, "",
		WorkerDef{Name: "all", URL: serve(t, newFake(t, wd(), joytag, pixai)), Token: "tok"},
		WorkerDef{Name: "two", URL: serve(t, newFake(t, wd(), joytag)), Token: "tok"})
	if n, _ := p.JobSlots([][]string{{"wd", "joytag"}, {"pixai"}}, nil); n != 4 {
		t.Errorf("slots = %d, want both workers' 2 + 2", n)
	}
}

func TestACallNoWorkerHoldsWholeIsSplitOverTheWorkersThatHoldItsParts(t *testing.T) {
	joytag := fakeModel{name: "joytag", labels: labelsOf("a")}
	a := &counting{f: newFake(t, wd())}
	b := &counting{f: newFake(t, joytag)}
	p := usePool(t, "",
		WorkerDef{Name: "a", URL: serve(t, a), Token: "tok"},
		WorkerDef{Name: "b", URL: serve(t, b), Token: "tok"})
	if n, _ := p.JobSlots([][]string{{"wd", "joytag"}}, nil); n != 4 {
		t.Errorf("slots = %d, want a's 2 + b's 2", n)
	}
	resp, by, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"joytag", "wd"}, Priority: worker.PriorityBatch, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 8*8*3)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.n() != 1 || b.n() != 1 || by != "a+b" {
		t.Errorf("calls a %d, b %d, by %q, want one each and both named", a.n(), b.n(), by)
	}
	var got []string
	for _, r := range resp.Results {
		got = append(got, r.Model)
	}
	if want := []string{"joytag", "wd"}; !slices.Equal(got, want) {
		t.Errorf("results = %v, want %v", got, want)
	}
}

func TestLoadCountsTheCallsWaitingAndTheSlotsFree(t *testing.T) {
	held := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, held), Token: "tok"})
	defer p.Running([][]string{{"wd"}}, nil)()
	if l := p.Load(); l.Busy || l.Waiting != 0 || l.Free != 2 {
		t.Fatalf("idle load = %+v, want two free slots and nothing waiting", l)
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
				t.Error(err)
			}
		})
	}
	waitFor(t, func() bool { return p.Load().Waiting == 1 })
	if l := p.Load(); !l.Busy || l.Free != 0 {
		t.Errorf("load with three calls on two slots = %+v, want busy, none free, one waiting", l)
	}
	close(held.gate)
	wg.Wait()
	if l := p.Load(); l.Busy || l.Waiting != 0 || l.Free != 2 {
		t.Errorf("load after the calls = %+v", l)
	}
}

func TestLoadCountsTheFreeSlotsOfTheRunningJobsWorkersOnly(t *testing.T) {
	joytag := fakeModel{name: "joytag", labels: labelsOf("a")}
	local := &counting{f: newFake(t, wd()), gate: make(chan struct{})}
	big := newFake(t, joytag)
	big.Info.Slots = 5
	p := usePool(t, "",
		WorkerDef{Name: LocalWorker, Local: true, URL: serve(t, local), Token: "tok"},
		WorkerDef{Name: "gpu-box", URL: serve(t, big), Token: "tok"})
	only := []string{LocalWorker}
	done := p.Running([][]string{{"wd"}}, only)
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, _, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Priority: worker.PriorityBatch, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 8*8*3)}, only); err != nil {
			t.Error(err)
		}
	})
	waitFor(t, func() bool { return local.n() == 1 })
	if l := p.Load(); l.Free != 1 {
		t.Errorf("load = %+v, want the local worker's one free slot and none of gpu-box's", l)
	}
	close(local.gate)
	wg.Wait()
	done()
}

func TestAFarWorkerThatListsPNGGetsItsFramesCompressed(t *testing.T) {
	lists, plain := newFake(t, wd()), newFake(t, wd())
	lists.Info.Formats = []string{worker.FormatRGB8, worker.FormatPNG}
	lastFormat := func(f *workertest.Fake) string {
		f.Mu.Lock()
		defer f.Mu.Unlock()
		return f.Calls[len(f.Calls)-1].Frames.Format
	}
	for _, tc := range []struct {
		name string
		f    *workertest.Fake
		far  bool
		want string
	}{
		{"near, lists png", lists, false, worker.FormatRGB8},
		{"far, lists png", lists, true, worker.FormatPNG},
		{"far, an older worker", plain, true, worker.FormatRGB8},
	} {
		p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, tc.f), Token: "tok"})
		p.far = func(context.Context, string) bool { return tc.far }
		p.Refresh(context.Background())
		if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := lastFormat(tc.f); got != tc.want {
			t.Errorf("%s: frames went as %q, want %q", tc.name, got, tc.want)
		}

		p.Set([]WorkerDef{{Name: "a", URL: p.Workers()[0].URL, Token: "tok"}})
		if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
			t.Fatalf("%s after a config write: %v", tc.name, err)
		}
		if got := lastFormat(tc.f); got != tc.want {
			t.Errorf("%s after a config write: frames went as %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFarAddress(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]bool{
		"http://127.0.0.1:8457":       false,
		"http://[::1]:8457":           false,
		"http://192.168.1.20:8457":    false,
		"http://10.0.0.2:8457":        false,
		"http://169.254.3.4:8457":     false,
		"https://203.0.113.9":         true,
		"http://[2001:db8::1]:8457":   true,
		"http://no-such-host.invalid": false,
		"not a url":                   false,
	} {
		if got := farAddress(context.Background(), raw); got != want {
			t.Errorf("farAddress(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestAWorkerBehindAGatewayIsCalledWithBothTokens(t *testing.T) {
	f := newFake(t, wd())
	var bearer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer = r.Header.Get("Authorization")
		f.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	p := usePool(t, "", WorkerDef{Name: "rented", URL: srv.URL, Token: "tok", Gateway: "gateway-key"})
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
		t.Fatalf("the fake reads the worker's token from its header: %v", err)
	}
	if bearer != "Bearer gateway-key" {
		t.Errorf("Authorization = %q, want the gateway's key", bearer)
	}
}

func TestAWorkersRedirectIsNotFollowed(t *testing.T) {
	var reached atomic.Int32
	other := serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	def := WorkerDef{Name: "moved", URL: serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other+r.URL.Path, http.StatusTemporaryRedirect)
	})), Token: "tok", Gateway: "gateway-key"}
	p := NewPool("")
	var se *worker.StatusError
	if _, err := p.Probe(context.Background(), def); !errors.As(err, &se) || se.Status != http.StatusTemporaryRedirect {
		t.Errorf("probe: %v, want the worker's 307", err)
	}
	c := worker.Client{BaseURL: def.URL, Token: def.Token, Gateway: def.Gateway, HTTP: p.httpClient}
	if _, err := c.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 8*8*3)}); !errors.As(err, &se) || se.Status != http.StatusTemporaryRedirect {
		t.Errorf("tag: %v, want the worker's 307", err)
	}
	p.Set([]WorkerDef{def})
	ic, _ := p.InstallClient(def.Name)
	if err := ic.DeleteModel(context.Background(), "up2"); !errors.As(err, &se) || se.Status != http.StatusTemporaryRedirect {
		t.Errorf("remove: %v, want the worker's 307", err)
	}
	if err := ic.PutRegistry(context.Background(), []byte(`{}`)); !errors.As(err, &se) || se.Status != http.StatusTemporaryRedirect {
		t.Errorf("registry: %v, want the worker's 307", err)
	}
	if n := reached.Load(); n != 0 {
		t.Errorf("the host redirected to was called %d times", n)
	}
}

type asleep struct {
	f    *workertest.Fake
	mu   sync.Mutex
	hits int
	wake int
}

func (a *asleep) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.hits++
	up := a.hits >= a.wake
	a.mu.Unlock()
	if !up {
		http.Error(w, `{"error":"no workers available"}`, http.StatusServiceUnavailable)
		return
	}
	a.f.ServeHTTP(w, r)
}

func (a *asleep) seen() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hits
}

func TestAnOnDemandWorkerIsLeftAloneUntilAJobNamesIt(t *testing.T) {
	prev := wakeEvery
	wakeEvery = 5 * time.Millisecond
	t.Cleanup(func() { wakeEvery = prev })
	rented := &asleep{f: newFake(t, wd()), wake: 3}
	p := usePool(t, "",
		WorkerDef{Name: "nas", URL: serve(t, newFake(t, wd())), Token: "tok"},
		WorkerDef{Name: "rented", URL: serve(t, rented), Token: "tok", OnDemand: true})
	p.Refresh(context.Background())
	p.Glance(context.Background())
	p.Peek(context.Background())
	if rented.seen() != 0 {
		t.Fatalf("a refresh reached the on-demand worker %d times", rented.seen())
	}
	names := func() (out []string) {
		for _, w := range p.JobWorkers() {
			out = append(out, w.Name)
		}
		return out
	}
	if got := names(); !slices.Equal(got, []string{"nas", "rented"}) {
		t.Errorf("job workers = %v, want the on-demand one offered though never seen", got)
	}
	if _, name, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 192)}, nil); err != nil || name != "nas" {
		t.Fatalf("a call that names no worker went to %q, %v", name, err)
	}
	if rented.seen() != 0 {
		t.Fatal("a call that names no worker reached the on-demand one")
	}

	only := []string{"rented"}
	if n, _ := p.JobSlots([][]string{{"wd"}}, only); n != 0 {
		t.Errorf("slots before it was ever read = %d: nothing says it holds wd yet", n)
	}
	var ticks int
	if err := p.Wake(context.Background(), only, func(string, time.Duration) { ticks++ }); err != nil {
		t.Fatalf("wake: %v", err)
	}
	if rented.seen() < 3 {
		t.Errorf("the worker was asked %d times; it answers at the third", rented.seen())
	}
	if n, _ := p.JobSlots([][]string{{"wd"}}, only); n != 2 {
		t.Errorf("slots once it is up = %d, want its 2", n)
	}
	if _, name, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 192)}, only); err != nil || name != "rented" {
		t.Errorf("a call that names it went to %q, %v", name, err)
	}
	if !p.OnDemand("rented") || p.OnDemand("nas") {
		t.Error("OnDemand does not tell the two apart")
	}
	for _, v := range p.Workers() {
		if v.Local && v.Standby {
			t.Error("an on-demand worker made the local one stand by")
		}
	}
}

func TestAJobNamingNoWorkerLeavesOutATaggerOnlyAnOnDemandWorkerHolds(t *testing.T) {
	database := setupStoreResultsDB(t)
	ids := insertPNGImages(t, database, 2)
	p := usePool(t, "",
		WorkerDef{Name: "nas", URL: serve(t, newFake(t, fakeModel{name: "wd", labels: labelsOf("landscape")})), Token: "tok"},
		WorkerDef{Name: "rented", URL: serve(t, newFake(t, fakeModel{name: "px", labels: labelsOf("sky")})), Token: "tok", OnDemand: true})
	if err := p.Wake(context.Background(), []string{"rented"}, nil); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Paths.DataPath = t.TempDir()
	cfg.Tagger.Taggers = []config.TaggerInstance{{Name: "wd", Enabled: true, ConfidenceThreshold: 0.35}, {Name: "px", Enabled: true, ConfidenceThreshold: 0.35}}
	run := func(only []string, name string) (Result, error) {
		t.Helper()
		taggers, err := SelectForGallery(cfg, "default", name)
		if err != nil {
			t.Fatal(err)
		}
		mgr := jobs.NewManager()
		if err := mgr.Start("autotag"); err != nil {
			t.Fatal(err)
		}
		return RunOn(context.Background(), files.Handle{DB: database, TagSvc: tags.New(database, nil)}, cfg, ids, taggers, only, mgr)
	}
	stamped := func() (out string) {
		t.Helper()
		if err := database.Read.QueryRow(`SELECT COALESCE(group_concat(DISTINCT tagger_name), '') FROM image_tagger_runs`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if res, err := run(nil, ""); err != nil || res.Total() != 2 {
		t.Fatalf("every enabled tagger, no worker named: %+v, %v, want wd run on both images", res, err)
	}
	if got := stamped(); got != "wd" {
		t.Errorf("read by %q, want wd alone", got)
	}
	if _, err := run(nil, "px"); err == nil || !strings.Contains(err.Error(), "only an on-demand worker holds px") {
		t.Errorf("px alone, no worker named: %v, want a failure that names the cause", err)
	}
	if res, err := run([]string{"rented"}, "px"); err != nil || res.Tagged["rented"] != 2 {
		t.Errorf("px on the worker named: %+v, %v", res, err)
	}
}

func TestWakeGivesUpOnAWorkerThatRefusesTheToken(t *testing.T) {
	f := newFake(t, wd())
	p := usePool(t, "", WorkerDef{Name: "rented", URL: serve(t, f), Token: "wrong", OnDemand: true})
	err := p.Wake(context.Background(), []string{"rented"}, nil)
	if err == nil || !strings.Contains(err.Error(), "worker rented did not start") {
		t.Fatalf("wake = %v", err)
	}
	if v := p.Workers()[0]; v.Up || !v.Checked {
		t.Errorf("after a failed start: %+v, want it down", v)
	}
}

func TestAStartTheJobCancelsLeavesTheWorkerAsleep(t *testing.T) {
	prev := wakeEvery
	wakeEvery = 5 * time.Millisecond
	t.Cleanup(func() { wakeEvery = prev })
	hang := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	for _, url := range []string{hang, "http://127.0.0.1:1"} {
		p := usePool(t, "", WorkerDef{Name: "rented", URL: url, Token: "tok", OnDemand: true})
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		if err := p.Wake(ctx, []string{"rented"}, nil); err == nil {
			t.Fatal("a start cut short reported no error")
		}
		if v := p.Workers()[0]; v.Checked || !v.DownSince.IsZero() || v.Waking {
			t.Errorf("%s, after a cancelled start: %+v, want it as before, never checked", url, v)
		}
	}
}

func TestAWorkerThatDoesNotStartIsNamedWithoutItsAddress(t *testing.T) {
	was := wakeLimit
	wakeLimit = 0
	t.Cleanup(func() { wakeLimit = was })
	p := usePool(t, "", WorkerDef{Name: "rented", URL: "http://127.0.0.1:1", Token: "tok", OnDemand: true})
	if err := p.Wake(context.Background(), []string{"rented"}, nil); err == nil || err.Error() != "worker rented did not start: it does not answer" {
		t.Errorf("wake = %v", err)
	}
}

func TestAnOnDemandWorkerThatStopsAnsweringTakesNoMoreOfTheJobsCalls(t *testing.T) {
	od := newFake(t, wd())
	od.Info.Slots = 4
	var dead atomic.Bool
	var tries atomic.Int32
	rented := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == worker.PathTag && dead.Load() {
			tries.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.(*net.TCPConn).SetLinger(0)
			_ = conn.Close()
			return
		}
		od.ServeHTTP(w, r)
	}))
	good := &counting{f: newFake(t, wd())}
	defs := []WorkerDef{{Name: "rented", URL: rented, Token: "tok", OnDemand: true}, {Name: "b", URL: serve(t, good), Token: "tok"}}
	for _, only := range [][]string{{"rented", "b"}, {"rented"}} {
		p := usePool(t, "", defs...)
		p.retryWait = time.Millisecond
		call := func() (string, error) {
			_, name, err := p.Tag(context.Background(), worker.TagRequest{Models: []string{"wd"}, Frames: worker.FrameSpec{Size: 8}}, [][]byte{make([]byte, 192)}, only)
			return name, err
		}
		dead.Store(false)
		if err := p.Wake(context.Background(), only, nil); err != nil {
			t.Fatal(err)
		}
		if name, err := call(); err != nil || name != "rented" {
			t.Fatalf("%v: the first call went to %q, %v", only, name, err)
		}
		dead.Store(true)
		tries.Store(0)
		for range 3 {
			name, err := call()
			if len(only) == 1 && (err == nil || err.Error() != "worker rented stopped answering") {
				t.Errorf("rented alone: %q, %v, want worker rented stopped answering", name, err)
			}
			if len(only) == 2 && (err != nil || name != "b") {
				t.Errorf("with b: %q, %v, want b", name, err)
			}
		}
		if n := tries.Load(); n != 1+sameWorkerRetries {
			t.Errorf("%v: rented was tried %d times, want only the first call's %d", only, n, 1+sameWorkerRetries)
		}
		if !slices.ContainsFunc(p.JobWorkers(), func(w JobWorker) bool { return w.Name == "rented" }) {
			t.Errorf("%v: rented is no longer offered to a job", only)
		}
		dead.Store(false)
		if err := p.Wake(context.Background(), only, nil); err != nil {
			t.Fatal(err)
		}
		if name, err := call(); err != nil || name != "rented" {
			t.Errorf("%v: once woken again the call went to %q, %v", only, name, err)
		}
	}
}

func TestTheWorkersAreSavedWhileTheyAreCalled(t *testing.T) {
	defs := []WorkerDef{
		{Name: "a", URL: serve(t, newFake(t, wd())), Token: "tok"},
		{Name: "rented", URL: serve(t, newFake(t, wd())), Token: "tok", OnDemand: true}}
	p := usePool(t, "", defs...)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		for ctx.Err() == nil {
			p.Set(defs)
		}
	})
	for range 20 {
		if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
			t.Errorf("tag: %v", err)
		}
		p.Refresh(ctx)
		p.Glance(ctx)
		if err := p.Wake(ctx, []string{"rented"}, nil); err != nil {
			t.Errorf("wake: %v", err)
		}
	}
	cancel()
	wg.Wait()
}

func TestSpell(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{400 * time.Millisecond: "0 s", 34 * time.Second: "34 s", 72 * time.Second: "1 min 12 s", time.Hour: "60 min 0 s"} {
		if got := Spell(d); got != want {
			t.Errorf("Spell(%v) = %q, want %q", d, got, want)
		}
	}
}

type faulty struct {
	h    http.Handler
	left atomic.Int32
	n    atomic.Int32
}

func (f *faulty) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == worker.PathTag {
		f.n.Add(1)
		if f.left.Add(-1) >= 0 {
			http.Error(w, `{"error":"ipc read: EOF","code":"internal"}`, http.StatusInternalServerError)
			return
		}
	}
	f.h.ServeHTTP(w, r)
}

func TestAWorkersFaultIsTriedAgain(t *testing.T) {
	alone := &faulty{h: newFake(t, wd())}
	alone.left.Store(1)
	p := usePool(t, "", WorkerDef{Name: "a", URL: serve(t, alone), Token: "tok"})
	p.retryWait = time.Millisecond
	if _, err := tagOne(t, p, worker.PriorityBatch); err != nil || alone.n.Load() != 2 {
		t.Fatalf("one fault on a lone worker: %v after %d calls, want the second to pass", err, alone.n.Load())
	}
	if !p.Workers()[0].Up {
		t.Error("a worker that answered 500 was marked down")
	}
	alone.left.Store(1 << 20)
	alone.n.Store(0)
	var se *worker.StatusError
	if _, err := tagOne(t, p, worker.PriorityBatch); !errors.As(err, &se) || se.Status != http.StatusInternalServerError || alone.n.Load() != 1+sameWorkerRetries {
		t.Errorf("a worker that keeps failing: %v after %d calls, want its 500 after %d", err, alone.n.Load(), 1+sameWorkerRetries)
	}
	if !p.Workers()[0].Up {
		t.Error("a worker that keeps answering 500 was marked down")
	}

	bad := &faulty{h: newFake(t, wd())}
	bad.left.Store(1 << 20)
	good := &counting{f: newFake(t, wd())}
	p = usePool(t, "", WorkerDef{Name: "a", URL: serve(t, bad), Token: "tok"}, WorkerDef{Name: "b", URL: serve(t, good), Token: "tok"})
	p.retryWait = time.Millisecond
	for range 4 {
		if _, err := tagOne(t, p, worker.PriorityBatch); err != nil {
			t.Fatalf("with another worker up: %v", err)
		}
	}
	if good.n() != 4 || bad.n.Load() > 4 {
		t.Errorf("b served %d of 4 calls, a was called %d times", good.n(), bad.n.Load())
	}
}

func TestAWorkerGivenANewAddressIsNoLongerLost(t *testing.T) {
	f := newFake(t, wd())
	def := WorkerDef{Name: "a", URL: serve(t, f), Token: "tok"}
	p := usePool(t, "", def)
	p.markDown(p.workers[0], errors.New("connection refused"))
	def.URL = serve(t, f)
	p.Set([]WorkerDef{def})
	p.mu.Lock()
	n := len(p.eligible([]string{"wd"}, nil, nil))
	p.mu.Unlock()
	if n != 1 {
		t.Error("a worker given a new address still takes no call")
	}
}

func TestAFirstRefusalOfAWorkerNeverSeenIsLookedAtAgain(t *testing.T) {
	f := newFake(t, wd())
	f.Token = "not yet"
	prev := CurrentPool()
	t.Cleanup(func() { SetPool(prev) })
	p := NewPool("")
	SetPool(p)
	p.Set([]WorkerDef{{Name: "a", URL: serve(t, f), Token: "tok"}})
	p.Refresh(context.Background())
	if w := p.Workers()[0]; w.Checked || !w.DownSince.IsZero() {
		t.Fatalf("after one 401: %+v, want it still to be looked at", w)
	}
	if !p.justRefused() {
		t.Error("the loop would wait its full interval")
	}
	f.Mu.Lock()
	f.Token = "tok"
	f.Mu.Unlock()
	p.Refresh(context.Background())
	if w := p.Workers()[0]; !w.Up {
		t.Errorf("once it knows its pairing: %+v", w)
	}

	g := newFake(t, wd())
	g.Token = "other"
	p.Set([]WorkerDef{{Name: "b", URL: serve(t, g), Token: "tok"}})
	p.Refresh(context.Background())
	p.Refresh(context.Background())
	if w := p.Workers()[0]; w.Up || w.DownSince.IsZero() {
		t.Errorf("after two 401s: %+v, want it down", w)
	}
}

func TestCallsToWorkersTakeNoProxyFromTheEnvironment(t *testing.T) {
	if tr, ok := NewPool("").httpClient.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Error("the pool's client takes a proxy")
	}
}

func TestTheCatalogTakesTheNewestWorkersEntryForATaggerTwoList(t *testing.T) {
	entry := func(version, desc string) string {
		f := newFake(t, wd())
		f.Info.Version = version
		f.Catalog = []worker.CatalogEntry{{Name: "wd", Description: desc}, {Name: version, Description: desc}}
		return serve(t, f)
	}
	for _, tc := range []struct {
		versions []string
		want     string
	}{
		{[]string{"v1.0.4", "v1.2.0"}, "v1.2.0"},
		{[]string{"v1.2.0", "v1.0.4"}, "v1.2.0 first"},
		{[]string{"v1.10.0", "v1.9.3"}, "v1.10.0 first"},
		{[]string{"v1.2.0", "dev"}, "dev"},
		{[]string{"v1.2.0", "v1.2.0-rc1"}, "v1.2.0 first"},
	} {
		var defs []WorkerDef
		for i, v := range tc.versions {
			desc := v
			if i == 0 {
				desc += " first"
			}
			defs = append(defs, WorkerDef{Name: "w" + strconv.Itoa(i), URL: entry(v, desc), Token: "tok"})
		}
		p := usePool(t, "", defs...)
		cat := p.Catalog()
		var names []string
		for _, e := range cat {
			names = append(names, e.Name)
		}
		if want := slices.Concat([]string{"wd"}, tc.versions); !slices.Equal(names, want) {
			t.Errorf("%v: names %v, want %v in worker order", tc.versions, names, want)
		}
		if got := cat[0].Description; got != tc.want {
			t.Errorf("%v: wd described as %q, want %q", tc.versions, got, tc.want)
		}
	}
}
