package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestSettingsSaveRacesNoRender(t *testing.T) {
	srv := newTestServer(t)

	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 40 {
			body := "page_size=40&thumbnail_fit=square&max_file_size_mb=100&watch_enabled=on&default_upload_folder="
			if i%2 == 0 {
				body = "page_size=12&thumbnail_fit=natural&max_file_size_mb=50&default_upload_folder=inbox"
			}
			for path, post := range map[string]http.HandlerFunc{"/settings/files": srv.SettingsFilesPost, "/settings/interface": srv.SettingsInterfacePost} {
				r := httptest.NewRequest("POST", path, strings.NewReader(body))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				post(httptest.NewRecorder(), r)
			}
		}
	})
	wg.Go(func() {
		for range 40 {
			srv.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
		}
	})
	wg.Go(func() {
		for range 40 {
			srv.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/settings", nil))
		}
	})
	wg.Wait()
	if got := srv.Conf.Current().UI.PageSize; got != 12 && got != 40 {
		t.Errorf("page_size = %d, want one of the two written values", got)
	}
}

func TestAFailedConfigSaveUndoesTheEdit(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the write bit")
	}
	var cfgDir string
	srv := newTestServerAt(t, false, nil, func(dir string) string {
		cfgDir = filepath.Join(dir, "cfg")
		mustMkdirAll(t, cfgDir, 0o755)
		return filepath.Join(cfgDir, "monbooru.toml")
	})
	addRemovableGallery(t, srv, "b", filepath.Join(t.TempDir(), "b"))
	if err := os.Chmod(cfgDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfgDir, 0o755) })

	for _, tc := range []struct {
		path string
		form url.Values
	}{
		{"/settings/schedule", url.Values{"time": {"03:33"}, "mode": {"at_time"}, "sync_gallery": {"on"}}},
		{"/settings/files", url.Values{"max_file_size_mb": {"12"}, "rename_on_ingest": {"on"}}},
		{"/settings/interface", url.Values{"page_size": {"12"}, "thumbnail_fit": {"natural"}}},
		{"/settings/files/ignore", url.Values{"ignore": {"skipped/"}}},
		{"/settings/tagger", url.Values{"execution_provider": {"cpu"}, "cpu_threads": {"3"}}},
		{"/settings/tagger/wd14/enable", url.Values{}},
		{"/settings/plugins/theme", url.Values{"theme": {"dark"}}},
		{"/settings/auth/tokens", url.Values{"name": {"fresh"}}},
		{"/settings/galleries/b/default", url.Values{}},
		{"/settings/relations", url.Values{"default_distance": {"6"}, "default_session_order": {"random"}}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			before := srv.Conf.Current().Clone()
			w := postHTMXForm(t, srv, tc.path, tc.form)
			wantIn(t, w.Body.String()+w.Header().Get("HX-Trigger"), "ermission denied")
			mustCode(t, w, http.StatusOK)
			if after := srv.Conf.Current(); !reflect.DeepEqual(after, before) {
				t.Errorf("the edit stayed live after the failed save")
			}
		})
	}
}

func TestConfigWritesGoThroughWithConfig(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range runningConfigWrites(f) {
			t.Errorf("%s: edits the running config: go through WithConfig, or edit a Clone", fset.Position(bad))
		}
	}
}

func TestARunningConfigWriteIsFound(t *testing.T) {
	for src, want := range map[string]int{
		`s.Conf.Current().UI.PageSize = 1`:                                     1,
		`c := s.Conf.Current(); c.UI.PageSize = 1`:                             1,
		`c := s.Conf.Current(); c.Galleries[0].Booru = true`:                   1,
		`c := s.Conf.Current(); c.UI.PageSize++`:                               1,
		`c := s.Conf.Current(); g := c.UI; g.PageSize = 1`:                     0,
		`c := s.Conf.Current().Clone(); c.UI.PageSize = 1`:                     0,
		`_ = s.WithConfig(func(c *C) error { c.UI.PageSize = 1; return nil })`: 0,
		`s.Conf.Store(c)`: 1,
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "", "package web\nfunc (s *Server) f() { "+src+" }", 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(runningConfigWrites(f)); got != want {
			t.Errorf("%s: %d found, want %d", src, got, want)
		}
	}
}

func runningConfigWrites(f *ast.File) []token.Pos {
	var bad []token.Pos
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		running := map[string]bool{}
		written := func(e ast.Expr) {
			_, whole := e.(*ast.Ident)
			for {
				switch v := e.(type) {
				case *ast.SelectorExpr:
					e = v.X
				case *ast.IndexExpr:
					e = v.X
				case *ast.StarExpr:
					e, whole = v.X, false
				default:
					if id, ok := v.(*ast.Ident); isCurrent(v) || ok && !whole && running[id.Name] {
						bad = append(bad, v.Pos())
					}
					return
				}
			}
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.AssignStmt:
				for i, l := range v.Lhs {
					written(l)
					id, ok := l.(*ast.Ident)
					if ok && len(v.Lhs) == len(v.Rhs) {
						running[id.Name] = isCurrent(v.Rhs[i])
					}
				}
			case *ast.IncDecStmt:
				written(v.X)
			case *ast.CallExpr:
				if sel, ok := v.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Store" && isConf(sel.X) {
					bad = append(bad, v.Pos())
				}
			}
			return true
		})
	}
	return bad
}

func isCurrent(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Current" && isConf(sel.X)
}

func isConf(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Conf"
}
