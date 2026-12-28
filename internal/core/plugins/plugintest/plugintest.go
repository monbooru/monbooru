// Package plugintest runs a test binary again as a managed plugin: a child
// that needs no script, so what the host hands a process can be read whole.
package plugintest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monwire/plugin"
)

const arg = "run-as-plugin"

// Main is called first in a TestMain, given the host the plugins run in. It
// returns at once unless this process was started from a folder Write made.
func Main(h plugin.Host) {
	if len(os.Args) < 2 || os.Args[1] != arg {
		return
	}
	serve(h, os.Args[2:])
	os.Exit(0)
}

const (
	// Silent keeps the plugin from saying hello.
	Silent = "silent"
	// Guarded has its /health want the peer token, NoHealth has none.
	Guarded  = "guarded"
	NoHealth = "no-health"
)

// Write puts a plugin folder in dir, its manifest the launch line of this
// binary and then the given keys.
func Write(t testing.TB, dir, name, manifest string, options ...string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, name)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(append([]string{arg}, options...))
	launch := fmt.Sprintf("command = %q\nargs = %s\n", exe, args)
	if err := os.WriteFile(filepath.Join(folder, "plugin.toml"), []byte(launch+manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return folder
}

// A Run is one start of the process, as it wrote it down.
type Run struct {
	PID   int
	Env   map[string]string
	Base  string
	Peer  string
	Hello int
	Reply json.RawMessage
}

type Call struct {
	Method, Path, Auth, Body string
}

const (
	runsFile  = "runs.jsonl"
	callsFile = "calls.jsonl"
)

func Runs(folder string) []Run { return lines[Run](filepath.Join(folder, runsFile)) }

func Calls(folder string) []Call { return lines[Call](filepath.Join(folder, callsFile)) }

// WaitRun waits for the process's nth start, from 1, to have said hello or to
// have kept silent.
func WaitRun(t testing.TB, folder string, n int) Run {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if runs := Runs(folder); len(runs) >= n {
			return runs[n-1]
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s: start %d never came, %d did", folder, n, len(Runs(folder)))
	return Run{}
}

// Crash makes the running process exit 3.
func (r Run) Crash() { _, _ = http.Post(r.Base+"/crash", "", nil) }

func lines[T any](path string) []T {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []T
	for _, line := range bytes.SplitAfter(data, []byte("\n")) {
		var v T
		if bytes.HasSuffix(line, []byte("\n")) && json.Unmarshal(line, &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

func note(path string, v any) {
	line, _ := json.Marshal(v)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}

func serve(h plugin.Host, options []string) {
	run := Run{PID: os.Getpid(), Env: map[string]string{}, Peer: fmt.Sprintf("peer-%d", os.Getpid())}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		run.Env[k] = v
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	run.Base = "http://" + ln.Addr().String()
	go func() {
		_ = http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/crash" {
				os.Exit(3)
			}
			switch {
			case r.URL.Path == "/health" && slices.Contains(options, NoHealth):
				http.NotFound(w, r)
				return
			case r.URL.Path == "/health" && slices.Contains(options, Guarded) && r.Header.Get("Authorization") != "Bearer "+run.Peer:
				http.Error(w, "no", http.StatusUnauthorized)
				return
			case r.URL.Path != "/health":
				body, _ := io.ReadAll(r.Body)
				note(callsFile, Call{Method: r.Method, Path: r.URL.RequestURI(), Auth: r.Header.Get("Authorization"), Body: string(body)})
			}
			_, _ = io.WriteString(w, `{"version":"0.0.1"}`)
		}))
	}()
	if token := run.Env[h.Env(plugin.EnvToken)]; token != "" && !slices.Contains(options, Silent) {
		run.Hello, run.Reply = Hello(run.Env[h.Env(plugin.EnvURL)], token, run.Base, run.Peer)
	}
	note(runsFile, run)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// Hello says hello and gives the answer's status, 0 when none came.
func Hello(host, token, base, peer string) (int, json.RawMessage) {
	body, _ := json.Marshal(map[string]string{"base": base, "peer_token": peer, "version": "0.0.1"})
	req, err := http.NewRequest(http.MethodPost, host+"/api/v1/plugin/hello", bytes.NewReader(body))
	if err != nil {
		return 0, nil
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil
	}
	defer func() { _ = resp.Body.Close() }()
	reply, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, reply
}
