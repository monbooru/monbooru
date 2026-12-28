package infer

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire/worker"
)

const x4 = "realesrgan-x4"

func TestMain(m *testing.M) {
	turnEvery = 5 * time.Millisecond
	os.Exit(m.Run())
}

func rig(t *testing.T, defs ...tagger.WorkerDef) (*Queue, []*taggertest.Worker) {
	t.Helper()
	if len(defs) == 0 {
		defs = []tagger.WorkerDef{{Name: "NAS"}}
	}
	ws := taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, defs...)
	for _, w := range ws {
		w.AddUpscaler(x4, 4)
	}
	q := New()
	t.Cleanup(q.Close)
	return q, ws
}

func frame(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "frame.png")
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func add(t *testing.T, q *Queue, token string, image int64) string {
	t.Helper()
	id, err := q.Add(Call{Token: token, Plugin: token, Model: x4, Gallery: "default", Image: image, Frame: frame(t, 5, 3)})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not in time: %s", what)
		}
	}
}

func done(q *Queue, token, id string) bool {
	at, err := q.Progress(token, id)
	return err == nil && at.Done >= at.Total
}

func settle() { time.Sleep(20 * turnEvery) }

func TestAResultIsReadAgainUntilItIsDropped(t *testing.T) {
	q, ws := rig(t)
	path := frame(t, 5, 3)
	id, err := q.Add(Call{Token: "a", Plugin: "a", Model: x4, Frame: path})
	if err != nil {
		t.Fatal(err)
	}
	until(t, "the job is done", func() bool { return done(q, "a", id) })
	for range 2 {
		body, size, err := q.Result(context.Background(), "a", id)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(body)
		_ = body.Close()
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != 20 || cfg.Height != 12 || int64(len(data)) != size {
			t.Errorf("result %dx%d, %d bytes of %d, %v", cfg.Width, cfg.Height, len(data), size, err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the frame stays: %v", err)
	}
	if _, err := q.Progress("b", id); !errors.Is(err, ErrGone) {
		t.Errorf("another plugin's: %v", err)
	}
	if err := q.Drop("b", id); !errors.Is(err, ErrGone) {
		t.Errorf("dropped by another plugin: %v", err)
	}
	if err := q.Drop("a", id); err != nil {
		t.Fatal(err)
	}
	until(t, "the worker frees the result", func() bool { return len(ws[0].Upscales()) == 0 })
	if _, _, err := q.Result(context.Background(), "a", id); !errors.Is(err, ErrGone) {
		t.Errorf("once dropped: %v", err)
	}
}

func TestAPluginRunsOneCallAndEightWait(t *testing.T) {
	q, ws := rig(t)
	ws[0].Hold(true)
	first := add(t, q, "a", 1)
	until(t, "the first is on the worker", func() bool { return len(ws[0].Upscales()) == 1 })
	second := add(t, q, "a", 2)
	for i := range int64(MaxWaiting - 1) {
		add(t, q, "a", 3+i)
	}
	if err := q.Room("a"); !errors.Is(err, ErrFull) {
		t.Errorf("room behind eight: %v", err)
	}
	if _, err := q.Add(Call{Token: "a", Model: x4, Frame: frame(t, 1, 1)}); !errors.Is(err, ErrFull) {
		t.Errorf("a ninth waiting: %v", err)
	}
	settle()
	if n := len(ws[0].Upscales()); n != 1 {
		t.Errorf("%d upscales on the worker, want the first alone", n)
	}
	if at, err := q.Progress("a", second); err != nil || at.Done != 0 || at.Total != 1 {
		t.Errorf("the second = %+v, %v", at, err)
	}
	if _, _, err := q.Result(context.Background(), "a", second); !errors.Is(err, ErrNotDone) {
		t.Errorf("its result: %v", err)
	}
	if err := q.Room("b"); err != nil {
		t.Errorf("another plugin's room: %v", err)
	}
	ws[0].Finish()
	until(t, "the first is done", func() bool { return done(q, "a", first) })
	until(t, "the second is on the worker", func() bool { return len(ws[0].Upscales()) == 2 })
}

func TestATagJobOutrunsACallNobodyWaitsFor(t *testing.T) {
	q, ws := rig(t)
	end := tagger.CurrentPool().Running([][]string{{"wd"}}, nil)
	id := add(t, q, "a", 1)
	settle()
	if n := len(ws[0].Upscales()); n != 0 {
		t.Fatalf("%d upscales under a tag job", n)
	}
	end()
	until(t, "it runs after the tag job", func() bool { return done(q, "a", id) })
	if got := ws[0].Upscales()[0].Request.Priority; got != worker.PriorityBatch {
		t.Errorf("priority = %s", got)
	}
}

func TestALongTagJobLetsACallThroughAtLast(t *testing.T) {
	old := tagger.MaxHeld
	tagger.MaxHeld = 200 * time.Millisecond
	q, ws := rig(t)
	t.Cleanup(func() {
		q.Close()
		tagger.MaxHeld = old
	})
	defer tagger.CurrentPool().Running([][]string{{"wd"}}, nil)()
	started := time.Now()
	first, second := add(t, q, "a", 1), add(t, q, "a", 2)
	until(t, "the first goes ahead", func() bool { return done(q, "a", first) })
	if time.Since(started) < tagger.MaxHeld || len(ws[0].Upscales()) != 1 {
		t.Errorf("after %s, %d upscales", time.Since(started), len(ws[0].Upscales()))
	}
	until(t, "the second does too", func() bool { return done(q, "a", second) })
	if took := time.Since(started); took < 2*tagger.MaxHeld {
		t.Errorf("both within %s: the second did not wait its turn", took)
	}
}

func TestACallSomeoneWaitsForOutrunsTheTagJobAndThePluginsOthers(t *testing.T) {
	q, ws := rig(t)
	var looking atomic.Int64
	q.Awaited = func(plugin, gallery string, image int64) bool {
		return plugin == "a" && gallery == "default" && image == looking.Load()
	}
	ws[0].Hold(true)
	defer tagger.CurrentPool().Running([][]string{{"wd"}}, nil)()
	add(t, q, "a", 1)
	add(t, q, "a", 2)
	awaited := add(t, q, "a", 3)
	own := add(t, q, "a", 0)
	settle()
	if n := len(ws[0].Upscales()); n != 0 {
		t.Fatalf("%d upscales before anyone looks", n)
	}
	looking.Store(3)
	until(t, "the awaited one is on the worker", func() bool { return len(ws[0].Upscales()) == 1 })
	if got := ws[0].Upscales()[0].Request.Priority; got != worker.PriorityInteractive {
		t.Errorf("priority = %s", got)
	}
	ws[0].Finish()
	until(t, "the awaited one is done", func() bool { return done(q, "a", awaited) })
	looking.Store(0)
	settle()
	if len(ws[0].Upscales()) != 1 || done(q, "a", own) {
		t.Error("a picture of the plugin's own passed the tag job")
	}
}

func TestADroppedCallStopsOnItsWorker(t *testing.T) {
	q, ws := rig(t)
	ws[0].Hold(true)
	id, next := add(t, q, "a", 1), add(t, q, "a", 2)
	until(t, "it is on the worker", func() bool { return len(ws[0].Upscales()) == 1 })
	was := ws[0].Upscales()[0].ID
	if err := q.Drop("a", id); err != nil {
		t.Fatal(err)
	}
	until(t, "the next took its place", func() bool { u := ws[0].Upscales(); return len(u) == 1 && u[0].ID != was })
	ws[0].Finish()
	until(t, "the next is done", func() bool { return done(q, "a", next) })
}

func TestTheJobsOfARevokedTokenEnd(t *testing.T) {
	q, ws := rig(t)
	ws[0].Hold(true)
	running, waiting := add(t, q, "a", 1), add(t, q, "a", 2)
	until(t, "one is on the worker", func() bool { return len(ws[0].Upscales()) == 1 })
	q.Keep(func(id string) bool { return id != "a" })
	for _, id := range []string{running, waiting} {
		if _, err := q.Progress("a", id); !errors.Is(err, ErrGone) {
			t.Errorf("progress = %v", err)
		}
	}
	until(t, "the worker has none left", func() bool { return len(ws[0].Upscales()) == 0 })
	until(t, "the worker is free", func() bool { return !tagger.CurrentPool().Upscales("NAS", x4) })
}

func TestAWorkersRestartLosesTheJob(t *testing.T) {
	q, ws := rig(t)
	ws[0].Hold(true)
	running := add(t, q, "a", 1)
	lose := func() {
		f := ws[0].Fake()
		f.Mu.Lock()
		f.Upscales = nil
		f.Mu.Unlock()
	}
	until(t, "it is on the worker", func() bool { return len(ws[0].Upscales()) == 1 })
	lose()
	until(t, "the running one is gone", func() bool { _, err := q.Progress("a", running); return errors.Is(err, ErrGone) })
	ws[0].Hold(false)
	ended := add(t, q, "a", 1)
	until(t, "the next is done", func() bool { return done(q, "a", ended) })
	lose()
	if _, _, err := q.Result(context.Background(), "a", ended); !errors.Is(err, ErrGone) {
		t.Errorf("a result the worker lost: %v", err)
	}
	if _, err := q.Progress("a", ended); !errors.Is(err, ErrGone) {
		t.Errorf("its progress after that: %v", err)
	}
}

func TestACallThatFailsSaysWhy(t *testing.T) {
	q, ws := rig(t)
	ws[0].Hold(true)
	id := add(t, q, "a", 1)
	until(t, "it is on the worker", func() bool { return len(ws[0].Upscales()) == 1 })
	f := ws[0].Fake()
	f.Mu.Lock()
	f.Upscales[0].Progress.Error = "out of memory"
	f.Mu.Unlock()
	fails := func(id, want string) {
		t.Helper()
		until(t, "it fails", func() bool { at, _ := q.Progress("a", id); return at.Error != "" })
		if at, _ := q.Progress("a", id); at.Error != want {
			t.Errorf("error = %q, want %q", at.Error, want)
		}
		if _, _, err := q.Result(context.Background(), "a", id); !errors.Is(err, ErrNotDone) || !strings.Contains(err.Error(), want) {
			t.Errorf("result: %v", err)
		}
	}
	fails(id, "worker NAS: out of memory")
	f.Mu.Lock()
	f.Models = f.Models[:1]
	f.Mu.Unlock()
	fails(add(t, q, "a", 1), "worker NAS: no upscaler "+x4)
	ws[0].Refresh()
	fails(add(t, q, "a", 1), "no worker holds "+x4+": install it in monloader's Registry")
}

func TestACallGoesToAnotherWorkerWhenTheFirstIsGone(t *testing.T) {
	q, ws := rig(t, tagger.WorkerDef{Name: "gone"}, tagger.WorkerDef{Name: "box"})
	p := tagger.CurrentPool()
	p.Set([]tagger.WorkerDef{{Name: "gone", URL: "http://127.0.0.1:1", Token: "tok"}, {Name: "box", URL: p.Workers()[1].URL, Token: "tok"}})
	id := add(t, q, "a", 1)
	until(t, "the other one runs it", func() bool { return done(q, "a", id) })
	if len(ws[1].Upscales()) != 1 {
		t.Errorf("box has %d upscales", len(ws[1].Upscales()))
	}
}

func TestAWorkerSilentTooLongEndsTheJob(t *testing.T) {
	old := silentFor
	silentFor = 50 * time.Millisecond
	q, ws := rig(t)
	t.Cleanup(func() {
		q.Close()
		silentFor = old
	})
	ws[0].Hold(true)
	id := add(t, q, "a", 1)
	until(t, "it is on the worker", func() bool { return len(ws[0].Upscales()) == 1 })
	ws[0].Cut()
	until(t, "it fails", func() bool { at, _ := q.Progress("a", id); return at.Error == "worker NAS stopped answering" })
}

func TestAGatewaysErrorWhileTheWorkerUpscalesIsWaitedOut(t *testing.T) {
	old := silentFor
	silentFor = 200 * time.Millisecond
	q, ws := rig(t)
	t.Cleanup(func() {
		q.Close()
		silentFor = old
	})
	var bad atomic.Bool
	var refused atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if bad.Load() {
			refused.Add(1)
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		}
		ws[0].ServeHTTP(w, r)
	}))
	t.Cleanup(gateway.Close)
	tagger.CurrentPool().Set([]tagger.WorkerDef{{Name: "NAS", URL: gateway.URL, Token: "tok"}})
	ws[0].Hold(true)
	id := add(t, q, "a", 1)
	until(t, "it is on the worker", func() bool { return len(ws[0].Upscales()) == 1 })
	bad.Store(true)
	until(t, "a read is refused", func() bool { return refused.Load() > 1 })
	bad.Store(false)
	ws[0].Finish()
	until(t, "it is done or failed", func() bool { at, _ := q.Progress("a", id); return at.Error != "" || at.Done >= at.Total })
	if at, err := q.Progress("a", id); err != nil || at.Error != "" || len(ws[0].Upscales()) != 1 {
		t.Fatalf("after the gateway's error: %+v, %v, %d upscales", at, err, len(ws[0].Upscales()))
	}
	id = add(t, q, "a", 1)
	until(t, "the next is on the worker", func() bool { return len(ws[0].Upscales()) == 2 })
	bad.Store(true)
	until(t, "it fails", func() bool { at, _ := q.Progress("a", id); return at.Error == "worker NAS stopped answering" })
}

func TestAnOnDemandWorkerIsWokenOnlyWhenThePluginNamesIt(t *testing.T) {
	q, ws := rig(t)
	p := tagger.CurrentPool()
	p.Set([]tagger.WorkerDef{{Name: "NAS", URL: p.Workers()[0].URL, Token: "tok", OnDemand: true}})
	var may atomic.Bool
	q.Workers = func(plugin string) []string {
		if plugin == "a" && may.Load() {
			return []string{"NAS"}
		}
		return nil
	}
	id := add(t, q, "a", 1)
	until(t, "it is refused", func() bool { at, _ := q.Progress("a", id); return strings.Contains(at.Error, "starts on demand") })
	may.Store(true)
	id = add(t, q, "a", 1)
	until(t, "it runs", func() bool { return done(q, "a", id) })
	if len(ws[0].Upscales()) != 1 {
		t.Errorf("%d upscales", len(ws[0].Upscales()))
	}
}
