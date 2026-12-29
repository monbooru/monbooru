package web

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

func healthPeer(t *testing.T) *httptest.Server {
	t.Helper()
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func offerFrom(t *testing.T, srv *Server, remote, body string, headers ...[2]string) (string, pair.State) {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/v1/pair/request", strings.NewReader(body))
	req.RemoteAddr = remote
	for _, h := range headers {
		if h[0] == "Host" {
			req.Host = h[1]
			continue
		}
		req.Header.Set(h[0], h[1])
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	var out map[string]string
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if rr.Code != http.StatusOK || out["status"] != "pending" {
		t.Fatalf("offer answered %d %v, want 200 and pending as ever", rr.Code, out)
	}
	got, _ := srv.Answer.Pairs.Get(out["request_id"])
	return out["request_id"], got.State
}

func TestPairWindowApprovesMonloaderAndAWorkerOnArrival(t *testing.T) {
	for _, app := range []string{"monloader", "monworker"} {
		t.Run(app, func(t *testing.T) {
			p := healthPeer(t)
			srv := newTestServer(t)
			srv.Answer.Window.Open(link.WindowLength)

			id, st := offerFrom(t, srv, "127.0.0.1:50000", `{"app":"`+app+`","url":"`+p.URL+`","requested_scopes":["read","write"],"peer_token":"sek","version":"1.15.0"}`)
			if st != pair.Approved {
				t.Fatalf("state = %q, want approved on arrival", st)
			}
			if len(srv.Answer.Pairs.ListPending()) != 0 {
				t.Error("an approved offer still shows as a card")
			}
			if len(srv.Answer.Window.List()) != 0 {
				t.Error("the trace lists a pairing before its token was claimed")
			}
			if _, out := pairStatus(t, srv, id); len(out["token"]) != 32 || !srv.PairedWith(pairedKey(app)) {
				t.Fatalf("claim = %v, want the token minted on the claim", out)
			}
			made := srv.Answer.Window.List()
			if len(made) != 1 || made[0].App != pairedKey(app) || made[0].Source != "127.0.0.1" || made[0].Version != "1.15.0" {
				t.Errorf("trace = %+v, want one %s pairing from 127.0.0.1", made, app)
			}
		})
	}
}

func TestPairWindowLeavesOffersOnACard(t *testing.T) {
	cases := []struct {
		name, app, remote string
		headers           [][2]string
		prepare           func(*Server)
	}{
		{name: "a plugin", app: "monedit", remote: "127.0.0.1:50000"},
		{name: "the window closed", app: "monloader", remote: "127.0.0.1:50000", prepare: func(s *Server) { s.Answer.Window.Close() }},
		{name: "the window expired", app: "monloader", remote: "127.0.0.1:50000", prepare: func(s *Server) { s.Answer.Window.Open(-time.Second) }},
		{name: "a public source", app: "monloader", remote: "203.0.113.5:50000"},
		{name: "a forwarded hop", app: "monloader", remote: "127.0.0.1:50000", headers: [][2]string{{"X-Forwarded-For", "192.168.1.9"}}},
		{name: "a Forwarded header", app: "monloader", remote: "192.168.1.9:50000", headers: [][2]string{{"Forwarded", "for=192.168.1.9"}}},
		{name: "an X-Real-IP header", app: "monloader", remote: "192.168.1.9:50000", headers: [][2]string{{"X-Real-IP", "192.168.1.9"}}},
		{name: "a monloader already paired", app: "monloader", remote: "127.0.0.1:50000", prepare: func(s *Server) { pairPeer(s, "monloader") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := healthPeer(t)
			srv := newTestServer(t)
			srv.Answer.Window.Open(link.WindowLength)

			editConfig(srv, func(c *config.Config) {
				c.Monloader.APIURL = p.URL
				c.Plugins = append(c.Plugins, plugins.PluginConfig{Name: "monedit", APIURL: p.URL})
			})
			if tc.prepare != nil {
				tc.prepare(srv)
			}
			_, st := offerFrom(t, srv, tc.remote, `{"app":"`+tc.app+`","url":"`+p.URL+`","peer_token":"sek"}`, tc.headers...)
			if st != pair.Pending {
				t.Errorf("state = %q, want pending on a card", st)
			}
		})
	}
}

func TestPairWindowWaitsForAClickWhenThePeerIsUnreachable(t *testing.T) {
	srv := newTestServer(t)
	srv.Answer.Window.Open(link.WindowLength)
	if _, st := offerFrom(t, srv, "127.0.0.1:50000", `{"app":"monloader","url":"http://127.0.0.1:1","peer_token":"sek"}`); st != pair.Pending {
		t.Errorf("state = %q, want pending", st)
	}
}

func TestAnUnreachableWorkerIsLoggedUnderItsName(t *testing.T) {
	srv := newTestServer(t)
	srv.Answer.Window.Open(link.WindowLength)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	offerFrom(t, srv, "127.0.0.1:50000", `{"app":"monworker","label":"gpu-box","url":"http://127.0.0.1:1","peer_token":"sek"}`)
	wantIn(t, buf.String(), "pairing: monworker:gpu-box is unreachable at")
}

func TestPairWindowButtonOpensAndClosesIt(t *testing.T) {
	srv := newTestServer(t)
	wantIn(t, do(srv, "GET", "/settings").Body.String(), "Accept pairings for 10 minutes")

	body := postForm(t, srv, "/settings/plugins/pair/window", url.Values{"open": {"1"}}).Body.String()
	wantIn(t, body, `<span class="status-badge status-warn">open</span>`)
	wantIn(t, body, "Closes in 10:00")
	wantNotIn(t, body, "Accept pairings")
	wantIn(t, do(srv, "GET", "/settings").Body.String(), "Closes in 10:00")

	body = postForm(t, srv, "/settings/plugins/pair/window", url.Values{"open": {"0"}}).Body.String()
	wantIn(t, body, "Approves monloader, which can then install from the registry, and workers automatically.")
	wantNotIn(t, body, "Closes in")
	wantIn(t, do(srv, "GET", "/settings").Body.String(), "Accept pairings for 10 minutes")
}

func TestPairedWithoutAClickIsListedWithRevoke(t *testing.T) {
	p := healthPeer(t)
	srv := newTestServer(t)
	srv.Answer.Window.Open(link.WindowLength)
	id, _ := offerFrom(t, srv, "127.0.0.1:50000", `{"app":"monloader","url":"`+p.URL+`","requested_scopes":["read","write"],"peer_token":"sek","version":"1.15.0"}`)
	pairStatus(t, srv, id)

	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, "<th>Paired automatically</th>")
	wantIn(t, page, `<td data-label="Source">127.0.0.1</td>`)
	wantIn(t, page, `<td data-label="Scopes">read write</td>`)
	wantIn(t, page, `hx-post="/settings/plugins/monloader/remove"`)
	wantIn(t, page, ">Revoke</button>")

	rr := httptest.NewRecorder()
	srv.PluginPairRemove(rr, pluginRemoveRequest("monloader"))
	if srv.PairedWith("monloader") || len(srv.Answer.Window.List()) != 0 {
		t.Fatalf("revoke left paired=%v trace=%+v", srv.PairedWith("monloader"), srv.Answer.Window.List())
	}
	wantIn(t, rr.Body.String(), `id="plugin-pairing" hx-get=`)
	wantNotIn(t, rr.Body.String(), "Paired automatically")
}

func TestAClickedPairingLeavesTheTrace(t *testing.T) {
	p := healthPeer(t)
	srv := newTestServer(t)
	srv.Answer.Window.Open(link.WindowLength)
	id, _ := offerFrom(t, srv, "127.0.0.1:50000", `{"app":"monloader","url":"`+p.URL+`","peer_token":"sek"}`)
	pairStatus(t, srv, id)

	srv.Answer.Window.Close()
	id, st := offerFrom(t, srv, "127.0.0.1:50000", `{"app":"monloader","url":"`+p.URL+`","peer_token":"sek2"}`)
	if st != pair.Pending {
		t.Fatalf("re-pair state = %q, want a card", st)
	}
	pairApprove(srv, id)
	pairStatus(t, srv, id)
	if len(srv.Answer.Window.List()) != 0 {
		t.Errorf("trace = %+v, want the clicked re-pair to replace it", srv.Answer.Window.List())
	}
}

func TestNavSaysAppsPairedAutomaticallyUntilSettingsIsOpened(t *testing.T) {
	p := healthPeer(t)
	srv := newTestServer(t)
	srv.Answer.Window.Open(link.WindowLength)
	wantIn(t, do(srv, "GET", "/").Body.String(), `<a id="auto-pair-notice" class="pair-notice" href="/settings#plugins" hidden></a>`)

	id, _ := offerFrom(t, srv, "127.0.0.1:50000", `{"app":"monloader","url":"`+p.URL+`","peer_token":"sek"}`)
	pairStatus(t, srv, id)
	poll := do(srv, "GET", "/internal/job/status").Body.String()
	wantIn(t, poll, `<a id="auto-pair-notice" class="pair-notice" href="/settings#plugins" hx-swap-oob="true"`)
	wantIn(t, poll, "[! monloader paired automatically]")
	key := srv.PairNotice().Key() + srv.autoPairNotice().Key()
	wantNotIn(t, do(srv, "GET", "/internal/job/status?pair="+url.QueryEscape(key)).Body.String(), `id="auto-pair-notice"`)

	id, _ = offerFrom(t, srv, "127.0.0.1:50000", `{"app":"monworker","url":"`+p.URL+`","peer_token":"w"}`)
	pairStatus(t, srv, id)
	wantIn(t, do(srv, "GET", "/").Body.String(), "[! 2 apps paired automatically]")

	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, `<a id="auto-pair-notice" class="pair-notice" href="/settings#plugins" hidden></a>`)
	wantIn(t, page, "Paired automatically")
	wantIn(t, do(srv, "GET", "/").Body.String(), `<a id="auto-pair-notice" class="pair-notice" href="/settings#plugins" hidden></a>`)
}

func TestThePanelPollMarksTheAutomaticPairingsSeen(t *testing.T) {
	p := healthPeer(t)
	srv := newTestServer(t)
	srv.Answer.Window.Open(link.WindowLength)
	id, _ := offerFrom(t, srv, "127.0.0.1:50000", `{"app":"monloader","url":"`+p.URL+`","peer_token":"sek"}`)
	pairStatus(t, srv, id)
	wantIn(t, do(srv, "GET", "/").Body.String(), "[! monloader paired automatically]")

	wantIn(t, do(srv, "GET", "/internal/plugins/pairing?paired=").Body.String(), "<th>Paired automatically</th>")
	wantIn(t, do(srv, "GET", "/").Body.String(), `<a id="auto-pair-notice" class="pair-notice" href="/settings#plugins" hidden></a>`)
}

func newInstallServer(t *testing.T, mutate func(*config.Config)) *Server {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Paths.DataPath = filepath.Join(dir, "data")
	cfg.Galleries[0].GalleryPath = filepath.Join(dir, "gallery")
	mustMkdirAll(t, cfg.Galleries[0].GalleryPath, 0o755)
	cfg.Galleries[0].DBPath = filepath.Join(cfg.Paths.DataPath, "default", "monbooru.db")
	cfg.Galleries[0].ThumbnailsPath = filepath.Join(cfg.Paths.DataPath, "default", "thumbnails")
	cfg.Gallery.WatchEnabled = false
	if mutate != nil {
		mutate(cfg)
	}
	path := filepath.Join(dir, "monbooru.toml")
	srv, err := NewServer(persisted(cfg, path), path, jobs.NewManager(), testProfile, "")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func windowOpen(srv *Server) bool {
	var p link.Panel
	srv.Answer.Window.Fill(&p, func(link.Auto) link.Revoke { return link.Revoke{} })
	return p.WindowSecs > 0
}

func TestPairWindowOpensByItselfOnANewInstall(t *testing.T) {
	if !windowOpen(newInstallServer(t, nil)) {
		t.Error("a new install opened no window")
	}
	withPassword := newInstallServer(t, func(c *config.Config) { c.Auth.PasswordHash = "$2a$10$abcdefghijklmnopqrstuv" })
	if windowOpen(withPassword) {
		t.Error("a config that arrives with a password opened the window")
	}
	paired := newInstallServer(t, func(c *config.Config) {
		tok, _ := apitoken.New("monloader (paired)", config.AllScopes)
		tok.Paired = "monloader"
		c.Auth.Tokens = append(c.Auth.Tokens, tok)
	})
	if windowOpen(paired) {
		t.Error("a config that arrives paired opened the window")
	}
	if windowOpen(newTestServer(t)) {
		t.Error("a library that already existed opened the window")
	}
}

func TestDesktopApprovesAnOfferFromThisMachineAtAnyTime(t *testing.T) {
	local := [2]string{"Host", "127.0.0.1:8455"}
	cases := []struct {
		name    string
		app     string
		desktop bool
		repair  bool
		headers [][2]string
		want    pair.State
	}{
		{"monloader", "monloader", true, false, [][2]string{local}, pair.Approved},
		{"a worker", "monworker", true, false, [][2]string{local}, pair.Approved},
		{"a re-pair of monloader", "monloader", true, true, [][2]string{local}, pair.Approved},
		{"a plugin", "monedit", true, false, [][2]string{local}, pair.Pending},
		{"a server", "monloader", false, false, [][2]string{local}, pair.Pending},
		{"a proxied hop", "monloader", true, false, [][2]string{local, {"Via", "1.1 proxy"}}, pair.Pending},
		{"a LAN Host", "monloader", true, false, [][2]string{{"Host", "192.168.1.5:8455"}}, pair.Pending},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := healthPeer(t)
			srv := newTestServerWith(t, false, func(c *config.Config) {
				c.SetupDone = true

				c.Server.BaseURL = "http://192.168.1.5:8455"
			})
			srv.Desktop = tc.desktop
			if tc.repair {
				pairPeer(srv, pairedKey(tc.app))
			}
			id, st := offerFrom(t, srv, "127.0.0.1:50000", `{"app":"`+tc.app+`","url":"`+p.URL+`","peer_token":"sek"}`, tc.headers...)
			if st != tc.want {
				t.Fatalf("state = %q, want %q", st, tc.want)
			}
			if tc.want != pair.Approved {
				return
			}
			claim := httptest.NewRequest("GET", "/api/v1/pair/status?id="+id, nil)
			claim.Host = "127.0.0.1:8455"
			srv.Handler().ServeHTTP(httptest.NewRecorder(), claim)
			if made := srv.Answer.Window.List(); len(made) != 1 || made[0].App != pairedKey(tc.app) {
				t.Errorf("trace = %+v, want the %s pairing listed", made, tc.app)
			}
		})
	}
}

func pairedKey(app string) string {
	if app == monwire.AppMonworker {
		return peer.WorkerKey(app)
	}
	return app
}

func TestAWorkerPairedAutomaticallyIsNamedAndLeadsToItsBlock(t *testing.T) {
	p := healthPeer(t)
	srv := newTestServer(t)
	srv.Answer.Window.Open(link.WindowLength)
	id, _ := offerFrom(t, srv, "127.0.0.1:50000", `{"app":"monworker","label":"gpu-box","url":"`+p.URL+`","peer_token":"w"}`)
	pairStatus(t, srv, id)
	body := do(srv, "GET", "/").Body.String()
	wantIn(t, body, "[! gpu-box paired automatically]")
	wantIn(t, body, `<a id="auto-pair-notice" class="pair-notice" href="/settings#workers"`)
}

func TestOpeningTheWindowApprovesWhatAlreadyWaits(t *testing.T) {
	p := healthPeer(t)
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) {
		c.Plugins = append(c.Plugins, plugins.PluginConfig{Name: "monedit", APIURL: p.URL})
	})
	offer := func(app, label, at, remote string, headers ...[2]string) string {
		id, st := offerFrom(t, srv, remote, `{"app":"`+app+`","label":"`+label+`","url":"`+at+`","peer_token":"sek","version":"1.15.0"}`, headers...)
		if st != pair.Pending {
			t.Fatalf("%s %s: state = %q with the window closed, want pending", app, label, st)
		}
		return id
	}
	pairPeer(srv, "monworker:old")
	monloader := offer("monloader", "", p.URL, "127.0.0.1:50000")
	worker := offer("monworker", "nas", p.URL, "127.0.0.1:50001")
	waits := map[string]string{
		"a plugin":           offer("monedit", "", p.URL, "127.0.0.1:50000"),
		"a forwarded worker": offer("monworker", "attic", p.URL, "127.0.0.1:50000", [2]string{"X-Forwarded-For", "192.168.1.9"}),
		"a public worker":    offer("monworker", "far", p.URL, "203.0.113.5:50000"),
		"an unreachable one": offer("monworker", "ghost", "http://127.0.0.1:1", "127.0.0.1:50000"),
		"a re-pair":          offer("monworker", "old", p.URL, "127.0.0.1:50000"),
	}

	postForm(t, srv, "/settings/plugins/pair/window", url.Values{"open": {"1"}})

	for name, id := range waits {
		if got, _ := srv.Answer.Pairs.Get(id); got.State != pair.Pending {
			t.Errorf("%s: state = %q, want still pending on its card", name, got.State)
		}
	}
	for app, id := range map[string]string{"monloader": monloader, "monworker:nas": worker} {
		if got, _ := srv.Answer.Pairs.Get(id); got.State != pair.Approved {
			t.Fatalf("%s: state = %q, want approved when the window opened", app, got.State)
		}
		if _, out := pairStatus(t, srv, id); len(out["token"]) != 32 || !srv.PairedWith(app) {
			t.Fatalf("%s: claim = %v, want its token", app, out)
		}
	}
	if made := srv.Answer.Window.List(); len(made) != 2 {
		t.Errorf("trace = %+v, want monloader and nas listed as paired automatically", made)
	}
}

func TestTheAutoPairNoticeCutsALongWorkerName(t *testing.T) {
	n := link.AutoNotice{Items: []link.Auto{{App: "monworker:workstation-with-a-very-long-nam", Label: "workstation-with-a-very-long-nam"}}}
	if got, want := n.Text(), "workstation-w... paired automatically"; got != want {
		t.Fatalf("Text() = %q, want %q", got, want)
	}
}
