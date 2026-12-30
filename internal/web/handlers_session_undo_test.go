package web

import (
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
)

func TestSessionUndo_RequeuesThePairAndKeepsTheScope(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.Relations.TagPairs = true })
	a := insertBareImage(t, srv, "/tmp/undo_scope_a.png", "png", "sha_undo_scope_a")
	b := insertBareImage(t, srv, "/tmp/undo_scope_b.png", "png", "sha_undo_scope_b")
	queueRow(t, srv.Db(), a, b, 3)

	mustCode(t, postHTMXForm(t, srv, "/relations/session/decide", url.Values{
		"a":        {strconv.FormatInt(min(a, b), 10)},
		"b":        {strconv.FormatInt(max(a, b), 10)},
		"left":     {strconv.FormatInt(a, 10)},
		"type":     {"skip"},
		"order":    {"random"},
		"detector": {"tags"},
	}), http.StatusNoContent)

	w := postHTMXForm(t, srv, "/relations/session/undo", url.Values{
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
	if n := countRows(t, srv.Db(), "potential_relation_pairs WHERE skipped_at IS NOT NULL"); n != 0 {
		t.Errorf("skipped pairs after undo = %d, want 0", n)
	}
	wantIn(t, mustGetBody(t, srv, dest), `class="session-pair"`)
}

func TestSessionUndoWithNothingToUndoRedirects(t *testing.T) {
	srv := newTestServer(t)

	w := postHTMXForm(t, srv, "/relations/session/undo", url.Values{})
	mustCode(t, w, http.StatusNoContent)
	if got := w.Header().Get("HX-Redirect"); got != "/relations/session" {
		t.Errorf("HX-Redirect = %q, want /relations/session", got)
	}
}

func TestSessionUndoIsForgottenOnAChangeFromAnotherView(t *testing.T) {
	for name, change := range map[string]func(srv *Server, a, b, c int64) error{
		"relation by a token": func(srv *Server, a, _, c int64) error {
			return srv.Active().As("token").RelationsSvc.Add("alternate", c, a)
		},
		"delete by a token": func(srv *Server, _, b, _ int64) error {
			_, err := srv.Active().As("token").DeleteImages(t.Context(), []int64{b}, gallery.DeleteOptions{}, nil)
			return err
		},
		"relation in a transfer": func(srv *Server, a, _, c int64) error {
			return srv.Active().InTransfer("other").RelationsSvc.Add("alternate", c, a)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newTestServer(t)
			a := insertBareImage(t, srv, "/tmp/undo_view_a.png", "png", "sha_undo_view_a")
			b := insertBareImage(t, srv, "/tmp/undo_view_b.png", "png", "sha_undo_view_b")
			c := insertBareImage(t, srv, "/tmp/undo_view_c.png", "png", "sha_undo_view_c")
			svc := srv.Active().RelationsSvc
			if err := svc.SessionDecide("alternate", a, b); err != nil {
				t.Fatal(err)
			}
			if !svc.HasUndo() {
				t.Fatal("nothing to undo after a decision")
			}
			if err := change(srv, a, b, c); err != nil {
				t.Fatal(err)
			}
			if svc.HasUndo() {
				t.Error("the undo is still offered")
			}
		})
	}
}

func TestSessionUndoKeepsAChangeTheDecisionWaitedFor(t *testing.T) {
	srv := newTestServer(t)
	a := insertBareImage(t, srv, "/tmp/undo_queue_a.png", "png", "sha_undo_queue_a")
	b := insertBareImage(t, srv, "/tmp/undo_queue_b.png", "png", "sha_undo_queue_b")
	c := insertBareImage(t, srv, "/tmp/undo_queue_c.png", "png", "sha_undo_queue_c")
	svc := srv.Active().RelationsSvc
	decided := make(chan error, 1)
	err := srv.Active().As("token").RelationsSvc.InWriteTx(func(tx *sql.Tx) error {
		write := srv.Db().Write
		before := write.Stats().WaitCount
		go func() { decided <- svc.SessionDecide("alternate", a, b) }()
		for write.Stats().WaitCount == before {
			time.Sleep(time.Millisecond)
		}
		if _, err := tx.Exec(`INSERT INTO alt_groups (id, created_at) VALUES (1, '')`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO alt_group_members (image_id, group_id, created_at) VALUES (?, 1, ''), (?, 1, '')`, a, c)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-decided; err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := svc.UndoLastSessionDecision(); err != nil || !ok {
		t.Fatalf("undo: %v, %v", ok, err)
	}
	var kept int
	if err := srv.Db().Read.QueryRow(`SELECT COUNT(*) FROM alt_group_members WHERE image_id IN (?, ?)`, a, c).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 2 {
		t.Errorf("%d of the token's two members left", kept)
	}
}
