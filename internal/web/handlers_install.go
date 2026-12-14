package web

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/webui"
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger"
	webFS "github.com/monbooru/monbooru/web"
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
	for name, a := range listedPlugins() {
		v.ListedPlugins[name] = listedPlugin(a)
	}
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
func (s *Server) failing(w, m string) string { return tagger.CurrentPool().Failing(w, m) }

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
	if !installName.MatchString(name) {
		contract.WriteError(w, http.StatusNotFound, "unknown_theme", fmt.Sprintf("no theme %q to remove", name))
		return
	}
	switch err := s.themes.Remove(name); {
	case errors.Is(err, webui.ErrThemeBundled), errors.Is(err, webui.ErrThemeMissing):
		contract.WriteError(w, http.StatusNotFound, "unknown_theme", fmt.Sprintf("no theme %q to remove", name))
		return
	case errors.Is(err, webui.ErrThemeInUse):
		contract.WriteError(w, http.StatusConflict, "in_use", name+" is the theme in use")
		return
	case err != nil:
		contract.WriteError(w, http.StatusConflict, "read_only", err.Error())
		return
	}
	logx.Infof("install: removed theme %s from monloader", name)
	w.WriteHeader(http.StatusNoContent)
}

// installIdle ends a file's send once no byte moved for this long.
var installIdle = 60 * time.Second

// installWake bounds the wait for an on-demand worker to come up.
var installWake = 9 * time.Minute

type installRefusal struct {
	status int
	code   string
	msg    string
}

func (e *installRefusal) Error() string { return e.msg }

// writeInstallError writes a refusal as it is and a worker's answer through
// workerAnswer.
func writeInstallError(w http.ResponseWriter, err error) {
	var ir *installRefusal
	if errors.As(err, &ir) {
		contract.WriteError(w, ir.status, ir.code, ir.msg)
		return
	}
	workerAnswer(w, err)
}

// installTarget reads W, M and F against monbooru's own list, W's catalog
// and M's files, and gets W up, before anything reaches the worker.
func (s *Server) installTarget(w http.ResponseWriter, r *http.Request, file bool) (pool *tagger.Pool, wv tagger.WorkerView, ok bool) {
	pool, wv, entry, err := findTarget(r.PathValue("worker"), r.PathValue("model"), file)
	if err == nil && file && !slices.ContainsFunc(entry.Files, func(f worker.CatalogFile) bool { return f.Filename == r.PathValue("file") }) {
		err = &installRefusal{http.StatusNotFound, "unknown_file", fmt.Sprintf("%s/%s has no file %q", wv.Name, entry.Name, r.PathValue("file"))}
	}
	if err == nil && file && r.ContentLength < 0 {
		err = &installRefusal{http.StatusLengthRequired, "length_required", "send the file's length"}
	}
	if err == nil {
		err = readyTarget(r.Context(), pool, wv)
	}
	if err != nil {
		writeInstallError(w, err)
		return nil, wv, false
	}
	return pool, wv, true
}

// findTarget reads W against monbooru's own list and M against W's catalog,
// or, without a file to send, against the models W lists too.
func findTarget(name, model string, file bool) (*tagger.Pool, tagger.WorkerView, worker.CatalogEntry, error) {
	pool := tagger.CurrentPool()
	i := slices.IndexFunc(pool.Workers(), func(v tagger.WorkerView) bool { return v.Name == name })
	if i < 0 {
		return nil, tagger.WorkerView{}, worker.CatalogEntry{}, &installRefusal{http.StatusNotFound, "unknown_worker", fmt.Sprintf("no worker %q", name)}
	}
	wv := pool.Workers()[i]
	catalog := pool.WorkerCatalog(name)
	j := slices.IndexFunc(catalog, func(e worker.CatalogEntry) bool { return e.Name == model })
	inModels := slices.ContainsFunc(wv.Models, func(m worker.Model) bool { return m.Name == model })
	if j < 0 && (file || !inModels) {
		return nil, wv, worker.CatalogEntry{}, &installRefusal{http.StatusNotFound, "unknown_model", fmt.Sprintf("%s lists no model %q", name, model)}
	}
	var entry worker.CatalogEntry
	if j >= 0 {
		entry = catalog[j]
	}
	return pool, wv, entry, nil
}

// readyTarget refuses a paused or offline worker and wakes an on-demand
// one.
func readyTarget(ctx context.Context, pool *tagger.Pool, wv tagger.WorkerView) error {
	switch installWorkerState(wv) {
	case "paused":
		return &installRefusal{http.StatusConflict, "worker_paused", wv.Name + " is paused"}
	case "offline":
		return &installRefusal{http.StatusConflict, "worker_offline", wv.Name + " does not answer"}
	case "asleep":
		ctx, cancel := context.WithTimeout(ctx, installWake)
		defer cancel()
		if err := pool.Wake(ctx, []string{wv.Name}, nil); err != nil {
			return &installRefusal{http.StatusGatewayTimeout, "worker_asleep", wv.Name + " did not come up: " + err.Error()}
		}
	}
	return nil
}

// workerAnswer writes the worker's refusal as it is when it is one the
// install routes name, else 502 worker_refused.
func workerAnswer(w http.ResponseWriter, err error) {
	var se *worker.StatusError
	if errors.As(err, &se) {
		switch se.Status {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusInsufficientStorage:
			contract.WriteError(w, se.Status, cmp.Or(se.Code, "worker_refused"), se.Msg)
			return
		}
		contract.WriteError(w, http.StatusBadGateway, "worker_refused", fmt.Sprintf("the worker answered %d: %s", se.Status, se.Msg))
		return
	}
	contract.WriteError(w, http.StatusBadGateway, "worker_refused", err.Error())
}

// idleReader cancels the send when no byte has moved for idle.
type idleReader struct {
	r     io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (ir *idleReader) Read(p []byte) (int, error) {
	n, err := ir.r.Read(p)
	if n > 0 {
		ir.timer.Reset(ir.idle)
	}
	return n, err
}

func (s *Server) installModelFile(w http.ResponseWriter, r *http.Request) {
	pool, wv, ok := s.installTarget(w, r, true)
	if !ok {
		return
	}
	client, _ := pool.InstallClient(wv.Name)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	timer := time.AfterFunc(installIdle, cancel)
	defer timer.Stop()
	model, file := r.PathValue("model"), r.PathValue("file")
	err := client.PutModelFile(ctx, model, file, r.ContentLength, &idleReader{r: r.Body, timer: timer, idle: installIdle})
	if err != nil {
		if ctx.Err() != nil && r.Context().Err() == nil {
			contract.WriteError(w, http.StatusRequestTimeout, "idle", fmt.Sprintf("no byte moved for %s", installIdle))
			return
		}
		workerAnswer(w, err)
		return
	}
	pool.SetFailing(wv.Name, model, "")
	logx.Infof("install: %s/%s/%s from monloader", wv.Name, model, file)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) installModelCheck(w http.ResponseWriter, r *http.Request) {
	pool, wv, ok := s.installTarget(w, r, false)
	if !ok {
		return
	}
	model := r.PathValue("model")
	pool.Refresh(r.Context())
	err := pool.CheckModel(r.Context(), wv.Name, model, checkPicture())
	if err != nil {
		pool.SetFailing(wv.Name, model, err.Error())
		contract.WriteJSON(w, http.StatusOK, map[string]any{"ok": false, "reason": err.Error()})
		return
	}
	pool.SetFailing(wv.Name, model, "")
	s.reconcileTaggers()
	contract.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// checkPicture is the built-in picture a check tags.
var checkPicture = sync.OnceValue(func() image.Image {
	data, _ := fs.ReadFile(webFS.FS, "static/mascot-hello.png")
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return image.NewRGBA(image.Rect(0, 0, 64, 64))
	}
	return img
})

func (s *Server) installModelRemove(w http.ResponseWriter, r *http.Request) {
	pool, wv, ok := s.installTarget(w, r, false)
	if !ok {
		return
	}
	model := r.PathValue("model")
	client, _ := pool.InstallClient(wv.Name)
	if err := s.removeModel(r.Context(), pool, wv.Name, model, true, func() error { return client.DeleteModel(r.Context(), model) }); err != nil {
		writeInstallError(w, err)
		return
	}
	logx.Infof("install: removed %s from %s for monloader", model, wv.Name)
	w.WriteHeader(http.StatusNoContent)
}

// removeModel removes model from the worker name through remove, holding
// the job runner's reservation so no job sends it frames meanwhile. An
// enabled tagger whose last working copy goes is turned off with turnOff,
// refused without; its entry goes once no other worker holds it.
func (s *Server) removeModel(ctx context.Context, pool *tagger.Pool, name, model string, turnOff bool, remove func() error) error {
	others, holders := 0, 0
	for _, v := range pool.Workers() {
		i := slices.IndexFunc(v.Models, func(m worker.Model) bool { return m.Name == model })
		if v.Name == name || i < 0 {
			continue
		}
		holders++
		if v.Models[i].Ready && pool.Failing(v.Name, model) == "" {
			others++
		}
	}
	last := s.taggerEnabled()[model] && others == 0
	if last && !turnOff {
		return &installRefusal{http.StatusConflict, "enabled", model + " is enabled and " + name + " holds its last working copy"}
	}
	res, err := s.jobs.Reserve()
	if err != nil {
		return &installRefusal{http.StatusConflict, "job_running", "a job is running; try again when it finishes"}
	}
	defer res.Release()
	if err := remove(); err != nil {
		return err
	}
	pool.SetFailing(name, model, "")
	pool.Refresh(ctx)
	if holders > 0 && !last {
		return nil
	}
	if err := s.withConfig(func(c *config.Config) error {
		if holders == 0 {
			c.Tagger.Taggers = slices.DeleteFunc(c.Tagger.Taggers, func(t config.TaggerInstance) bool { return t.Name == model })
		} else if i := slices.IndexFunc(c.Tagger.Taggers, func(t config.TaggerInstance) bool { return t.Name == model }); i >= 0 {
			c.Tagger.Taggers[i].Enabled = false
		}
		return nil
	}); err != nil {
		return &installRefusal{http.StatusInternalServerError, "internal_error", err.Error()}
	}
	if last {
		logx.Infof("settings: tagger %q turned off, its last working copy removed from %s", model, name)
	}
	return nil
}
