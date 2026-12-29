package web

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/plugins/plugintest"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/monwire/plugin"
)

const hearsAdded = "contract = 2\ngrants = [\"read\"]\nevents = [\"image.added\"]\n"

func TestEventsRoute_ACursorFromBeforeADisableIsGone(t *testing.T) {
	srv := pluginServer(t)
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", hearsAdded)
	bearer := func(n int) string { return "Bearer " + plugintest.WaitRun(t, folder, n).Env["MONBOORU_TOKEN"] }
	enable(t, srv, "quality")
	cursor := func(after int64) string { return fmt.Sprintf("gallery=default&after=%d", after) }
	seedImage(t, srv, "a.png", 12, 10)
	first := readEvents(t, srv, bearer(1), "gallery=default", http.StatusOK)

	mustCode(t, postForm(t, srv, "/settings/plugins/quality/restart", url.Values{}), http.StatusOK)
	readEvents(t, srv, bearer(2), cursor(first.Next), http.StatusOK)

	disable(t, srv, "quality")
	seedImage(t, srv, "b.png", 13, 10)
	enable(t, srv, "quality")
	gone := readEvents(t, srv, bearer(3), cursor(first.Next), http.StatusGone)
	if gone.Oldest <= first.Next || gone.LogID != first.LogID {
		t.Errorf("gone = %+v, past %d", gone, first.Next)
	}
	readEvents(t, srv, bearer(3), cursor(first.Next)+"&types=image.added", http.StatusGone)
	seedImage(t, srv, "c.png", 14, 10)
	if p := readEvents(t, srv, bearer(3), cursor(gone.Oldest), http.StatusOK); len(p.Events) != 1 {
		t.Errorf("from oldest = %+v, want the image added since", p)
	}
}

func TestEventsRoute_NoTypesAreAPluginsOwnOrWhateverIsLogged(t *testing.T) {
	srv := pluginServer(t)
	tok, secret := apitoken.New("ci", config.AllScopes)
	setTokens(srv, []apitoken.Token{tok})
	made := "Bearer " + secret
	folder := plugintest.Write(t, srv.PluginsDir(), "quality", hearsAdded)
	deaf := plugintest.Write(t, srv.PluginsDir(), "deaf", readWrite)
	other := plugintest.Write(t, srv.PluginsDir(), "other", "contract = 2\ngrants = [\"read\"]\nevents = [\"image.deleted\"]\n")
	enable(t, srv, "quality")
	enable(t, srv, "deaf")
	quality := "Bearer " + plugintest.WaitRun(t, folder, 1).Env["MONBOORU_TOKEN"]
	id := seedImage(t, srv, "a.png", 12, 10)
	client, own := readEvents(t, srv, made, "gallery=default", http.StatusOK), readEvents(t, srv, quality, "gallery=default", http.StatusOK)

	enable(t, srv, "other")
	plugintest.WaitRun(t, other, 1)
	mustCode(t, send(srv, "DELETE", fmt.Sprintf("/api/v1/images/%d", id), made, nil), http.StatusNoContent)
	read := func(bearer string, after int64, query string, want int) eventPage {
		t.Helper()
		return readEvents(t, srv, bearer, fmt.Sprintf("gallery=default&self=1&after=%d%s", after, query), want)
	}
	if p := read(made, client.Next, "", http.StatusOK); len(p.Events) != 1 || p.Events[0].Type != plugin.EventImageDeleted {
		t.Errorf("an API client's read = %+v, want the delete", p)
	}
	if p := read(made, client.Next, "&types=image.deleted", http.StatusOK); len(p.Events) != 1 {
		t.Errorf("an API client's read of the deletes = %+v, logged since its first read", p)
	}
	if p := read(quality, own.Next, "", http.StatusOK); len(p.Events) != 0 || p.Next <= own.Next {
		t.Errorf("the plugin's read = %+v, want nothing it was not approved for", p)
	}
	if p := read("Bearer "+plugintest.WaitRun(t, deaf, 1).Env["MONBOORU_TOKEN"], 0, "", http.StatusOK); len(p.Events) != 0 {
		t.Errorf("a plugin approved for no event read %+v", p)
	}
}

func TestEventsRoute_ARestartOrARenameMakesNoGap(t *testing.T) {
	var galleries []config.Gallery
	keep := func(c *config.Config) {
		c.API.EventsRead = time.Now().Format(time.DateOnly)
		if galleries != nil {
			c.Galleries = galleries
		}
	}
	srv := newTestServerWith(t, false, keep)
	one, _ := keepEvents(t, srv)
	addRemovableGallery(t, srv, "second", filepath.Join(t.TempDir(), "second"))
	cursor := readEvents(t, srv, one, "gallery=second", http.StatusOK)
	query := func(gallery string) string {
		return fmt.Sprintf("gallery=%s&log_id=%s&after=%d&types=image.added", gallery, cursor.LogID, cursor.Next)
	}
	if err := srv.RenameGallery("second", "third"); err != nil {
		t.Fatal(err)
	}
	readEvents(t, srv, one, query("third"), http.StatusOK)

	galleries = srv.Conf.Current().Galleries
	srv.Close()
	srv = newTestServerWith(t, false, keep)
	one, _ = keepEvents(t, srv)
	readEvents(t, srv, one, query("third"), http.StatusOK)
}

func TestEventTypesFollowPluginsTurnedOnTogether(t *testing.T) {
	events := plugins.Host().Events[:8]
	srv := newTestServerWith(t, false, func(c *config.Config) {
		for i, e := range events {
			name := fmt.Sprintf("p%d", i)
			tok, _ := apitoken.New(name, []string{"read"})
			tok.Paired, tok.Class = name, apitoken.ClassPluginPaired
			c.Auth.Tokens = append(c.Auth.Tokens, tok)
			c.Plugins = append(c.Plugins, plugins.PluginConfig{Name: name, Contract: 2, Paused: true, Manifest: `{"contract":2,"events":["` + e + `"]}`})
		}
	})
	for round := range 20 {
		paused := round%2 == 1
		var wg sync.WaitGroup
		for i := range events {
			wg.Go(func() { _ = srv.SetPluginPaused(fmt.Sprintf("p%d", i), paused) })
		}
		wg.Wait()
		want := len(events)
		if paused {
			want = 0
		}
		if n := countRows(t, srv.Db(), "event_types_on"); n != want {
			t.Fatalf("round %d: %d types on, want %d", round, n, want)
		}
	}
}
