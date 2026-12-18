package web

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
)

func TestAPIMove_TheWatcherReportsNothing(t *testing.T) {
	srv := newTestServerWith(t, false, func(c *config.Config) { c.Gallery.WatchEnabled = true })
	tok, secret := apitoken.New("ci", config.AllScopes)
	setTokens(srv, []apitoken.Token{tok})
	id := seedImage(t, srv, "a.png", 12, 10)
	srv.StartWatchers()
	cx := srv.active()
	if !cx.WatcherRunning() {
		t.Fatal("no watcher runs")
	}

	mustCode(t, send(srv, "POST", fmt.Sprintf("/api/v1/images/%d/move", id), "Bearer "+secret, []byte(`{"folder":"sub"}`)), http.StatusOK)
	mustCode(t, send(srv, "POST", "/api/v1/images/move", "Bearer "+secret, fmt.Appendf(nil, `{"ids":[%d],"folder":"other"}`, id)), http.StatusAccepted)
	awaitJobsDrain(t, srv)

	time.Sleep(2500 * time.Millisecond)

	if st := srv.jobs.Get(); st == nil || st.JobType != models.JobTypeMove {
		t.Errorf("the status bar says %+v, want the move", st)
	}
	want := filepath.Join(cx.GalleryPath, "other", "a.png")
	if n := countRows(t, cx.DB, "images WHERE id = ? AND canonical_path = ? AND is_missing = 0", id, want); n != 1 {
		t.Errorf("the row is not at %s", want)
	}
	if images, paths := countRows(t, cx.DB, "images"), countRows(t, cx.DB, "image_paths"); images != 1 || paths != 1 {
		t.Errorf("%d images and %d paths, want one of each", images, paths)
	}
}
