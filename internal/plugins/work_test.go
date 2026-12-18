package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/shared/apitoken"
)

func freePeers() *Peers { return NewPeers(func() string { return "" }, make(chan struct{})) }

func TestATaskBelongsToItsPluginAndGoesWithIt(t *testing.T) {
	p := freePeers()
	first, err := p.AddTask("quality", "Rescoring", 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.EditTask("upscale", first.ID, func(*Task) {}); !errors.Is(err, ErrNoTask) {
		t.Errorf("another plugin edits it: %v", err)
	}
	if err := p.EndTask("upscale", first.ID); !errors.Is(err, ErrNoTask) {
		t.Errorf("another plugin ends it: %v", err)
	}
	p.CancelTask(first.ID)
	got, err := p.EditTask("quality", first.ID, func(t *Task) { t.Done = 10 })
	if err != nil || !got.Cancel || !got.Over() {
		t.Errorf("after a cancel, at its total: %+v, %v", got, err)
	}
	for range MaxTasks - 1 {
		if _, err := p.AddTask("quality", "more", 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.AddTask("quality", "a fifth", 0); !errors.Is(err, ErrTooManyTasks) {
		t.Errorf("a fifth task: %v", err)
	}
	if _, err := p.AddTask("upscale", "its own", 0); err != nil {
		t.Errorf("another plugin's first: %v", err)
	}
	p.MarkDown("quality")
	if list := p.Tasks(); len(list) != 1 || list[0].Plugin != "upscale" {
		t.Errorf("tasks once quality is down = %+v", list)
	}
}

func TestNoticesAreLimitedAndKeptADay(t *testing.T) {
	var l noticeList
	now := time.Unix(1_800_000_000, 0)
	for range noticesAMinute {
		if err := l.add("quality", "scored", false, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.add("quality", "a sixth", false, now.Add(59*time.Second)); !errors.Is(err, ErrTooManyNotices) {
		t.Errorf("a sixth in the minute: %v", err)
	}
	if err := l.add("upscale", "its own", true, now); err != nil {
		t.Errorf("another plugin's first: %v", err)
	}
	if err := l.add("quality", "next minute", false, now.Add(time.Minute)); err != nil {
		t.Errorf("once the minute is over: %v", err)
	}
	all := l.after(0, now.Add(time.Minute))
	if len(all) != 7 {
		t.Fatalf("%d notices kept, want 7", len(all))
	}
	for i := range all[1:] {
		if all[i+1].Seq <= all[i].Seq {
			t.Errorf("notices %d and %d share an order", i, i+1)
		}
	}
	if late := l.after(all[4].Seq, now.Add(time.Minute)); len(late) != 2 || late[0].Text != "its own" || !late[0].Warn {
		t.Errorf("after the fifth = %+v", late)
	}
	if old := l.after(0, now.Add(25*time.Hour)); len(old) != 0 {
		t.Errorf("a day later = %+v", old)
	}
}

func TestAStatusIsAskedOnceForEveryFooter(t *testing.T) {
	answer := `{"level":"warn","text":"3 queued"}`
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/status" || r.Header.Get("Authorization") != "Bearer sek" {
			t.Errorf("asked %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := contract2(t, "upscale", apitoken.ClassPluginPaired, `{"contract":2,"slot":[{"id":"state","slot":"status","path":"/status"}]}`)
	c.Auth.Tokens[0].PeerURL = srv.URL
	p := freePeers()
	if got := p.Statuses(c); len(got) != 0 {
		t.Errorf("before any answer = %+v", got)
	}
	read := func() string {
		p.AskStatuses(context.Background(), c, "")
		got, _ := json.Marshal(p.Statuses(c))
		return string(got)
	}
	if got := read(); got != `[{"Plugin":"upscale","Level":"warn","Text":"3 queued"}]` {
		t.Errorf("status = %s", got)
	}
	for range 3 {
		p.Statuses(c)
	}
	if calls != 1 {
		t.Errorf("%d calls for four footers", calls)
	}
	answer = `{"level":"ok","text":"` + strings.Repeat("x", 60) + `"}`
	if got := read(); !strings.Contains(got, strings.Repeat("x", 40)+`..."`) || strings.Contains(got, strings.Repeat("x", 41)) {
		t.Errorf("a long text = %s", got)
	}
	for _, bad := range []string{`{"level":"loud","text":"x"}`, `<h1>`} {
		answer = bad
		if got := read(); got != `[{"Plugin":"upscale","Level":"off","Text":"no answer"}]` {
			t.Errorf("%s read as %s", bad, got)
		}
		if f, ok := p.Fault("upscale"); !ok || f.Call != "status state" {
			t.Errorf("the row says %+v", f)
		}
	}
	c.Plugins[0].Paused = true
	if got := read(); got != `[{"Plugin":"upscale","Level":"off","Text":"paused"}]` {
		t.Errorf("paused = %s", got)
	}
}
