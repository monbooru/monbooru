package web

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/tagger"
	webFS "github.com/monbooru/monbooru/web"
	"github.com/monbooru/moncore/fsx"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/theme"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/install"
	"github.com/monbooru/monwire/registry"
	"github.com/monbooru/monwire/worker"
)

const maxThemeTar = 1 << 20

var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// off answers while the installs switch is off; nil refuses.
func (s *Server) installAuth(next, off http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg := s.cfgSnapshot()
		if !api.CORSOK(w, r, cfg) {
			return
		}
		scope := monwire.ScopeWrite
		if r.Method == http.MethodGet {
			scope = monwire.ScopeRead
		}
		tok, status, code, msg := cfg.Auth.Tokens.Authorize(r.Header.Get("Authorization"), scope)
		if status != 0 {
			httpx.WriteError(w, status, code, msg)
			return
		}
		switch {
		case tok.Paired != monloader.App:
			httpx.WriteError(w, http.StatusForbidden, install.CodeNotAllowed, "only the paired monloader installs")
		case !cfg.Monloader.AllowInstall && off != nil:
			off(w, r)
		case !cfg.Monloader.AllowInstall:
			installsOff(w)
		default:
			next(w, r)
		}
	}
}

func installsOff(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusForbidden, install.CodeNotAllowed, "installs are off on monloader's row in Settings > Plugins")
}

type installWorker struct {
	Name      string                `json:"name"`
	State     install.WorkerState   `json:"state"`
	Version   string                `json:"version,omitempty"`
	FreeBytes *int64                `json:"free_bytes,omitempty"`
	Writable  bool                  `json:"writable"`
	Catalog   []worker.CatalogEntry `json:"catalog"`
	Models    []install.Model       `json:"models"`
}

type installView struct {
	Allowed  bool             `json:"allowed"`
	Version  string           `json:"version"`
	Platform string           `json:"platform"`
	Themes   []install.Theme  `json:"themes"`
	Plugins  []install.Plugin `json:"plugins"`
	Signed   bool             `json:"signed"`
	Workers  []installWorker  `json:"workers"`
}

func (s *Server) installGet(w http.ResponseWriter, r *http.Request) {
	v := installView{Allowed: true, Version: Version, Platform: runtime.GOOS + "_" + runtime.GOARCH,
		Themes: s.installThemes(), Plugins: s.installPlugins(), Signed: true, Workers: s.installWorkers()}
	httpx.WriteJSON(w, http.StatusOK, v)
}

// installGetOff lists the plugins monloader installed before the switch went
// off, so it goes on passing the manifest that may withdraw them.
func (s *Server) installGetOff(w http.ResponseWriter, _ *http.Request) {
	byHand := func(p install.Plugin) bool { return p.SHA256 == "" }
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"allowed": false, "signed": true, "plugins": slices.DeleteFunc(s.installPlugins(), byHand)})
}

const maxBundle = 4 << 20

const staleManifest = "the registry's signed list is more than 7 days old"

func (s *Server) installManifestPut(w http.ResponseWriter, r *http.Request) {
	var b registry.Bundle
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBundle)).Decode(&b)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, worker.CodeTooLarge, "the registry's bundle is 4 MiB at most")
		return
	case err != nil:
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "not the registry's bundle: "+err.Error())
		return
	case len(b.Files) > 0 && !s.cfgSnapshot().Monloader.AllowInstall:
		installsOff(w)
		return
	}
	switch newer, err := s.signed.Accept(b); {
	case errors.Is(err, registry.ErrOlder):
		httpx.WriteError(w, http.StatusConflict, worker.CodeOlderManifest, err.Error())
	case errors.Is(err, registry.ErrStale):
		httpx.WriteError(w, http.StatusConflict, worker.CodeStaleManifest, staleManifest)
	case errors.Is(err, registry.ErrSignature), errors.Is(err, registry.ErrFormat), errors.Is(err, registry.ErrNotListed):
		httpx.WriteError(w, http.StatusUnprocessableEntity, worker.CodeBadManifest, err.Error())
	case err != nil:
		logx.Warnf("install: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, monwire.CodeInternal, err.Error())
	default:
		if len(b.Files) == 0 {
			logx.Infof("install: the registry's signed manifest from monloader")
		} else {
			logx.Infof("install: the registry's signed manifest from monloader, with %s", strings.Join(slices.Sorted(maps.Keys(b.Files)), ", "))
		}
		s.turnOffWithdrawn()
		if newer {
			s.passManifest(r.Context())
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) installThemes() []install.Theme {
	themes, _ := theme.List(s.Themes.Builtin, s.ThemesDir())
	active := s.Themes.ActiveIn(themes).Name
	out := []install.Theme{}
	for _, t := range themes {
		it := install.Theme{Name: t.Name, Builtin: s.builtinTheme(t.Name), Active: t.Name == active}
		if !it.Builtin {
			if data, err := os.ReadFile(filepath.Join(s.ThemesDir(), t.Name, "theme.css")); err == nil {
				sum := sha256.Sum256(data)
				it.SHA256 = hex.EncodeToString(sum[:])
			}
			it.Edited = theme.Edited(filepath.Join(s.ThemesDir(), t.Name))
		}
		out = append(out, it)
	}
	return out
}

func (s *Server) builtinTheme(name string) bool {
	return slices.ContainsFunc(s.Themes.Builtin, func(t theme.Theme) bool { return t.Name == name })
}

func (s *Server) installPlugins() []install.Plugin {
	out := []install.Plugin{}
	waiting := map[string]bool{}
	for _, req := range append(s.answer.Pairs.ListPending(), s.answer.Pairs.ListApproved()...) {
		waiting[req.App] = true
	}
	for _, p := range s.effectivePlugins() {
		if !p.Installed && p.Refused == "" {
			continue
		}
		ip := install.Plugin{Name: p.Name, State: install.Installed, SHA256: p.Archive()}
		run := s.peers.State(p.Name)
		switch {
		case p.Refused != "":
			ip.State, ip.Reason = install.Failing, p.Refused
		case !p.Enabled && s.signed.Withdraws("plugins", p.Name):
			ip.Reason = install.ReasonWithdrawn
		case p.Contract2():
			state, why := s.contract2State(p)
			if p.Enabled || state == install.AsksMore {
				ip.State, ip.Reason = state, why
			}
		case waiting[p.Name]:
			ip.State = install.Waiting
		case !p.Enabled:
		case run == string(install.Running) || run == string(install.Stopped):
			ip.State = install.State(run)
		default:
			ip.State, ip.Reason = install.Failing, run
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

func installWorkerState(v tagger.WorkerView) install.WorkerState {
	switch {
	case v.Paused:
		return install.WorkerPaused
	case v.OnDemand && !v.InUse:
		return install.WorkerAsleep
	case v.Up:
		return install.WorkerOnline
	}
	return install.WorkerOffline
}

func (s *Server) installWorkers() []installWorker {
	pool := tagger.CurrentPool()
	enabled := s.taggerEnabled()
	out := []installWorker{}
	for _, v := range pool.Workers() {
		iw := installWorker{Name: v.Name, State: installWorkerState(v), Version: v.Info.Version, Writable: v.Info.ModelsWritable,
			Catalog: pool.WorkerCatalog(v.Name)}
		if v.Up {
			iw.FreeBytes = v.Info.FreeBytes
		}
		if iw.Catalog == nil {
			iw.Catalog = []worker.CatalogEntry{}
		}
		iw.Models = modelStates(slices.Concat(v.Models, v.Others), iw.Catalog, enabled, func(m string) string { return pool.Failing(v.Name, m) })
		for i, m := range iw.Models {
			if m.Kind == "" && m.Reason == "" && !m.Enabled && s.signed.Withdraws("taggers", m.Name) {
				iw.Models[i].Reason = install.ReasonWithdrawn
			}
		}
		out = append(out, iw)
	}
	return out
}

// A catalog entry has a Command only while the model's folder misses files.
func modelStates(models []worker.Model, catalog []worker.CatalogEntry, enabled map[string]bool, failed func(string) string) []install.Model {
	out := []install.Model{}
	for _, m := range models {
		im := install.Model{Name: m.Name, State: install.Installed}
		if m.Kind == "" || m.Kind == worker.KindTagger {
			im.Enabled = enabled[m.Name]
		} else {
			im.Kind = string(m.Kind)
		}
		if why := failed(m.Name); why != "" {
			im.State, im.Reason = install.Failing, why
		}
		switch {
		case tagger.ReadingWeights(m):
			im.State, im.Reason = install.Installed, m.Reason
		case !m.Ready:
			im.State, im.Reason = install.Failing, m.Reason
			if i := slices.IndexFunc(catalog, func(e worker.CatalogEntry) bool { return e.Name == m.Name }); i >= 0 && catalog[i].Command != "" {
				im.State, im.Reason = install.Partial, ""
			}
		}
		out = append(out, im)
	}
	return out
}

func themeRefusal(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

func tarError(err error, why string) error {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return err
	}
	return themeRefusal("%s", why)
}

func readThemeTar(body io.Reader) (map[string][]byte, error) {
	files := map[string][]byte{}
	tr := tar.NewReader(body)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, tarError(err, "not a tar")
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir && (name == "" || name == "/") {
			continue
		}
		switch {
		case h.Typeflag != tar.TypeReg:
			return nil, themeRefusal("%s is not a plain file", h.Name)
		case !slices.Contains(theme.Files(), name):
			return nil, themeRefusal("%s is not a file a theme holds", h.Name)
		case files[name] != nil:
			return nil, themeRefusal("%s is there twice", name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxThemeTar+1))
		if err != nil {
			return nil, tarError(err, "the tar is cut")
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
	if err := theme.Check(string(css), registry.ThemeApps); err != nil {
		return nil, themeRefusal("theme.css: %v", err)
	}
	return files, nil
}

func (s *Server) installThemePut(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !theme.ValidName(name) || !portableName(name) || s.builtinTheme(name) {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "bad_name", fmt.Sprintf("%q is not a name a theme can take here", name))
		return
	}
	if why := cssThemeClash(s.ThemesDir(), name); why != "" {
		httpx.WriteError(w, http.StatusConflict, "name_taken", why)
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxThemeTar)
	files, err := readThemeTar(body)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, worker.CodeTooLarge, "a theme is 1 MiB at most")
		return
	case err != nil:
		httpx.WriteError(w, http.StatusUnprocessableEntity, "bad_theme", err.Error())
		return
	}
	if err := writeFolder(s.ThemesDir(), name, files); err != nil {
		httpx.WriteError(w, http.StatusConflict, "read_only", "the themes folder cannot be written: "+err.Error())
		return
	}
	logx.Infof("install: theme %s from monloader", name)
	w.WriteHeader(http.StatusNoContent)
}

func cssThemeClash(dir, name string) string {
	if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && !fi.IsDir() {
		return fmt.Sprintf("the themes folder holds a file named %s, a CSS-only theme: rename or remove it first", name)
	}
	if fi, err := os.Stat(filepath.Join(dir, name+".css")); err == nil && !fi.IsDir() {
		return fmt.Sprintf("%s is a CSS-only theme here, %s.css: remove it first", name, name)
	}
	return ""
}

func writeFolder(dir, name string, files map[string][]byte) error {
	return fsx.ReplaceDir(filepath.Join(dir, name), func(tmp string) error {
		for f, data := range files {
			if strings.ContainsAny(f, `/\`) {
				return fmt.Errorf("%q is not a file name", f)
			}
			if err := os.WriteFile(filepath.Join(tmp, f), data, 0o644); err != nil {
				return err
			}
		}
		return os.WriteFile(filepath.Join(tmp, theme.InstalledFile), theme.InstalledRecord(files), 0o644)
	})
}

func (s *Server) installThemeRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !theme.ValidName(name) {
		httpx.WriteError(w, http.StatusNotFound, "unknown_theme", fmt.Sprintf("no theme %q to remove", name))
		return
	}
	switch err := s.Themes.Remove(name); {
	case errors.Is(err, theme.ErrBundled), errors.Is(err, theme.ErrMissing):
		httpx.WriteError(w, http.StatusNotFound, "unknown_theme", fmt.Sprintf("no theme %q to remove", name))
		return
	case errors.Is(err, theme.ErrInUse):
		httpx.WriteError(w, http.StatusConflict, worker.CodeInUse, name+" is the theme in use")
		return
	case err != nil:
		httpx.WriteError(w, http.StatusConflict, "read_only", err.Error())
		return
	}
	logx.Infof("install: removed theme %s from monloader", name)
	w.WriteHeader(http.StatusNoContent)
}

var installIdle = 60 * time.Second

const rereadLimit = 10 * time.Second

var removeLimit = 15 * time.Second

var installWake = 9 * time.Minute

type refusal struct {
	status int
	code   string
	msg    string
}

func (e *refusal) Error() string { return e.msg }

func writeInstallError(w http.ResponseWriter, name string, err error) {
	var ir *refusal
	if errors.As(err, &ir) {
		httpx.WriteError(w, ir.status, ir.code, ir.msg)
		return
	}
	workerAnswer(w, name, err)
}

// Everything is checked before anything reaches the worker.
func (s *Server) installTarget(w http.ResponseWriter, r *http.Request, file bool) (pool *tagger.Pool, wv tagger.WorkerView, ok bool) {
	pool, wv, entry, err := findTarget(r.PathValue("worker"), r.PathValue("model"), file)
	var ir *refusal
	if file && errors.As(err, &ir) && ir.code == worker.CodeUnknownModel {
		switch b, kerr := s.signed.Model(r.PathValue("model")); {
		case kerr == nil:
			pool, wv, entry, err = passModel(r.Context(), wv, r.PathValue("model"), b, "to take a model its release does not list")
		case errors.Is(kerr, registry.ErrStale):
			err = &refusal{http.StatusUnprocessableEntity, worker.CodeStaleManifest, staleManifest}
		}
	}
	if err == nil && file && !slices.ContainsFunc(entry.Files, func(f worker.CatalogFile) bool { return f.Filename == r.PathValue("file") }) {
		err = &refusal{http.StatusNotFound, worker.CodeUnknownFile, fmt.Sprintf("%s/%s has no file %q", wv.Name, entry.Name, r.PathValue("file"))}
	}
	if err == nil && file && r.ContentLength < 0 {
		err = &refusal{http.StatusLengthRequired, "length_required", "send the file's length"}
	}
	if err == nil {
		err = readyTarget(r.Context(), pool, wv)
	}
	if err != nil {
		writeInstallError(w, wv.Name, err)
		return nil, wv, false
	}
	return pool, wv, true
}

// Without a file to send, a model the worker holds outside its catalog is found
// too.
func findTarget(name, model string, file bool) (*tagger.Pool, tagger.WorkerView, worker.CatalogEntry, error) {
	pool := tagger.CurrentPool()
	i := slices.IndexFunc(pool.Workers(), func(v tagger.WorkerView) bool { return v.Name == name })
	if i < 0 {
		return nil, tagger.WorkerView{}, worker.CatalogEntry{}, &refusal{http.StatusNotFound, "unknown_worker", fmt.Sprintf("no worker %q", name)}
	}
	wv := pool.Workers()[i]
	catalog := pool.WorkerCatalog(name)
	j := slices.IndexFunc(catalog, func(e worker.CatalogEntry) bool { return e.Name == model })
	inModels := slices.ContainsFunc(slices.Concat(wv.Models, wv.Others), func(m worker.Model) bool { return m.Name == model })
	if j < 0 && (file || !inModels) {
		return nil, wv, worker.CatalogEntry{}, &refusal{http.StatusNotFound, worker.CodeUnknownModel, fmt.Sprintf("%s lists no model %q", name, model)}
	}
	var entry worker.CatalogEntry
	if j >= 0 {
		entry = catalog[j]
	}
	return pool, wv, entry, nil
}

// tooOld ends the refusal of a worker without the route.
func passModel(ctx context.Context, wv tagger.WorkerView, model string, b registry.Bundle, tooOld string) (*tagger.Pool, tagger.WorkerView, worker.CatalogEntry, error) {
	pool := tagger.CurrentPool()
	if err := readyTarget(ctx, pool, wv); err != nil {
		return nil, wv, worker.CatalogEntry{}, err
	}
	data, err := json.Marshal(b)
	if err != nil {
		return nil, wv, worker.CatalogEntry{}, err
	}
	client, _ := pool.InstallClient(wv.Name)
	switch err := client.PutRegistry(ctx, data); {
	case lacksRoute(err):
		return nil, wv, worker.CatalogEntry{}, &refusal{http.StatusConflict, "worker_too_old", wv.Name + " needs monworker v1.1.0 " + tooOld}
	case err != nil:
		return nil, wv, worker.CatalogEntry{}, err
	}
	logx.Infof("install: the registry's files of %s to %s", model, wv.Name)
	pool.Reread(ctx, wv.Name, rereadLimit)
	return findTarget(wv.Name, model, true)
}

// An older monworker answers a route it does not have with a 405, or a 404
// without a code.
func lacksRoute(err error) bool {
	var se *worker.StatusError
	return errors.As(err, &se) && (se.Status == http.StatusMethodNotAllowed || se.Status == http.StatusNotFound && se.Code == "")
}

func readyTarget(ctx context.Context, pool *tagger.Pool, wv tagger.WorkerView) error {
	switch installWorkerState(wv) {
	case install.WorkerPaused:
		return &refusal{http.StatusConflict, "worker_paused", wv.Name + " is paused"}
	case install.WorkerOffline:
		return &refusal{http.StatusConflict, "worker_offline", wv.Name + " does not answer"}
	case install.WorkerAsleep:
		ctx, cancel := context.WithTimeout(ctx, installWake)
		defer cancel()
		if err := pool.Wake(ctx, []string{wv.Name}, nil); err != nil {
			return &refusal{http.StatusGatewayTimeout, "worker_asleep", wv.Name + " did not come up: " + err.Error()}
		}
	}
	return nil
}

func workerAnswer(w http.ResponseWriter, name string, err error) {
	var se *worker.StatusError
	if errors.As(err, &se) {
		switch se.Status {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusInsufficientStorage:
			httpx.WriteError(w, se.Status, cmp.Or(se.Code, "worker_refused"), se.Msg)
			return
		}
		httpx.WriteError(w, http.StatusBadGateway, "worker_refused", fmt.Sprintf("the worker answered %d: %s", se.Status, se.Msg))
		return
	}
	logx.Warnf("install: worker %s: %v", name, err)
	httpx.WriteError(w, http.StatusBadGateway, "worker_refused", name+" stopped answering")
}

// workerError is err without the address of the worker name, which a call
// that got no answer quotes; the log has it.
func workerError(name string, err error) string {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err.Error()
	}
	logx.Warnf("install: worker %s: %v", name, err)
	return name + " stopped answering"
}

// idleReader cancels the send when no byte has moved for idle, until the
// last one: the worker's write after it takes as long as its disk does.
type idleReader struct {
	r     io.Reader
	timer *time.Timer
	idle  time.Duration
	left  int64
}

func (ir *idleReader) Read(p []byte) (int, error) {
	n, err := ir.r.Read(p)
	ir.left -= int64(n)
	switch {
	case err != nil || ir.left <= 0:
		ir.timer.Stop()
	case n > 0:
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
	rc := http.NewResponseController(w)
	var mu sync.Mutex
	idled, done := false, false
	timer := time.AfterFunc(installIdle, func() {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		idled = true
		cancel()
		_ = rc.SetReadDeadline(time.Now())
	})
	defer func() {
		mu.Lock()
		done = true
		mu.Unlock()
		timer.Stop()
	}()
	model, file := r.PathValue("model"), r.PathValue("file")
	err := client.PutModelFile(ctx, model, file, r.ContentLength, &idleReader{r: r.Body, timer: timer, idle: installIdle, left: r.ContentLength})
	if err != nil {
		mu.Lock()
		timedOut := idled
		mu.Unlock()
		if timedOut {
			httpx.WriteError(w, http.StatusRequestTimeout, "idle", fmt.Sprintf("no byte moved for %s", installIdle))
			return
		}
		if lacksRoute(err) {
			err = &refusal{http.StatusConflict, "worker_too_old", wv.Name + " needs monworker v1.1.0 to take a model file"}
		}
		writeInstallError(w, wv.Name, err)
		return
	}
	logx.Infof("install: %s/%s/%s from monloader", wv.Name, model, file)
	pool.Reread(r.Context(), wv.Name, 2*time.Second)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) installModelRegistry(w http.ResponseWriter, r *http.Request) {
	model := r.PathValue("model")
	_, wv, _, err := findTarget(r.PathValue("worker"), model, false)
	var ir *refusal
	if errors.As(err, &ir) && ir.code == "unknown_worker" {
		writeInstallError(w, wv.Name, err)
		return
	}
	b, err := s.signed.Model(model)
	switch {
	case errors.Is(err, registry.ErrStale):
		err = &refusal{http.StatusUnprocessableEntity, worker.CodeStaleManifest, staleManifest}
	case err != nil:
		err = &refusal{http.StatusConflict, "not_kept", "no registry files of " + model + " are kept here: monloader sends them with the manifest first"}
	default:
		_, _, _, err = passModel(r.Context(), wv, model, b, "to update a model's registry files")
	}
	if err != nil {
		writeInstallError(w, wv.Name, err)
		return
	}
	logx.Infof("install: updated the registry's files of %s on %s for monloader", model, wv.Name)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) installModelCheck(w http.ResponseWriter, r *http.Request) {
	pool, wv, ok := s.installTarget(w, r, false)
	if !ok {
		return
	}
	model := r.PathValue("model")
	pool.Reread(r.Context(), wv.Name, rereadLimit)
	defer pool.Reread(r.Context(), wv.Name, 2*time.Second)
	err := pool.CheckModel(r.Context(), wv.Name, model, checkPicture())
	if err != nil && r.Context().Err() != nil {
		logx.Infof("install: the check of %s on %s was left", model, wv.Name)
		return
	}
	if err != nil {
		why := workerError(wv.Name, err)
		pool.SetFailing(wv.Name, model, why)
		httpx.WriteJSON(w, http.StatusOK, install.Result{Reason: why})
		return
	}
	pool.SetFailing(wv.Name, model, "")
	s.reconcileTaggers()
	httpx.WriteJSON(w, http.StatusOK, install.Result{OK: true})
}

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
	off, err := s.removeModel(r.Context(), pool, wv.Name, model, func() error { return deleteModel(r.Context(), pool, wv.Name, model) })
	if lacksRoute(err) {
		err = &refusal{http.StatusConflict, "worker_too_old", wv.Name + " needs monworker v1.1.0 to remove a model"}
	}
	if err != nil {
		writeInstallError(w, wv.Name, err)
		return
	}
	logx.Infof("install: removed %s from %s for monloader", model, wv.Name)
	if off {
		logx.Infof("install: turned off tagger %q, its last working copy removed from %s", model, wv.Name)
	}
	w.WriteHeader(http.StatusNoContent)
}

func deleteModel(ctx context.Context, pool *tagger.Pool, name, model string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeLimit)
	defer cancel()
	client, _ := pool.InstallClient(name)
	return client.DeleteModel(ctx, model)
}

// The job runner's reservation keeps a job from sending the model frames
// meanwhile. A model of another kind takes part in no job, but may run for a
// plugin. off says an enabled tagger lost its last working copy.
func (s *Server) removeModel(ctx context.Context, pool *tagger.Pool, name, model string, remove func() error) (off bool, err error) {
	if pool.Upscales(name, model) {
		return false, &refusal{http.StatusConflict, worker.CodeInUse, name + " runs " + model + " for a plugin now"}
	}
	if slices.ContainsFunc(pool.Workers(), func(v tagger.WorkerView) bool {
		return v.Name == name && slices.ContainsFunc(v.Others, func(m worker.Model) bool { return m.Name == model })
	}) {
		if err := remove(); err != nil {
			return false, err
		}
		pool.SetFailing(name, model, "")
		pool.Reread(ctx, name, rereadLimit)
		return false, nil
	}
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
	res, err := s.jobs.Reserve()
	if err != nil {
		return false, &refusal{http.StatusConflict, "job_running", "a job is running; try again when it finishes"}
	}
	defer res.Release()
	if err := remove(); err != nil {
		return false, err
	}
	pool.SetFailing(name, model, "")
	pool.Reread(ctx, name, rereadLimit)
	if holders > 0 && !last {
		return false, nil
	}
	if err := s.WithConfig(func(c *config.Config) error {
		if holders == 0 {
			c.Tagger.Taggers = slices.DeleteFunc(c.Tagger.Taggers, func(t config.TaggerInstance) bool { return t.Name == model })
		} else if i := slices.IndexFunc(c.Tagger.Taggers, func(t config.TaggerInstance) bool { return t.Name == model }); i >= 0 {
			c.Tagger.Taggers[i].Enabled = false
		}
		return nil
	}); err != nil {
		return false, &refusal{http.StatusInternalServerError, monwire.CodeInternal, err.Error()}
	}
	return last, nil
}
