package pages

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/web"
)

func newServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	texts := filepath.Join(dir, "texts")
	for name, body := range map[string]string{
		"tale.txt":        "A Tale\nby Alice\n\nOnce upon a time.\n",
		"notes/notes.txt": "Field Notes\n\nby Bob\nRain all day.\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(texts, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(texts, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "textapp.toml")
	cfg, err := Open(filepath.Join(dir, "data"), texts, path)
	if err != nil {
		t.Fatal(err)
	}
	conf := Loader.Provider(cfg)
	conf.Persist(path, "")
	s, err := New(conf, path, jobs.NewManager())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := s.Set.Active().Sync(context.Background(), 0, files.Naming{}, func(int, int, string) {}, func() {}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestThePagesRenderOnTheCoreAlone(t *testing.T) {
	srv := httptest.NewServer(newServer(t).Handler())
	defer srv.Close()
	for _, c := range []struct{ path, want string }{
		{"/", `<div class="thumb-placeholder text-face" title="Alice">A Tale</div>`},
		{"/tags", ">author</a>"},
		{"/collections", "Collections"},
		{"/settings", `id="galleries"`},
	} {
		res, err := http.Get(srv.URL + c.path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		body := string(b)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: %d\n%s", c.path, res.StatusCode, body)
			continue
		}
		if !strings.Contains(body, c.want) {
			t.Errorf("%s: no %q", c.path, c.want)
		}
		if m := regexp.MustCompile(`(?i)booru|monloader|\bptr\b|manga|\b(adult|teen|everyone)\b`).FindString(body); m != "" {
			t.Errorf("%s says %q", c.path, m)
		}
	}
}

func TestTheTextAppDrawsNoLinkOrZoneItDoesNotServe(t *testing.T) {
	srv := httptest.NewServer(newServer(t).Handler())
	defer srv.Close()
	for _, path := range []string{"/", "/?q=inbox:true", "/?q=nothing-matches"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		for _, absent := range []string{"inbox-upload", "to upload", ">help</a>", ">API</a>", `href=""`} {
			if strings.Contains(string(b), absent) {
				t.Errorf("%s draws %q", path, absent)
			}
		}
	}
}

func TestATextAppTokenCarriesScopes(t *testing.T) {
	s := newServer(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/settings/auth/tokens", strings.NewReader(url.Values{"name": {"reader"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	toks := s.Conf.Current().Auth.Tokens
	if len(toks) != 1 || !slices.Equal(toks[0].Scopes, []string{"read", "write", "delete"}) {
		t.Errorf("%d: tokens %+v", res.StatusCode, toks)
	}
}

type getRoutes struct {
	web.Table
	paths []string
}

func (g *getRoutes) note(pattern string) {
	if path, ok := strings.CutPrefix(pattern, "GET "); ok {
		g.paths = append(g.paths, path)
	}
}

func (g *getRoutes) Read(pattern string, h http.HandlerFunc) {
	g.note(pattern)
	g.Table.Read(pattern, h)
}

func (g *getRoutes) Write(pattern string, h http.HandlerFunc) {
	g.note(pattern)
	g.Table.Write(pattern, h)
}

func (g *getRoutes) Free(pattern string, h http.HandlerFunc) {
	g.note(pattern)
	g.Table.Free(pattern, h)
}

func (g *getRoutes) Unguarded(pattern string, h http.HandlerFunc) {
	g.note(pattern)
	g.Table.Unguarded(pattern, h)
}

func TestNoRegisteredPageFailsOnTheServerSide(t *testing.T) {
	s := newServer(t)
	routes := s.NewRoutes()
	rt := &getRoutes{Table: routes}
	s.register(rt)
	srv := httptest.NewServer(s.Wrap(routes))
	defer srv.Close()
	wildcard := regexp.MustCompile(`\{[^}]*\}`)
	for _, p := range rt.paths {
		path := wildcard.ReplaceAllStringFunc(p, func(w string) string {
			if w == "{$}" {
				return ""
			}
			return "1"
		})
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Errorf("GET %s: %v", p, err)
			continue
		}
		res.Body.Close()
		if res.StatusCode >= http.StatusInternalServerError {
			t.Errorf("GET %s (%s): %d", p, path, res.StatusCode)
		}
	}
	if len(rt.paths) < 20 {
		t.Fatalf("only %d GET routes seen", len(rt.paths))
	}
}
