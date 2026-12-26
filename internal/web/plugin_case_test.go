package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/plugins/plugintest"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/monwire/pair"
)

func TestANameThatIsAnothersButForTheCaseIsRefused(t *testing.T) {
	srv := pluginServer(t)
	if err := srv.WithConfig(func(c *config.Config) error {
		c.Plugins = []plugins.PluginConfig{{Name: "Quality", Contract: 2, Manifest: `{"contract":2}`}}
		c.Auth.Tokens = append(c.Auth.Tokens, apitoken.Token{ID: "n", Name: "Notes (paired)", Paired: "Notes"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"app":"quality","url":"http://p:1"}`,
		`{"app":"quality","url":"http://p:1","contract":2,"manifest":` + selfManifest + `}`,
		`{"app":"notes","url":"http://p:1"}`,
		`{"app":"NOTES","url":"http://p:1","contract":2,"manifest":` + selfManifest + `}`,
	} {
		w := offerAs(srv, body)
		refusedWith(t, w, http.StatusConflict, "name_taken")
		wantIn(t, w.Body.String(), "but for the case")
	}
	mustCode(t, offerAs(srv, `{"app":"Notes","url":"http://p:1"}`), http.StatusOK)

	plugintest.Write(t, srv.PluginsDir(), "quality", readWrite)
	plugintest.Write(t, srv.PluginsDir(), "notes", "contract = 1\n")
	for _, name := range []string{"quality", "notes"} {
		wantIn(t, enable(t, srv, name).Body.String(), "but for the case")
		if p, ok := srv.Plugin(name); ok || srv.Peers.State(name) != "stopped" {
			t.Errorf("%s runs: %+v", name, p)
		}
	}
	if p, _ := srv.Plugin("Quality"); p.Contract != 2 {
		t.Errorf("the block that was there = %+v", p)
	}
}

func TestOfTwoOffersWhoseNamesDifferByCaseOneIsApproved(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer up.Close()
	srv := newTestServer(t)
	for _, name := range []string{"notes", "Notes", "NOTES"} {
		mustCode(t, offerAs(srv, `{"app":"`+name+`","url":"`+up.URL+`"}`), http.StatusOK)
	}
	var ids []string
	for _, r := range srv.Answer.Pairs.ListPending() {
		ids = append(ids, r.ID)
	}
	srv.Answer.Pairs.SetState(ids[0], pair.Approved)
	srv.Answer.Pairs.SetState(ids[1], pair.Approved)
	if code, st := pairStatus(t, srv, ids[0]); code != http.StatusOK || st["token"] == "" {
		t.Fatalf("the first = %d %v", code, st)
	}
	if code, st := pairStatus(t, srv, ids[1]); code == http.StatusOK || st["token"] != "" {
		t.Errorf("the second = %d %v", code, st)
	}
	wantIn(t, pairApprove(srv, ids[2]).Body.String(), "but for the case")
	if len(srv.Plugins()) != 1 {
		t.Errorf("blocks = %+v", srv.Plugins())
	}
}
