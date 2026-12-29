package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/plugins/plugintest"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

const readWrite = "contract = 2\nversion = \"0.1.0\"\ngrants = [\"read\", \"write\"]\n"

func pluginServer(t *testing.T) *Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	made, _ := apitoken.New("made", config.AllScopes)
	srv := newTestServerWith(t, false, func(c *config.Config) {
		c.Server.BindAddress = ln.Addr().String()
		c.Auth.Tokens = apitoken.List{made}
	})
	h := &http.Server{Handler: srv.Handler()}
	go func() { _ = h.Serve(ln) }()
	t.Cleanup(func() { _ = h.Close() })
	return srv
}

func enable(t *testing.T, srv *Server, name string) *httptest.ResponseRecorder {
	t.Helper()
	e, _ := srv.Effective(name)
	return postForm(t, srv, "/settings/plugins/"+name+"/start", url.Values{"seen": {e.Seen()}})
}

func disable(t *testing.T, srv *Server, name string) {
	t.Helper()
	mustCode(t, postForm(t, srv, "/settings/plugins/"+name+"/stop", url.Values{}), http.StatusOK)
}

func ownToken(srv *Server, name string) *apitoken.Token {
	return srv.Conf.Current().Auth.Tokens.Paired(name)
}

func galleriesAs(srv *Server, secret string) int {
	return send(srv, "GET", "/api/v1/galleries", "Bearer "+secret, nil).Code
}

func refusedWith(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var e monwire.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || w.Code != status || e.Code != code {
		t.Errorf("answer = %d %s, want %d %s", w.Code, w.Body.String(), status, code)
	}
}

func TestEnableHandsAContract2PluginItsTokenAndDisableEndsIt(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	before := len(srv.Conf.Current().Auth.Tokens)

	mustCode(t, enable(t, srv, "quality"), http.StatusOK)
	run := plugintest.WaitRun(t, folder, 1)
	secret := run.Env["MONBOORU_TOKEN"]

	var own []string
	for _, name := range slices.Sorted(maps.Keys(run.Env)) {
		if strings.HasPrefix(name, "MONBOORU_") {
			own = append(own, name)
		}
	}
	if want := []string{"MONBOORU_CONTRACT", "MONBOORU_PLUGIN", "MONBOORU_PLUGIN_DATA", "MONBOORU_TOKEN", "MONBOORU_URL"}; !slices.Equal(own, want) {
		t.Errorf("monbooru's own variables = %v, want %v", own, want)
	}
	data := run.Env["MONBOORU_PLUGIN_DATA"]
	if run.Env["MONBOORU_PLUGIN"] != "quality" || run.Env["MONBOORU_CONTRACT"] != "2" || data != filepath.Join(srv.dataPath(), "plugin-data", "quality") {
		t.Errorf("environment = %v", run.Env)
	}
	if fi, err := os.Stat(data); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("data folder = %v, %v, want mode 0700", fi, err)
	}

	tok := ownToken(srv, "quality")
	if tok == nil || tok.Name != "quality (plugin)" || tok.Class != apitoken.ClassPlugin || !slices.Equal(tok.Scopes, []string{"read", "write"}) || tok.TokenHash != apitoken.Hash(secret) {
		t.Fatalf("token = %+v", tok)
	}
	if run.Hello != http.StatusOK || galleriesAs(srv, secret) != http.StatusOK {
		t.Errorf("hello = %d %s, galleries = %d", run.Hello, run.Reply, galleriesAs(srv, secret))
	}
	var reply web.HelloAnswer
	if err := json.Unmarshal(run.Reply, &reply); err != nil || reply.Contract != 2 || !slices.Contains(reply.Slots, "nav") || !slices.Contains(reply.Blocks, "pair") ||
		!slices.Contains(reply.Events, "image.added") || !slices.Contains(reply.Providers, "status") {
		t.Errorf("reply = %+v, %v", reply, err)
	}
	p, _ := srv.Plugin("quality")
	if p.APIURL != "" || p.PeerToken != run.Peer || tok.PeerURL != run.Base || srv.PluginBase(p) != run.Base {
		t.Errorf("block = %+v, token at %q, base %q, want %q", p, tok.PeerURL, srv.PluginBase(p), run.Base)
	}

	disable(t, srv, "quality")
	if code := galleriesAs(srv, secret); code != http.StatusUnauthorized {
		t.Errorf("a stopped plugin's token answers %d", code)
	}
	if p, _ := srv.Plugin("quality"); p.Enabled || p.PeerToken != "" || len(srv.Conf.Current().Auth.Tokens) != before {
		t.Errorf("block after Disable = %+v, %d tokens", p, len(srv.Conf.Current().Auth.Tokens))
	}
	if _, err := os.Stat(data); err != nil {
		t.Errorf("Disable took the data folder: %v", err)
	}
}

func TestACrashRespawnKeepsTheTokenAndMovesTheAddress(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	first := plugintest.WaitRun(t, folder, 1)
	first.Crash()
	for range 200 {
		if p, _ := srv.Plugin("quality"); srv.PluginBase(p) == "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	second := plugintest.WaitRun(t, folder, 2)
	if second.PID == first.PID || second.Env["MONBOORU_TOKEN"] != first.Env["MONBOORU_TOKEN"] || second.Hello != http.StatusOK {
		t.Fatalf("first %d, second %d with hello %d, want the same token and a hello taken", first.PID, second.PID, second.Hello)
	}
	p, _ := srv.Plugin("quality")
	if srv.PluginBase(p) != second.Base || second.Base == first.Base || p.PeerToken != second.Peer {
		t.Errorf("base = %q with %q, want %q with %q", srv.PluginBase(p), p.PeerToken, second.Base, second.Peer)
	}
	if got := galleriesAs(srv, second.Env["MONBOORU_TOKEN"]); got != http.StatusOK {
		t.Errorf("the token answers %d after the crash", got)
	}
}

func TestARestartGivesANewToken(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	first := plugintest.WaitRun(t, folder, 1).Env["MONBOORU_TOKEN"]
	disable(t, srv, "quality")
	enable(t, srv, "quality")
	second := plugintest.WaitRun(t, folder, 2).Env["MONBOORU_TOKEN"]
	if first == second || galleriesAs(srv, first) != http.StatusUnauthorized || galleriesAs(srv, second) != http.StatusOK {
		t.Errorf("first answers %d, second %d", galleriesAs(srv, first), galleriesAs(srv, second))
	}
}

func TestEnableTwiceKeepsOneProcessOnItsToken(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { enable(t, srv, "quality") })
	}
	wg.Wait()
	run := plugintest.WaitRun(t, folder, 1)
	enable(t, srv, "quality")
	time.Sleep(200 * time.Millisecond)
	if runs := plugintest.Runs(folder); len(runs) != 1 || galleriesAs(srv, run.Env["MONBOORU_TOKEN"]) != http.StatusOK {
		t.Errorf("%d processes, the first one's token answers %d", len(runs), galleriesAs(srv, run.Env["MONBOORU_TOKEN"]))
	}
}

func TestDisableDuringABackoffEndsTheToken(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	run := plugintest.WaitRun(t, folder, 1)
	run.Crash()
	waitForManaged(t, srv, "quality", "restarting (1)")
	disable(t, srv, "quality")
	if ownToken(srv, "quality") != nil || galleriesAs(srv, run.Env["MONBOORU_TOKEN"]) != http.StatusUnauthorized {
		t.Error("the token outlives a Disable between two starts")
	}
	time.Sleep(plugins.BackoffMin + 300*time.Millisecond)
	if runs := plugintest.Runs(folder); len(runs) != 1 || srv.Peers.State("quality") != "stopped" {
		t.Errorf("%d starts, state %s", len(runs), srv.Peers.State("quality"))
	}
}

func TestEnableAndDisableInAnyOrderLeaveTokenAndProcessTogether(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	for range 4 {
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				if i%2 == 0 {
					enable(t, srv, "quality")
				} else {
					disable(t, srv, "quality")
				}
			})
		}
		wg.Wait()
		p, _ := srv.Plugin("quality")
		on := srv.Peers.State("quality") != "stopped"
		if tok := ownToken(srv, "quality"); p.Enabled != on || (tok != nil) != on {
			t.Fatalf("enabled %v, %s, token %+v", p.Enabled, srv.Peers.State("quality"), tok)
		}
	}
	enable(t, srv, "quality")
	deadline := time.Now().Add(10 * time.Second)
	for {
		runs := plugintest.Runs(folder)
		if len(runs) > 0 && runs[len(runs)-1].PID == srv.Peers.PID("quality") {
			if got := galleriesAs(srv, runs[len(runs)-1].Env["MONBOORU_TOKEN"]); got != http.StatusOK {
				t.Errorf("the running process's token answers %d", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the running process never wrote itself down")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAShutdownEndsEveryPluginToken(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)
	srv.Close()
	enable(t, srv, "quality")
	onDisk, err := os.ReadFile(srv.ConfigPath)
	if err != nil || strings.Contains(string(onDisk), "(plugin)") {
		t.Errorf("monbooru.toml keeps the token (%v):\n%s", err, onDisk)
	}
	if srv.Peers.State("quality") != "stopped" || len(plugintest.Runs(folder)) != 1 {
		t.Errorf("a plugin started behind the shutdown: %s", srv.Peers.State("quality"))
	}
	if p, _ := srv.Plugin("quality"); !p.Enabled {
		t.Error("the shutdown turned the plugin off")
	}
}

func TestABootDropsTheTokensOfTheLastOne(t *testing.T) {
	stale, secret := apitoken.New("gone (plugin)", []string{"read"})
	stale.Paired, stale.Class = "gone", apitoken.ClassPlugin
	own, _ := apitoken.New("gone-too (paired)", []string{"read"})
	own.Paired, own.Class = "gone-too", apitoken.ClassPluginPaired
	srv := newTestServerWith(t, false, func(c *config.Config) {
		c.Auth.Tokens = apitoken.List{stale, own}
		c.Plugins = []plugins.PluginConfig{{Name: "gone-too", PeerToken: "x", Contract: 2, Manifest: `{"contract":2}`}}
	})
	if galleriesAs(srv, secret) != http.StatusUnauthorized || ownToken(srv, "gone") != nil {
		t.Error("a token of the last run still opens the API")
	}
	if ownToken(srv, "gone-too") == nil {
		t.Error("a boot took the token of a plugin monbooru does not run")
	}
}

func TestAPairingWhoseApprovalIsGoneEnds(t *testing.T) {
	lost := func(c *config.Config) string {
		tok, secret := apitoken.New("notes (paired)", []string{"read"})
		tok.Paired, tok.Class = "notes", apitoken.ClassPluginPaired

		c.Plugins = []plugins.PluginConfig{{Name: "notes", Version: "0.2", PeerToken: "x"}}
		c.Auth.Tokens = append(c.Auth.Tokens, tok)
		return secret
	}
	ended := func(t *testing.T, srv *Server, secret string) {
		t.Helper()
		if galleriesAs(srv, secret) == http.StatusOK || ownToken(srv, "notes") != nil {
			t.Error("the token still opens the API")
		}
		mustCode(t, send(srv, "POST", "/api/v1/pair/check", "Bearer "+secret, []byte(`{"app":"notes","url":"http://127.0.0.1:1"}`)), http.StatusUnauthorized)
		if row, ok := pluginRowNamed(srv, "notes"); !ok || row.V2 == nil || !row.V2.Lost || !row.V2.Removable || row.SelfManaged {
			t.Errorf("row = %+v %+v", row, row.V2)
		}
		page := do(srv, "GET", "/settings").Body.String()
		wantIn(t, page, "approval lost")
		wantIn(t, page, "Approve it again when it asks.")
	}

	t.Run("at a boot", func(t *testing.T) {
		var secret string
		srv := newTestServerWith(t, false, func(c *config.Config) { secret = lost(c) })
		ended(t, srv, secret)
		again, err := config.File().Load(srv.ConfigPath, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		srv.Close()
		srv = newTestServerWith(t, false, func(c *config.Config) { c.Plugins, c.Auth.Tokens = again.Plugins, again.Auth.Tokens })
		ended(t, srv, secret)
	})

	t.Run("when it checks its pairing", func(t *testing.T) {
		up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer up.Close()
		srv := newTestServer(t)
		var secret string
		editConfig(srv, func(c *config.Config) { secret = lost(c) })
		mustCode(t, send(srv, "POST", "/api/v1/pair/check", "Bearer "+secret, []byte(`{"app":"notes","url":"http://127.0.0.1:1"}`)), http.StatusUnauthorized)
		ended(t, srv, secret)

		mustCode(t, offerAs(srv, `{"app":"notes","url":"`+up.URL+`","contract":2,"peer_token":"mine","manifest":`+selfManifest+`}`), http.StatusOK)
		id := srv.Answer.Pairs.ListPending()[0].ID
		srv.Answer.Pairs.SetState(id, pair.Approved)
		pairStatus(t, srv, id)
		if row := rowOf(t, srv, "notes"); row.V2.Lost || !row.SelfManaged || row.TokenName == "" {
			t.Errorf("paired again: row = %+v %+v", row, row.V2)
		}
	})
}

func hello(srv *Server, secret, base, from string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"base": base, "peer_token": "peer", "version": "1"})
	req := httptest.NewRequest("POST", "/api/v1/plugin/hello", bytes.NewReader(body))
	req.RemoteAddr = from
	req.Header.Set("Authorization", "Bearer "+secret)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

func TestAHelloIsTakenFromItsOwnTokenAndMachineOnly(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite, plugintest.Silent)
	enable(t, srv, "quality")
	secret := plugintest.WaitRun(t, folder, 1).Env["MONBOORU_TOKEN"]
	if p, _ := srv.Plugin("quality"); srv.PluginBase(p) != "" {
		t.Errorf("base before a hello = %q", srv.PluginBase(p))
	}

	const here = "127.0.0.1:40000"
	for _, base := range []string{"", "http://192.168.1.9:7301", "http://example.com:7301", "http://127.0.0.1.example.com", "ftp://127.0.0.1:1", "http://u:p@127.0.0.1:1", "http://127.0.0.1:1/?x=1"} {
		refusedWith(t, hello(srv, secret, base, here), http.StatusBadRequest, monwire.CodeInvalidRequest)
	}
	refusedWith(t, hello(srv, "nonsense", "http://127.0.0.1:1", here), http.StatusUnauthorized, "unauthorized")

	made, madeSecret := apitoken.New("by hand", config.AllScopes)
	paired, pairedSecret := apitoken.New("old (paired)", config.AllScopes)
	paired.Paired = "old"
	selfRun, selfSecret := apitoken.New("self (paired)", config.AllScopes)
	selfRun.Paired, selfRun.Class = "self", apitoken.ClassPluginPaired
	if err := srv.WithConfig(func(c *config.Config) error {
		c.Auth.Tokens = append(c.Auth.Tokens, made, paired, selfRun)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{madeSecret, pairedSecret, selfSecret} {
		refusedWith(t, hello(srv, other, "http://127.0.0.1:1", here), http.StatusForbidden, "no_plugin")
	}

	first := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	at := strings.Replace(first.URL, "127.0.0.1", "localhost", 1)
	mustCode(t, hello(srv, secret, at, here), http.StatusOK)
	if tok := ownToken(srv, "quality"); tok.PeerURL != first.URL {
		t.Errorf("stored %q, want the hello's own host, %q", tok.PeerURL, first.URL)
	}
	refusedWith(t, hello(srv, secret, "http://127.0.0.1:1", here), http.StatusConflict, "already_running")
	first.Close()
	mustCode(t, hello(srv, secret, "http://127.0.0.1:1", "192.0.2.1:40000"), http.StatusOK)
	p, _ := srv.Plugin("quality")
	if got := srv.PluginBase(p); got != "http://127.0.0.1:1" || p.APIURL != "" {
		t.Errorf("base = %q, api_url = %q", got, p.APIURL)
	}

	send(srv, "GET", "/api/v1/galleries", "Bearer "+secret, nil)
	mustCode(t, send(srv, "POST", "/api/v1/pair/check", "Bearer "+secret, []byte(`{"url":"http://192.0.2.1:9"}`)), http.StatusUnauthorized)
	mustCode(t, send(srv, "POST", "/api/v1/pair/remove", "Bearer "+secret, nil), http.StatusUnauthorized)
	if tok := ownToken(srv, "quality"); tok == nil || tok.PeerURL != "http://127.0.0.1:1" {
		t.Errorf("token = %+v after the pairing routes", tok)
	}
}

func checked(t *testing.T, srv *Server, name string) (plugins.Probe, string) {
	t.Helper()
	p, _ := srv.Plugin(name)
	srv.Peers.Check(t.Context(), srv.Conf.Current(), p)
	f, _ := srv.Peers.Fault(name)
	return srv.Peers.ProbeSeed(name), f.Call + ": " + f.Text
}

func TestAPluginsHealthIsAskedWithItsPeerToken(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite, plugintest.Guarded)
	enable(t, srv, "quality")
	run := plugintest.WaitRun(t, folder, 1)
	if probe, fault := checked(t, srv, "quality"); probe.Conn != "ok" || fault != ": " {
		t.Errorf("probe = %+v, fault %q", probe, fault)
	}
	refusedWith(t, hello(srv, run.Env["MONBOORU_TOKEN"], "http://127.0.0.1:1", "127.0.0.1:1"), http.StatusConflict, "already_running")
}

func TestAPluginWithoutHealthIsToldAtItsHello(t *testing.T) {
	var buf syncBuffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite, plugintest.NoHealth)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)
	const why = "quality returned 404 Not Found"
	for deadline := time.Now().Add(5 * time.Second); srv.Peers.ProbeSeed("quality").Conn != "down"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the hello is not followed by a probe")
		}
	}
	checked(t, srv, "quality")
	wantIn(t, do(srv, "GET", "/settings").Body.String(), " health: "+why)
	if n := strings.Count(buf.String(), "plugin quality: GET /health: "+why); n != 1 {
		t.Errorf("%d lines in the log say it, want 1:\n%s", n, buf.String())
	}
}

func TestAPluginThatServesWithoutAHelloSaysSoOnItsRow(t *testing.T) {
	const line = `<div class="plugin-fault">not started yet</div>`
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite, plugintest.Silent)
	enable(t, srv, "quality")
	run := plugintest.WaitRun(t, folder, 1)
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), line)
	before := srv.RowsKey()

	was := web.HelloLate
	web.HelloLate = time.Millisecond
	t.Cleanup(func() { web.HelloLate = was })
	wantIn(t, do(srv, "GET", "/settings").Body.String(), line)
	if srv.RowsKey() == before {
		t.Error("the panel's poll does not learn of it")
	}

	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer up.Close()
	mustCode(t, hello(srv, run.Env["MONBOORU_TOKEN"], up.URL, "127.0.0.1:1"), http.StatusOK)
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), line)
	disable(t, srv, "quality")
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), line)
}

func TestOfTwoHellosAtOnceOneIsTaken(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite, plugintest.Silent)
	enable(t, srv, "quality")
	secret := plugintest.WaitRun(t, folder, 1).Env["MONBOORU_TOKEN"]
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer up.Close()
	codes := make([]int, 6)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i] = hello(srv, secret, up.URL, "127.0.0.1:1").Code })
	}
	wg.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409, 409, 409, 409, 409}) {
		t.Errorf("codes = %v, want one taken", codes)
	}
}

func TestThePluginsTokenStaysOutOfTheLogAndThePages(t *testing.T) {
	var buf syncBuffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	srv := pluginServer(t)
	dir := installPluginFolder(t, srv, "loud", "command = \"./run.sh\"\n"+readWrite,
		"echo \"token $MONBOORU_TOKEN\"\necho \"$MONBOORU_TOKEN\" > token.txt\ncat > /dev/null\n")
	enable(t, srv, "loud")
	secret := waitForFileContent(t, filepath.Join(dir, "token.txt"))
	for range 100 {
		if strings.Contains(buf.String(), "token ***") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	wantIn(t, buf.String(), "token ***")
	wantNotIn(t, buf.String(), secret)
	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, "loud (plugin)")
	wantNotIn(t, page, secret)
	wantNotIn(t, page, ownToken(srv, "loud").TokenHash)
	onDisk, _ := os.ReadFile(srv.ConfigPath)
	wantNotIn(t, string(onDisk), secret)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestATokenThatCannotBeSavedAwayIsGoneAllTheSame(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	secret := plugintest.WaitRun(t, folder, 1).Env["MONBOORU_TOKEN"]
	dir := filepath.Dir(srv.ConfigPath)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if f, err := os.Create(filepath.Join(dir, "probe")); err == nil {
		_ = f.Close()
		t.Skip("this user writes to a read-only folder")
	}
	w := postForm(t, srv, "/settings/plugins/quality/stop", url.Values{})
	wantIn(t, w.Body.String(), "quality is stopped, but that could not be saved")
	if galleriesAs(srv, secret) != http.StatusUnauthorized || srv.Peers.State("quality") != "stopped" {
		t.Errorf("token answers %d, plugin %s", galleriesAs(srv, secret), srv.Peers.State("quality"))
	}
}

func TestRevokingAPluginsTokenTurnsThePluginOff(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	plugintest.WaitRun(t, folder, 1)
	tok := ownToken(srv, "quality")
	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, "This turns the plugin off. Enable gives it a new token.")
	wantNotIn(t, page, "removes the pairing with quality")
	wantIn(t, do(srv, "GET", "/settings/auth/tokens/"+tok.ID+"/privileges").Body.String(), "Managed by the plugin quality.")
	wantIn(t, postForm(t, srv, "/settings/auth/tokens/"+tok.ID+"/privileges", url.Values{"scope": {"read", "delete"}}).Body.String(), "managed by the plugin quality")
	if got := ownToken(srv, "quality").Scopes; !slices.Equal(got, []string{"read", "write"}) {
		t.Errorf("scopes = %v", got)
	}

	wantIn(t, sendForm(t, srv, "DELETE", "/settings/auth/tokens/"+tok.ID, url.Values{}).Body.String(), "Token revoked, quality is off.")
	if p, _ := srv.Plugin("quality"); p.Enabled || srv.Peers.State("quality") != "stopped" || ownToken(srv, "quality") != nil {
		t.Errorf("block = %+v, %s", p, srv.Peers.State("quality"))
	}
}

func serve(srv *Server, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	return w
}

func newRecorder(t *testing.T, got chan<- string) string {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings" {
			body, _ := io.ReadAll(r.Body)
			got <- r.Header.Get("Authorization") + " " + string(body)
		}
	}))
	t.Cleanup(up.Close)
	return up.URL
}

func TestTheRowSaysWhyAPluginCannotStartOrKeepsCrashing(t *testing.T) {
	srv := pluginServer(t)
	installPluginFolder(t, srv, "nothing", "contract = 2\ncommand = \"./x\"\n", "")
	installPluginFolder(t, srv, "crashy", "contract = 2\ncommand = \"./run.sh\"\n", "echo panic: deliberate crash\nexit 3\n")
	installPluginFolder(t, srv, "oldone", "command = \"./run.sh\"\n", "echo bye\nexit 2\n")
	enable(t, srv, "nothing")
	enable(t, srv, "crashy")
	mustCode(t, postForm(t, srv, "/settings/plugins/oldone/start", url.Values{}), http.StatusOK)
	for _, name := range []string{"nothing", "crashy", "oldone"} {
		waitForManaged(t, srv, name, "restarting (1)")
	}
	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, `start: fork/exec `+filepath.Join(srv.PluginsDir(), "nothing", "x")+`: no such file or directory</div>`)
	wantIn(t, page, `run: exit status 3: panic: deliberate crash</div>`)
	wantIn(t, page, `run: exit status 2: bye</div>`)
	disable(t, srv, "crashy")
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), "deliberate crash</div>")
}

func TestAPluginTurnsOnTheEventsItHearsAndItsRowSaysHowFarItRead(t *testing.T) {
	srv := pluginServer(t)
	cx := srv.Active()
	types := func() string {
		on, err := db.QueryStrings(cx.DB.Read, `SELECT type FROM event_types_on ORDER BY type`)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(on, " ")
	}
	if got := types(); got != "" {
		t.Fatalf("types on before any plugin: %s", got)
	}
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", "contract = 2\ngrants = [\"read\"]\nevents = [\"image.added\", \"image.deleted\"]\n")
	enable(t, srv, "quality")
	run := plugintest.WaitRun(t, folder, 1)
	if got := types(); got != "image.added image.deleted" {
		t.Fatalf("types on with it enabled: %s", got)
	}

	if got := rowOf(t, srv, "quality").V2.Events; got != nil {
		t.Errorf("lag before it read: %v", got)
	}
	read := func() {
		t.Helper()
		mustCode(t, send(srv, "GET", "/api/v1/events?gallery="+cx.Name+"&after=0", "Bearer "+run.Env["MONBOORU_TOKEN"], nil), http.StatusOK)
	}
	read()
	if got := rowOf(t, srv, "quality").V2.Events; len(got) != 1 || got[0] != cx.Name+" up to date" {
		t.Errorf("lag once read: %v", got)
	}
	if err := cx.DB.SetEventTypes(plugins.Host().Events); err != nil {
		t.Fatal(err)
	}
	seedMergeTarget(t, srv, cx.Name)
	added := rowsIn(t, cx, `SELECT COUNT(*) FROM events WHERE type = 'image.added'`)
	if got := rowOf(t, srv, "quality").V2.Events; len(got) != 1 || got[0] != fmt.Sprintf("%s %d behind", cx.Name, added) {
		t.Errorf("lag: %v, want the %d images added alone", got, added)
	}
	if late := rowOf(t, srv, "quality").V2.Late; late != nil {
		t.Errorf("late before a minute: %v", late)
	}
	defer func(was time.Duration) { web.EventsLate = was }(web.EventsLate)
	web.EventsLate = -time.Minute
	wantIn(t, do(srv, "GET", "/settings").Body.String(), fmt.Sprintf(`<div class="plugin-fault">behind on its events: %s %d</div>`, cx.Name, added))
	read()
	if got := rowOf(t, srv, "quality").V2.Events; len(got) != 1 || got[0] != cx.Name+" up to date" {
		t.Errorf("lag once read again: %v", got)
	}

	disable(t, srv, "quality")
	if got := types(); got != "" {
		t.Errorf("types on once disabled: %s", got)
	}
}

func TestAPluginRowSaysWhatItDoesInAFewWords(t *testing.T) {
	srv := newTestServer(t)
	plugintest.Write(t, srv.PluginsDir(), "quality", readWrite+
		"description = \"Scores how sharp each image is.\"\nevents = [\"image.added\", \"image.replaced\"]\n"+
		"[[slot]]\nid = \"box\"\nslot = \"detail-panel\"\nlabel = \"Quality\"\npath = \"/box\"\n"+
		"[[slot]]\nid = \"score\"\nslot = \"detail-actions\"\nlabel = \"Rescore\"\nmode = \"relay\"\npath = \"/score\"\n"+
		"[[slot]]\nid = \"status\"\nslot = \"status\"\npath = \"/status\"\n")
	row := rowOf(t, srv, "quality")
	if row.V2.Description != "Scores how sharp each image is." {
		t.Errorf("description = %q", row.V2.Description)
	}
	if got := strings.Join(row.V2.Summary, " · "); got != "may read and edit the library · reacts to 2 events · shows in 3 places" {
		t.Errorf("summary = %q", got)
	}
	want := []plugins.ShownAt{{Name: "image page", Items: []string{"Quality (box)", "Rescore"}}, {Name: "footer", Items: []string{"status"}}}
	if got := row.V2.Asks.Places; !reflect.DeepEqual(got, want) {
		t.Errorf("places = %+v, want %+v", got, want)
	}
}
