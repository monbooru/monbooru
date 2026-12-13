package web

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/webui"
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger"
)

const (
	codeInstallNotAllowed = "install_not_allowed"
	maxThemeTar           = 1 << 20
)

// The registry's names for a theme or a plugin: what a folder may be called.
var installName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

// The files a theme folder holds: the registry's theme rules.
var themeFiles = []string{"theme.css", "theme.json", "LICENSE", "logo.png", "favicon.png", "mascot-hello.png",
	"mascot-lost.png", "mascot-panic.png", "mascot-sleep.png", "mascot-sleep-head.png", "mascot-sparkle.png",
	"mascot-sparkle-head.png"}

var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// installAuth admits monloader's paired token while the switch is on.
// offRead answers that token's GET with {"allowed": false} while it is off.
func (s *Server) installAuth(next http.HandlerFunc, offRead bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg := s.cfgSnapshot()
		if !api.CORSOK(w, r, cfg) {
			return
		}
		scope := config.ScopeWrite
		if r.Method == http.MethodGet {
			scope = config.ScopeRead
		}
		tok, status, code, msg := cfg.Auth.Tokens.Authorize(r.Header.Get("Authorization"), scope)
		if status != 0 {
			contract.WriteError(w, status, code, msg)
			return
		}
		switch {
		case tok == nil || tok.Paired != monloader.App:
			contract.WriteError(w, http.StatusForbidden, codeInstallNotAllowed, "only the paired monloader installs")
		case !cfg.Monloader.AllowInstall && offRead:
			contract.WriteJSON(w, http.StatusOK, map[string]bool{"allowed": false})
		case !cfg.Monloader.AllowInstall:
			contract.WriteError(w, http.StatusForbidden, codeInstallNotAllowed, "installs are off on monloader's row in Settings -> Plugins")
		default:
			next(w, r)
		}
	}
}

type installTheme struct {
	Name    string `json:"name"`
	Builtin bool   `json:"builtin"`
	Active  bool   `json:"active"`
	SHA256  string `json:"sha256,omitempty"`
}

type installPlugin struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type listedPlugin struct {
	URL    string `json:"url"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type installModel struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Enabled bool   `json:"enabled"`
}

type installWorker struct {
	Name      string                `json:"name"`
	State     string                `json:"state"`
	Version   string                `json:"version,omitempty"`
	FreeBytes *int64                `json:"free_bytes,omitempty"`
	Writable  bool                  `json:"writable"`
	Catalog   []worker.CatalogEntry `json:"catalog"`
	Models    []installModel        `json:"models"`
}

type installView struct {
	Allowed       bool                    `json:"allowed"`
	Version       string                  `json:"version"`
	Platform      string                  `json:"platform"`
	Themes        []installTheme          `json:"themes"`
	Plugins       []installPlugin         `json:"plugins"`
	ListedPlugins map[string]listedPlugin `json:"listed_plugins"`
	Workers       []installWorker         `json:"workers"`
}

func (s *Server) installGet(w http.ResponseWriter, r *http.Request) {
	v := installView{Allowed: true, Version: Version, Platform: runtime.GOOS + "_" + runtime.GOARCH,
		Themes: s.installThemes(), Plugins: s.installPlugins(), ListedPlugins: map[string]listedPlugin{}, Workers: s.installWorkers()}
	contract.WriteJSON(w, http.StatusOK, v)
}

func (s *Server) installThemes() []installTheme {
	themes, _ := webui.ListThemes(builtinThemes, s.themesDir())
	active := s.themes.ActiveIn(themes).Name
	out := []installTheme{}
	for _, t := range themes {
		it := installTheme{Name: t.Name, Builtin: builtinTheme(t.Name), Active: t.Name == active}
		if !it.Builtin {
			if data, err := os.ReadFile(filepath.Join(s.themesDir(), t.Name, "theme.css")); err == nil {
				sum := sha256.Sum256(data)
				it.SHA256 = hex.EncodeToString(sum[:])
			}
		}
		out = append(out, it)
	}
	return out
}

func builtinTheme(name string) bool {
	return slices.ContainsFunc(builtinThemes, func(t webui.Theme) bool { return t.Name == name })
}

func (s *Server) installPlugins() []installPlugin {
	out := []installPlugin{}
	waiting := map[string]bool{}
	for _, req := range s.pairs.ListApproved() {
		waiting[req.App] = true
	}
	for _, p := range s.effectivePlugins() {
		if !p.Installed {
			continue
		}
		ip := installPlugin{Name: p.Name, State: "installed"}
		run := s.peers.State(p.Name)
		switch {
		case p.Refused != "":
			ip.State, ip.Reason = "failing", p.Refused
		case waiting[p.Name]:
			ip.State = "waiting"
		case !p.Enabled:
		case run == "running" || run == "stopped":
			ip.State = run
		default:
			ip.State, ip.Reason = "failing", run
		}
		out = append(out, ip)
	}
	return out
}

func (s *Server) taggerEnabled() map[string]bool {
	cfg := s.cfgSnapshot()
	out := map[string]bool{}
	for _, t := range cfg.Tagger.Taggers {
		out[t.Name] = t.Enabled
	}
	return out
}

func installWorkerState(v tagger.WorkerView) string {
	switch {
	case v.Paused:
		return "paused"
	case v.Up:
		return "online"
	case v.OnDemand:
		return "asleep"
	}
	return "offline"
}

func (s *Server) installWorkers() []installWorker {
	pool := tagger.CurrentPool()
	enabled := s.taggerEnabled()
	out := []installWorker{}
	for _, v := range pool.Workers() {
		iw := installWorker{Name: v.Name, State: installWorkerState(v), Version: v.Info.Version, Writable: v.Info.ModelsWritable,
			Catalog: pool.WorkerCatalog(v.Name), Models: []installModel{}}
		if v.Up {
			iw.FreeBytes = v.Info.FreeBytes
		}
		if iw.Catalog == nil {
			iw.Catalog = []worker.CatalogEntry{}
		}
		iw.Models = modelStates(v.Models, iw.Catalog, enabled, func(m string) string { return s.failing(v.Name, m) })
		out = append(out, iw)
	}
	return out
}

// modelStates reads a worker's models: installed when ready, partial when
// not and its catalog still lists files missing for it, failing otherwise
// or when its last check failed.
func modelStates(models []worker.Model, catalog []worker.CatalogEntry, enabled map[string]bool, failed func(string) string) []installModel {
	out := []installModel{}
	for _, m := range models {
		im := installModel{Name: m.Name, State: "installed", Enabled: enabled[m.Name]}
		if why := failed(m.Name); why != "" {
			im.State, im.Reason = "failing", why
		}
		if !m.Ready {
			im.State, im.Reason = "failing", m.Reason
			if i := slices.IndexFunc(catalog, func(e worker.CatalogEntry) bool { return e.Name == m.Name }); i >= 0 && catalog[i].Command != "" {
				im.State, im.Reason = "partial", ""
			}
		}
		out = append(out, im)
	}
	return out
}

// failing is why a check of (w, m) last failed, empty when none did.
func (s *Server) failing(w, m string) string {
	s.installMu.Lock()
	defer s.installMu.Unlock()
	return s.failed[w+"/"+m]
}

var errThemeTar = errors.New("theme")

func themeRefusal(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errThemeTar}, args...)...)
}

// readThemeTar reads a theme folder sent as a tar: regular files only, each
// one of a theme's file names once, theme.css passing the shared check and
// each image a PNG.
func readThemeTar(body io.Reader) (map[string][]byte, error) {
	files := map[string][]byte{}
	tr := tar.NewReader(body)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, themeRefusal("not a tar")
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir && (name == "" || name == "/") {
			continue
		}
		switch {
		case h.Typeflag != tar.TypeReg:
			return nil, themeRefusal("%s is not a plain file", h.Name)
		case !slices.Contains(themeFiles, name):
			return nil, themeRefusal("%s is not a file a theme holds", h.Name)
		case files[name] != nil:
			return nil, themeRefusal("%s is there twice", name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxThemeTar+1))
		if err != nil {
			return nil, themeRefusal("the tar is cut")
		}
		if strings.HasSuffix(name, ".png") && !bytes.HasPrefix(data, pngMagic) {
			return nil, themeRefusal("%s is not a PNG", name)
		}
		files[name] = data
	}
	css, ok := files["theme.css"]
	if !ok {
		return nil, themeRefusal("the folder has no theme.css")
	}
	if err := webui.CheckTheme(string(css)); err != nil {
		return nil, themeRefusal("theme.css: %v", err)
	}
	return files, nil
}

func (s *Server) installThemePut(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !installName.MatchString(name) || builtinTheme(name) {
		contract.WriteError(w, http.StatusUnprocessableEntity, "bad_name", fmt.Sprintf("%q is not a name a theme can take here", name))
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxThemeTar)
	files, err := readThemeTar(body)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		contract.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "a theme is 1 MiB at most")
		return
	case err != nil:
		contract.WriteError(w, http.StatusUnprocessableEntity, "bad_theme", strings.TrimPrefix(err.Error(), "theme: "))
		return
	}
	if err := writeFolder(s.themesDir(), name, files); err != nil {
		contract.WriteError(w, http.StatusConflict, "read_only", "the themes folder cannot be written: "+err.Error())
		return
	}
	logx.Infof("install: theme %s from monloader", name)
	w.WriteHeader(http.StatusNoContent)
}

// writeFolder puts files in dir/name through a temporary folder beside it,
// so a reader never sees half of one.
func writeFolder(dir, name string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".install-"+name+"-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for f, data := range files {
		if err := os.WriteFile(filepath.Join(tmp, f), data, 0o644); err != nil {
			return err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, name)
	old := dst + ".old"
	_ = os.RemoveAll(old)
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, old); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(old, dst)
		return err
	}
	return os.RemoveAll(old)
}

func (s *Server) installThemeRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	themes, _ := webui.ListThemes(builtinThemes, s.themesDir())
	_, found := webui.FindTheme(themes, name)
	switch {
	case !installName.MatchString(name) || !found || builtinTheme(name):
		contract.WriteError(w, http.StatusNotFound, "unknown_theme", fmt.Sprintf("no theme %q to remove", name))
		return
	case s.themes.ActiveIn(themes).Name == name:
		contract.WriteError(w, http.StatusConflict, "in_use", name+" is the theme in use")
		return
	}
	if err := os.RemoveAll(filepath.Join(s.themesDir(), name)); err != nil {
		contract.WriteError(w, http.StatusConflict, "read_only", err.Error())
		return
	}
	logx.Infof("install: removed theme %s from monloader", name)
	w.WriteHeader(http.StatusNoContent)
}
