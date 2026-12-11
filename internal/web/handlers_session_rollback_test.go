package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestSessionRollback_RequeuesThePairAndKeepsTheScope(t *testing.T) {
	srv := newTestServer(t)
	srv.cfg.Relations.TagPairs = true
	a := insertBareImage(t, srv, "/tmp/rollback_scope_a.png", "png", "sha_rollback_scope_a")
	b := insertBareImage(t, srv, "/tmp/rollback_scope_b.png", "png", "sha_rollback_scope_b")
	queueRow(t, srv.db(), a, b, 3)

	mustCode(t, postHTMXForm(t, srv, "/relations/session/decide", url.Values{
		"a":        {strconv.FormatInt(min(a, b), 10)},
		"b":        {strconv.FormatInt(max(a, b), 10)},
		"left":     {strconv.FormatInt(a, 10)},
		"type":     {"skip"},
		"order":    {"random"},
		"detector": {"tags"},
	}), http.StatusNoContent)

	w := postHTMXForm(t, srv, "/relations/session/rollback", url.Values{
		"order":    {"random"},
		"detector": {"tags"},
	})
	mustCode(t, w, http.StatusNoContent)
	dest := w.Header().Get("HX-Redirect")
	for _, want := range []string{
		"detector=tags",
		"order=random",
		"a=" + strconv.FormatInt(min(a, b), 10),
		"b=" + strconv.FormatInt(max(a, b), 10),
	} {
		if !strings.Contains(dest, want) {
			t.Errorf("HX-Redirect %q does not carry %q", dest, want)
		}
	}
	if n := countRows(t, srv.db(), "potential_relation_pairs WHERE skipped_at IS NOT NULL"); n != 0 {
		t.Errorf("skipped pairs after rollback = %d, want 0", n)
	}
	wantIn(t, mustGetBody(t, srv, dest), `class="session-pair"`)
}

func TestSessionRollbackWithNothingToUndoRedirects(t *testing.T) {
	srv := newTestServer(t)

	w := postHTMXForm(t, srv, "/relations/session/rollback", url.Values{})
	mustCode(t, w, http.StatusNoContent)
	if got := w.Header().Get("HX-Redirect"); got != "/relations/session" {
		t.Errorf("HX-Redirect = %q, want /relations/session", got)
	}
}
