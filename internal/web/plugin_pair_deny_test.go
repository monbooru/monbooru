package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monwire/pair"
)

func TestPluginPairDeny_MintsNothingAndDropsThePending(t *testing.T) {
	srv := newTestServer(t)
	code, out := pairOffer(t, srv, `{"app":"monedit","url":"http://edit:7301","requested_scopes":["read"],
		"peer_token":"edit-secret","version":"0.3.1"}`)
	if code != http.StatusOK {
		t.Fatalf("request: code=%d out=%v", code, out)
	}
	id := out["request_id"]

	w := postForm(t, srv, "/settings/plugins/pair/"+id+"/deny", url.Values{})
	mustCode(t, w, http.StatusOK)

	req, ok := srv.Answer.Pairs.Get(id)
	if !ok {
		t.Fatal("the request vanished instead of being marked denied")
	}
	if req.State != pair.Denied {
		t.Errorf("state = %q, want %q", req.State, pair.Denied)
	}
	if srv.PairedWith("monedit") {
		t.Error("a denied pairing minted a token")
	}
	if p := srv.Conf.Current().FindPlugin("monedit"); p != nil {
		t.Errorf("a denied pairing wrote a [[plugin]] block: %+v", *p)
	}

	do(srv, "GET", "/api/v1/pair/status?id="+id)
	if srv.PairedWith("monedit") {
		t.Error("polling status after a deny completed the pairing")
	}
}

func TestTeardownPluginPairing_DropsBothHalves(t *testing.T) {
	srv := newTestServer(t)
	var notified string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/pair/remove" {
			notified = r.Header.Get("Authorization")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(stub.Close)
	code, out := pairOffer(t, srv, `{"app":"monedit","url":"`+stub.URL+`","requested_scopes":["read"],
		"peer_token":"edit-secret","version":"0.3.1"}`)
	if code != http.StatusOK {
		t.Fatalf("request: code=%d out=%v", code, out)
	}
	if !srv.Answer.Pairs.SetState(out["request_id"], pair.Approved) {
		t.Fatal("approve failed")
	}
	do(srv, "GET", "/api/v1/pair/status?id="+out["request_id"])
	if !srv.PairedWith("monedit") {
		t.Fatal("test premise broken: the claim did not pair")
	}

	if err := srv.WithConfig(func(c *config.Config) error {
		c.FindPlugin("monedit").APIURL = stub.URL
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if saveErr, notifyErr := srv.TeardownPluginPairing("monedit"); saveErr != nil || notifyErr != nil {
		t.Fatalf("teardown: save %v, notify %v", saveErr, notifyErr)
	}

	if notified != "Bearer edit-secret" {
		t.Errorf("peer notify carried %q, want the peer token so it can drop its own copy", notified)
	}
	if srv.PairedWith("monedit") {
		t.Error("the local token survived the teardown")
	}
	if p := srv.Conf.Current().FindPlugin("monedit"); p != nil && p.PeerToken != "" {
		t.Errorf("the peer token survived the teardown: %+v", *p)
	}
}
