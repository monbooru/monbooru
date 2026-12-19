package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

const settingsManifest = `contract = 2
[settings.size]
type = "int"
label = "Size"
default = 3
max = 9
[settings.free]
type = "int"
label = "Free"
[settings.on]
type = "bool"
label = "On"
[settings.tags]
type = "tags"
label = "Tags"
[settings.word]
type = "text"
label = "Word"
`

func TestValuesTakeWhatWasSavedThenTheDefault(t *testing.T) {
	m, r := plugin.Parse([]byte(settingsManifest))
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	want := map[string]any{"size": int64(3), "free": nil, "on": false, "tags": []string{}, "word": ""}
	if got := Values(m, nil); !reflect.DeepEqual(got, want) {
		t.Errorf("values = %#v\nwant %#v", got, want)
	}
	saved := map[string]any{"size": int64(99), "free": int64(1), "tags": []any{"a"}, "gone": "x", "word": true}
	want = map[string]any{"size": int64(3), "free": int64(1), "on": false, "tags": []string{"a"}, "word": ""}
	if got := Values(m, saved); !reflect.DeepEqual(got, want) {
		t.Errorf("values = %#v\nwant %#v", got, want)
	}
	if got := KeptSettings(plugin.Manifest{}, m, saved); !reflect.DeepEqual(got, map[string]any{"free": int64(1), "tags": []string{"a"}}) {
		t.Errorf("kept = %#v", got)
	}
}

func TestASecretIsKeptOnlyAsASecret(t *testing.T) {
	typed := func(kind string) plugin.Manifest {
		return plugin.Manifest{Settings: plugin.Settings{{Key: "key", Type: kind, Label: "Key"}}}
	}
	unknown := plugin.Manifest{}
	for _, tc := range []struct {
		before, after plugin.Manifest
		kept          bool
	}{
		{typed("secret"), typed("secret"), true},
		{typed("text"), typed("text"), true},
		{typed("text"), typed("secret"), true},
		{typed("secret"), typed("text"), false},
		{typed("secret"), typed("search"), false},
		{unknown, typed("secret"), true},
		{unknown, typed("text"), false},
	} {
		if got := KeptSettings(tc.before, tc.after, map[string]any{"key": "k"}); (got["key"] == "k") != tc.kept {
			t.Errorf("%v to %v: kept %v", tc.before.Settings, tc.after.Settings, got)
		}
	}
}

func TestCallSettingsSendsThemAndSaysWhatWentWrong(t *testing.T) {
	var auth, path string
	var body map[string]map[string]any
	status := http.StatusOK
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.Method+" "+r.URL.Path
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		w.WriteHeader(status)
	}))
	defer up.Close()
	p := NewPeers(func() string { return "" }, make(chan struct{}))
	send := func(ctx context.Context) {
		p.Note("q", "settings", CallSettings(ctx, "q", up.URL, "sek", map[string]any{"a": "b"}))
	}

	send(t.Context())
	if _, failed := p.Fault("q"); failed || auth != "Bearer sek" || path != "POST /settings" || body["values"]["a"] != "b" {
		t.Errorf("fault %v, auth %q, path %q, body %v", failed, auth, path, body)
	}
	status = http.StatusTeapot
	send(t.Context())
	if f, _ := p.Fault("q"); f.Call != "settings" || f.Text != "q returned 418 I'm a teapot" || time.Since(f.At) > time.Minute {
		t.Errorf("fault = %+v", f)
	}
	late, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()
	send(late)
	if f, _ := p.Fault("q"); f.Text != "no answer in time" {
		t.Errorf("fault = %+v", f)
	}
	up.Close()
	send(t.Context())
	if f, _ := p.Fault("q"); !strings.HasPrefix(f.Text, "no answer: ") || strings.Contains(f.Text, "sek") {
		t.Errorf("fault = %+v", f)
	}

	p.Note("q", "panel", nil)
	if _, ok := p.Fault("q"); !ok {
		t.Error("another call's success cleared the fault")
	}
	p.Note("q", "settings", nil)
	if _, ok := p.Fault("q"); ok {
		t.Error("the fault outlives the same call's success")
	}
	p.Note("q", "x", errors.New("odd"))
	if f, _ := p.Fault("q"); f.Text != "odd" {
		t.Errorf("fault = %+v", f)
	}
}

func TestTheTailHoldsTheLastLinesWithNoSecret(t *testing.T) {
	s, _ := newTestSupervisor(t)
	s.Secrets = func(name string) []string { return []string{name + "-pass"} }
	s.Start(Launch{Name: "loud", Command: "/bin/sh", Args: []string{"-c",
		"i=0; while [ $i -lt 60 ]; do echo line $i; i=$((i+1)); done; echo my loud-pass; echo " + strings.Repeat("w", 600) + "; cat"}})
	t.Cleanup(s.StopAll)
	var tail []string
	for range 200 {
		if tail = s.Tail("loud"); len(tail) > 0 && strings.HasPrefix(tail[len(tail)-1], "www") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(tail) != 50 || tail[0] != "line 12" || tail[48] != "my ***" || len(tail[49]) != 503 {
		t.Errorf("tail = %d lines, %q", len(tail), tail)
	}
	if s.Tail("nobody") != nil {
		t.Error("a plugin that never ran has output")
	}
}

func TestASecretIsMaskedHoweverItIsSpelled(t *testing.T) {
	const secret = `pa"ss\é<😀`
	s, _ := newTestSupervisor(t)
	s.Secrets = func(string) []string { return []string{"pa", secret, ""} }
	for _, line := range []string{secret, `pa\"ss\\é<😀`, `pa\"ss\\é\u003c😀`, `pa\"ss\\\u00e9<\ud83d\ude00`, fmt.Sprintf("%q", secret)[1 : len(fmt.Sprintf("%q", secret))-1]} {
		if got := s.Mask("q", "a "+line+" b"); got != "a *** b" {
			t.Errorf("%s reads %s", line, got)
		}
	}
	p := NewPeers(func() string { return "" }, make(chan struct{}))
	p.Secrets = s.Secrets
	err := p.MaskError("q", fmt.Errorf("%w: %q", context.DeadlineExceeded, secret))
	if !errors.Is(err, context.DeadlineExceeded) || err.Error() != `context deadline exceeded: "***"` || p.MaskError("q", nil) != nil {
		t.Errorf("masked = %v", err)
	}
	p.Note("q", "x", errors.New("odd "+secret))
	if f, _ := p.Fault("q"); f.Text != "odd ***" {
		t.Errorf("fault = %+v", f)
	}
}

func TestBaseWaitsForTheHelloOfTheRunningProcess(t *testing.T) {
	p := NewPeers(func() string { return "" }, make(chan struct{}))
	t.Cleanup(p.StopAll)
	c := ownTokenConfig("http://127.0.0.1:1")
	pc := config.PluginConfig{Name: "q"}
	if got := p.Base(c, pc); got != "" {
		t.Errorf("base with no process = %q", got)
	}
	p.Start(Launch{Name: "q", Command: "/bin/sh", Args: []string{"-c", "read x"}})
	waitForRun(t, p.Supervisor, "q")
	if got := p.Base(c, pc); got != "" {
		t.Errorf("base before the hello = %q", got)
	}
	p.SaidHello("q")
	if got := p.Base(c, pc); got != "http://127.0.0.1:1" {
		t.Errorf("base = %q", got)
	}
	p.Stop("q")
	waitForState(t, p.Supervisor, "q", "stopped")
	if got := p.Base(c, pc); got != "" {
		t.Errorf("base after the process = %q", got)
	}
}
