package web

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/plugins/plugintest"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/pairing"
)

const selfManifest = `{"contract":2,"version":"0.2.0","grants":["read","infer"],"models":["m"],"events":["image.added"],
	"slot":[{"id":"page","slot":"nav","label":"Notes","path":"/"},{"id":"box","slot":"tag-panel","label":"Notes of a tag","path":"/t/{tag}"}],
	"settings":{"word":{"type":"text","label":"Word"}}}`

func offerAs(srv *Server, body string) *httptest.ResponseRecorder {
	return send(srv, "POST", "/api/v1/pair/request", "", []byte(body))
}

func TestAnOfferUnderAManagedContract2NameIsRefused(t *testing.T) {
	srv := newTestServer(t)
	plugintest.Write(t, srv.pluginsDir(), "quality", readWrite)
	plugintest.Write(t, srv.pluginsDir(), "broken", "contract = 2\ngrants = [\"root\"]\n")
	plugintest.Write(t, srv.pluginsDir(), "old", "contract = 1\n")
	for body, want := range map[string]int{
		`{"app":"quality","url":"http://p:1"}`:                                              http.StatusConflict,
		`{"app":"Quality","url":"http://p:1","contract":1}`:                                 http.StatusConflict,
		`{"app":"quality","url":"http://p:1","contract":2,"manifest":` + selfManifest + `}`: http.StatusConflict,
		`{"app":"broken","url":"http://p:1"}`:                                               http.StatusConflict,
		`{"app":"old","url":"http://p:1","contract":2,"manifest":` + selfManifest + `}`:     http.StatusConflict,
		`{"app":"old","url":"http://p:1","contract":1}`:                                     http.StatusOK,
	} {
		w := offerAs(srv, body)
		if want == http.StatusConflict {
			refusedWith(t, w, want, "managed_plugin")
			continue
		}
		mustCode(t, w, want)
	}
	if pending := srv.pairs.ListPending(); len(pending) != 1 || pending[0].App != "old" {
		t.Errorf("pending = %+v, want no card for a plugin monbooru runs", pending)
	}
}

const selfManifestTOML = `
command = "./notes"
args = ["--serve"]
contract = 2
version = "0.2.0"
grants = ["read", "infer"]
models = ["m"]
events = ["image.added"]

[[slot]]
id = "page"
slot = "nav"
label = "Notes"
path = "/"

[[slot]]
id = "box"
slot = "tag-panel"
label = "Notes of a tag"
path = "/t/{tag}"

[settings.word]
type = "text"
label = "Word"
`

func TestAContract2OfferSendsItsManifestAsAnObjectOrAsPluginTOML(t *testing.T) {
	srv := newTestServer(t)
	text, err := json.Marshal(selfManifestTOML)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, manifest := range []string{selfManifest, string(text)} {
		mustCode(t, offerAs(srv, `{"app":"notes","url":"http://p:1","contract":2,"manifest":`+manifest+`}`), http.StatusOK)
		req := srv.pairs.ListPending()[0]
		kept = append(kept, fmt.Sprint(req.Manifest, req.Scopes, req.Version))
	}
	if kept[0] != kept[1] || strings.Contains(kept[1], "serve") {
		t.Errorf("as an object %s\nas a text   %s", kept[0], kept[1])
	}
}

func TestAContract2OfferIsRefusedForWhatItsManifestSays(t *testing.T) {
	srv := newTestServer(t)
	for name, body := range map[string]string{
		"no manifest":              `{"app":"notes","url":"http://p:1","contract":2}`,
		"an unknown grant":         `{"app":"notes","url":"http://p:1","contract":2,"manifest":{"contract":2,"grants":["root"]}}`,
		"contract 1 in it":         `{"app":"notes","url":"http://p:1","contract":2,"manifest":{"contract":1}}`,
		"no object":                `{"app":"notes","url":"http://p:1","contract":2,"manifest":["x"]}`,
		"no TOML":                  `{"app":"notes","url":"http://p:1","contract":2,"manifest":"x"}`,
		"an unknown grant in TOML": `{"app":"notes","url":"http://p:1","contract":2,"manifest":"contract = 2\ngrants = [\"root\"]"}`,
		"contract 1 in TOML":       `{"app":"notes","url":"http://p:1","contract":2,"manifest":"command = \"./notes\""}`,
	} {
		t.Run(name, func(t *testing.T) {
			refusedWith(t, offerAs(srv, body), http.StatusBadRequest, pairing.CodeInvalidRequest)
		})
	}
	refusedWith(t, offerAs(srv, `{"app":"notes","url":"http://p:1","contract":3,"manifest":{"contract":3}}`), http.StatusConflict, "contract_unsupported")
}

func TestASelfManagedContract2OfferDrawsItsManifestAndKeepsItsToken(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer up.Close()
	srv := newTestServer(t)
	body := `{"app":"notes","url":"` + up.URL + `","contract":2,"peer_token":"mine","requested_scopes":["delete"],
		"buttons":[{"slot":"no such slot"}],"manifest":` + selfManifest + `}`
	req := httptest.NewRequest("POST", "/api/v1/pair/request", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1"
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	mustCode(t, w, http.StatusOK)

	card := do(srv, "GET", "/internal/plugins/pairing").Body.String()
	for _, want := range []string{"read the library; run models on your workers", ">m<", "images added", "&#34;Notes&#34;, page in the top menu; &#34;Notes of a tag&#34;, box on the tag page",
		"Its pages run inside monbooru with your session."} {
		wantIn(t, card, want)
	}
	id := srv.pairs.ListPending()[0].ID
	pairApprove(srv, id)
	_, st := pairStatus(t, srv, id)
	tok := ownToken(srv, "notes")
	if tok == nil || tok.Class != apitoken.ClassPluginPaired || !slices.Equal(tok.Scopes, []string{"read"}) || tok.Name != "notes (paired)" {
		t.Fatalf("token = %+v", tok)
	}

	again, err := config.LoadWithDefaults(srv.configPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	srv = newTestServerWith(t, false, func(c *config.Config) { c.Plugins, c.Auth.Tokens = again.Plugins, again.Auth.Tokens })
	if p, _ := srv.plugin("notes"); srv.pluginBase(p) != up.URL {
		t.Errorf("base = %q, want the offer's callback", srv.pluginBase(p))
	}
	if code := galleriesAs(srv, st["token"]); code != http.StatusOK {
		t.Errorf("after a restart the token answers %d", code)
	}
	p, _ := srv.plugin("notes")
	m, ok := p.Approved()
	if !ok || len(m.Slots) != 2 || m.Slots[1].Slot != "tag-panel" || len(m.Settings) != 1 || p.PeerToken != "mine" || len(p.Buttons) != 0 {
		t.Errorf("approved = %+v %v, block %+v", m, ok, p)
	}

	mustCode(t, offerAs(srv, `{"app":"notes","url":"`+up.URL+`","peer_token":"new"}`), http.StatusOK)
	id = srv.pairs.ListPending()[0].ID
	srv.pairs.SetState(id, pairing.Approved)
	pairStatus(t, srv, id)
	if p, _ := srv.plugin("notes"); p.Contract != 0 || p.Manifest != "" || ownToken(srv, "notes").Class != "" {
		t.Errorf("block = %+v", p)
	}
}

func TestAnOfferIsApprovedOnTheHealthItsPeerTokenOpens(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mine" {
			http.Error(w, "no", http.StatusUnauthorized)
		}
	}))
	defer up.Close()
	srv := newTestServer(t)
	for token, want := range map[string]pairing.State{"other": pairing.Pending, "mine": pairing.Approved} {
		req := httptest.NewRequest("POST", "/api/v1/pair/request", strings.NewReader(
			`{"app":"notes","url":"`+up.URL+`","contract":2,"peer_token":"`+token+`","manifest":`+selfManifest+`}`))
		req.RemoteAddr = "127.0.0.1:1"
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		mustCode(t, w, http.StatusOK)
		id := srv.pairs.ListPending()[0].ID
		page := pairApprove(srv, id).Body.String()
		offer, _ := srv.pairs.Get(id)
		if said := strings.Contains(page, "notes returned 401 Unauthorized to GET /health at "+up.URL); offer.State != want || said != (want == pairing.Pending) {
			t.Errorf("with %q: %s, the reason shown %v, want %s", token, offer.State, said, want)
		}
		srv.pairs.DropPending("notes")
	}
}

func TestTheCardSaysWhatThePluginIsAndWhatIsLeftOut(t *testing.T) {
	srv := newTestServer(t)
	manifest := `{"contract":2,"description":"Notes <b>on</b> images.","events":["image.sung"],"slot":[{"id":"a","slot":"sidebar"}]}`
	mustCode(t, offerAs(srv, `{"app":"notes","url":"http://p:1","contract":2,"manifest":`+manifest+`}`), http.StatusOK)
	card := do(srv, "GET", "/internal/plugins/pairing").Body.String()
	for _, want := range []string{"Notes &lt;b&gt;on&lt;/b&gt; images.", ">ignored<", "unknown event &#34;image.sung&#34; left out", "unknown slot &#34;sidebar&#34; left out"} {
		wantIn(t, card, want)
	}
}

func TestAnOfferUnderTheNameOfAPluginThatIsGoneGetsNoSecret(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer up.Close()
	const manifest = `{"contract":2,"settings":{"key":{"type":"secret","label":"Key"},"word":{"type":"text","label":"Word"}}}`
	const note = "has settings from before"
	contract1 := `{"app":"notes","url":"` + up.URL + `"}`
	contract2 := `{"app":"notes","url":"` + up.URL + `","contract":2,"manifest":` + manifest + `}`
	for name, tc := range map[string]struct {
		paired bool
		offers []string
		said   bool
		want   map[string]any
	}{
		"gone":                     {false, []string{contract2}, true, map[string]any{"word": "w"}},
		"a re-pair":                {true, []string{contract2}, false, map[string]any{"word": "w", "key": "sesame"}},
		"gone, contract 1 between": {false, []string{contract1, contract2}, false, map[string]any{}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newTestServerWith(t, false, func(c *config.Config) {
				c.Plugins = []config.PluginConfig{{Name: "notes", Contract: 2, Manifest: manifest, Settings: map[string]any{"key": "sesame", "word": "w"}}}
				if tc.paired {
					c.Auth.Tokens = apitoken.List{{ID: "n", Name: "notes (paired)", Paired: "notes", Class: apitoken.ClassPluginPaired}}
				}
			})
			var card string
			for _, offer := range tc.offers {
				r := httptest.NewRequest("POST", "/api/v1/pair/request", strings.NewReader(offer))
				r.RemoteAddr = "127.0.0.1:1"
				mustCode(t, serve(srv, r), http.StatusOK)
				card = do(srv, "GET", "/internal/plugins/pairing").Body.String()
				id := srv.pairs.ListPending()[0].ID
				pairApprove(srv, id)
				if code, st := pairStatus(t, srv, id); code != http.StatusOK || st["token"] == "" {
					t.Fatalf("claim = %d %v", code, st)
				}
			}
			if strings.Contains(card, note) != tc.said {
				t.Errorf("the card = %s", card)
			}
			if p, _ := srv.plugin("notes"); !maps.Equal(p.Settings, tc.want) {
				t.Errorf("settings = %v, want %v", p.Settings, tc.want)
			}
		})
	}
}

func TestAnOfferOlderThanTheFolderCannotTakeItsToken(t *testing.T) {
	srv := pluginServer(t)
	offer := func(name string) string {
		mustCode(t, offerAs(srv, `{"app":"`+name+`","url":"http://p:1","peer_token":"theirs"}`), http.StatusOK)
		return srv.pairs.ListPending()[0].ID
	}
	approved := offer("quality")
	srv.pairs.SetState(approved, pairing.Approved)
	offer("quality")
	folder := plugintest.Write(t, srv.pluginsDir(), "quality", readWrite)
	enable(t, srv, "quality")
	run := plugintest.WaitRun(t, folder, 1)
	if pending := srv.pairs.ListPending(); len(pending) != 0 {
		t.Errorf("pending = %+v", pending)
	}
	if code, st := pairStatus(t, srv, approved); code == http.StatusOK || st["token"] != "" {
		t.Errorf("claim = %d %v", code, st)
	}
	p, _ := srv.plugin("quality")
	if tok := ownToken(srv, "quality"); tok == nil || tok.TokenHash != apitoken.Hash(run.Env["MONBOORU_TOKEN"]) || p.PeerToken != run.Peer {
		t.Errorf("token = %+v, block = %+v", tok, p)
	}
}
