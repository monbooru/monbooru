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
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/fsx"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/manifest"
	"github.com/monbooru/monbooru/internal/shared/webui"
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger"
	webFS "github.com/monbooru/monbooru/web"
)

const maxThemeTar = 1 << 20

var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// installAuth admits monloader's paired token while the switch is on, and to
// off, when there is one, while it is not.
func (s *Server) installAuth(next, off http.HandlerFunc) http.HandlerFunc {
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
			contract.WriteError(w, http.StatusForbidden, contract.CodeInstallNotAllowed, "only the paired monloader installs")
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
	contract.WriteError(w, http.StatusForbidden, contract.CodeInstallNotAllowed, "installs are off on monloader's row in Settings -> Plugins")
}

type installWorker struct {
	Name      string                  `json:"name"`
	State     string                  `json:"state"`
	Version   string                  `json:"version,omitempty"`
	FreeBytes *int64                  `json:"free_bytes,omitempty"`
	Writable  bool                    `json:"writable"`
	Catalog   []worker.CatalogEntry   `json:"catalog"`
	Models    []contract.InstallModel `json:"models"`
}

type installView struct {
	Allowed       bool                            `json:"allowed"`
	Version       string                          `json:"version"`
	Platform      string                          `json:"platform"`
	Themes        []contract.InstallTheme         `json:"themes"`
	Plugins       []contract.InstallPlugin        `json:"plugins"`
	ListedPlugins map[string]contract.PluginAsset `json:"listed_plugins"`
	Signed        bool                            `json:"signed"`
	Workers       []installWorker                 `json:"workers"`
}

func (s *Server) installGet(w http.ResponseWriter, r *http.Request) {
	v := installView{Allowed: true, Version: Version, Platform: runtime.GOOS + "_" + runtime.GOARCH,
		Themes: s.installThemes(), Plugins: s.installPlugins(), ListedPlugins: map[string]contract.PluginAsset{}, Signed: true, Workers: s.installWorkers()}
	maps.Copy(v.ListedPlugins, listedPlugins())
	contract.WriteJSON(w, http.StatusOK, v)
}

// installGetOff lists the plugins monloader installed before the switch went
// off, so it goes on passing the manifest that may withdraw them.
func (s *Server) installGetOff(w http.ResponseWriter, _ *http.Request) {
	byHand := func(p contract.InstallPlugin) bool { return p.SHA256 == "" }
	contract.WriteJSON(w, http.StatusOK, map[string]any{"allowed": false, "signed": true, "plugins": slices.DeleteFunc(s.installPlugins(), byHand)})
}

const maxBundle = 4 << 20

const staleManifest = "the registry's signed list is more than 7 days old"

func (s *Server) installManifestPut(w http.ResponseWriter, r *http.Request) {
	var b manifest.Bundle
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBundle)).Decode(&b)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		contract.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "the registry's bundle is 4 MiB at most")
		return
	case err != nil:
		contract.WriteError(w, http.StatusBadRequest, contract.CodeInvalidRequest, "not the registry's bundle: "+err.Error())
		return
	case len(b.Files) > 0 && !s.cfgSnapshot().Monloader.AllowInstall:
		installsOff(w)
		return
	}
	switch newer, err := s.signed.Accept(b); {
	case errors.Is(err, manifest.ErrOlder):
		contract.WriteError(w, http.StatusConflict, "older_manifest", err.Error())
	case errors.Is(err, manifest.ErrStale):
		contract.WriteError(w, http.StatusConflict, "stale_manifest", staleManifest)
	case errors.Is(err, manifest.ErrSignature), errors.Is(err, manifest.ErrFormat), errors.Is(err, manifest.ErrNotListed):
		contract.WriteError(w, http.StatusUnprocessableEntity, "bad_manifest", err.Error())
	case err != nil:
		logx.Warnf("install: %v", err)
		contract.WriteError(w, http.StatusInternalServerError, "internal_error", err.Error())
	default:
		if len(b.Files) == 0 {
			logx.Infof("install: the registry's signed manifest from monloader")
		} else {
			logx.Infof("install: the registry's signed manifest from monloader, with %s", strings.Join(slices.Sorted(maps.Keys(b.Files)), ", "))
		}
		s.turnOffWithdrawn()
		if newer {
			s.passManifest(r.Context(), b.Signed)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) installThemes() []contract.InstallTheme {
	themes, _ := webui.ListThemes(builtinThemes, s.themesDir())
	active := s.themes.ActiveIn(themes).Name
	out := []contract.InstallTheme{}
	for _, t := range themes {
		it := contract.InstallTheme{Name: t.Name, Builtin: builtinTheme(t.Name), Active: t.Name == active}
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

func (s *Server) installPlugins() []contract.InstallPlugin {
	out := []contract.InstallPlugin{}
	waiting := map[string]bool{}
	for _, req := range append(s.pairs.ListPending(), s.pairs.ListApproved()...) {
		waiting[req.App] = true
	}
	for _, p := range s.effectivePlugins() {
		if !p.Installed && p.Refused == "" {
			continue
		}
		ip := contract.InstallPlugin{Name: p.Name, State: contract.InstallInstalled, SHA256: p.Archive()}
		run := s.peers.State(p.Name)
		switch {
		case p.Refused != "":
			ip.State, ip.Reason = contract.InstallFailing, p.Refused
		case !p.Enabled && s.signed.Withdraws("plugins", p.Name):
			ip.Reason = contract.ReasonWithdrawn
		case p.Contract2():
			state, why := s.contract2State(p)
			if p.Enabled || state == contract.InstallAsksMore {
				ip.State, ip.Reason = state, why
			}
		case waiting[p.Name]:
			ip.State = contract.InstallWaiting
		case !p.Enabled:
		case run == contract.InstallRunning || run == contract.InstallStopped:
			ip.State = run
		default:
			ip.State, ip.Reason = contract.InstallFailing, run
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
		return contract.WorkerPaused
	case v.OnDemand && !v.InUse:
		return contract.WorkerAsleep
	case v.Up:
		return contract.WorkerOnline
	}
	return contract.WorkerOffline
}

func (s *Server) installWorkers() []installWorker {
	pool := tagger.CurrentPool()
	enabled := s.taggerEnabled()
	out := []installWorker{}
	for _, v := range pool.Workers() {
		iw := installWorker{Name: v.Name, State: installWorkerState(v), Version: v.Info.Version, Writable: v.Info.ModelsWritable,
			Catalog: pool.WorkerCatalog(v.Name), Models: []contract.InstallModel{}}
		if v.Up {
			iw.FreeBytes = v.Info.FreeBytes
		}
		if iw.Catalog == nil {
			iw.Catalog = []worker.CatalogEntry{}
		}
		iw.Models = modelStates(slices.Concat(v.Models, v.Others), iw.Catalog, enabled, func(m string) string { return s.failing(v.Name, m) })
		for i, m := range iw.Models {
			if m.Kind == "" && m.Reason == "" && !m.Enabled && s.signed.Withdraws("taggers", m.Name) {
				iw.Models[i].Reason = contract.ReasonWithdrawn
			}
		}
		out = append(out, iw)
	}
	return out
}

// modelStates reads a worker's models: installed when ready or while its
// worker reads the weights of a complete folder, partial when not and its
// catalog still lists files missing for it, failing otherwise or when its
// last check failed.
func modelStates(models []worker.Model, catalog []worker.CatalogEntry, enabled map[string]bool, failed func(string) string) []contract.InstallModel {
	out := []contract.InstallModel{}
	for _, m := range models {
		im := contract.InstallModel{Name: m.Name, State: contract.InstallInstalled}
		if m.Kind == "" || m.Kind == worker.KindTagger {
			im.Enabled = enabled[m.Name]
		} else {
			im.Kind = m.Kind
		}
		if why := failed(m.Name); why != "" {
			im.State, im.Reason = contract.InstallFailing, why
		}
		switch {
		case tagger.ReadingWeights(m):
			im.State, im.Reason = contract.InstallInstalled, m.Reason
		case !m.Ready:
			im.State, im.Reason = contract.InstallFailing, m.Reason
			if i := slices.IndexFunc(catalog, func(e worker.CatalogEntry) bool { return e.Name == m.Name }); i >= 0 && catalog[i].Command != "" {
				im.State, im.Reason = contract.InstallPartial, ""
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

func tarError(err error, why string) error {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return err
	}
	return themeRefusal("%s", why)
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
			return nil, tarError(err, "not a tar")
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir && (name == "" || name == "/") {
			continue
		}
		switch {
		case h.Typeflag != tar.TypeReg:
			return nil, themeRefusal("%s is not a plain file", h.Name)
		case !slices.Contains(webui.ThemeFiles(), name):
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
	if err := webui.CheckTheme(string(css)); err != nil {
		return nil, themeRefusal("theme.css: %v", err)
	}
	return files, nil
}

func (s *Server) installThemePut(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !webui.ValidThemeName(name) || builtinTheme(name) {
		contract.WriteError(w, http.StatusUnprocessableEntity, "bad_name", fmt.Sprintf("%q is not a name a theme can take here", name))
		return
	}
	if why := cssThemeClash(s.themesDir(), name); why != "" {
		contract.WriteError(w, http.StatusConflict, "name_taken", why)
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

func cssThemeClash(dir, name string) string {
	if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && !fi.IsDir() {
		return fmt.Sprintf("the themes folder holds a file named %s, a CSS-only theme: rename or remove it first", name)
	}
	if fi, err := os.Stat(filepath.Join(dir, name+".css")); err == nil && !fi.IsDir() {
		return fmt.Sprintf("%s is a CSS-only theme here, %s.css: remove it first", name, name)
	}
	return ""
}

// writeFolder puts files in dir/name, a reader never seeing half of it.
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
		return nil
	})
}

func (s *Server) installThemeRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !webui.ValidThemeName(name) {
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

// rereadLimit bounds the reading of a worker a call changed.
const rereadLimit = 10 * time.Second

// removeLimit bounds a worker's answer to a removal.
var removeLimit = 15 * time.Second

// installWake bounds the wait for an on-demand worker to come up.
var installWake = 9 * time.Minute

// refusal is an answer a step of a handler decides and its caller writes.
type refusal struct {
	status int
	code   string
	msg    string
}

func (e *refusal) Error() string { return e.msg }

// writeInstallError writes a refusal as it is and a worker's answer through
// workerAnswer.
func writeInstallError(w http.ResponseWriter, name string, err error) {
	var ir *refusal
	if errors.As(err, &ir) {
		contract.WriteError(w, ir.status, ir.code, ir.msg)
		return
	}
	workerAnswer(w, name, err)
}

// installTarget reads W, M and F against monbooru's own list, W's catalog
// and M's files, and gets W up, before anything reaches the worker.
func (s *Server) installTarget(w http.ResponseWriter, r *http.Request, file bool) (pool *tagger.Pool, wv tagger.WorkerView, ok bool) {
	pool, wv, entry, err := findTarget(r.PathValue("worker"), r.PathValue("model"), file)
	var ir *refusal
	if file && errors.As(err, &ir) && ir.code == "unknown_model" {
		switch b, kerr := s.signed.Model(r.PathValue("model")); {
		case kerr == nil:
			pool, wv, entry, err = passModel(r.Context(), wv, r.PathValue("model"), b, "to take a model its release does not list")
		case errors.Is(kerr, manifest.ErrStale):
			err = &refusal{http.StatusUnprocessableEntity, "stale_manifest", staleManifest}
		}
	}
	if err == nil && file && !slices.ContainsFunc(entry.Files, func(f worker.CatalogFile) bool { return f.Filename == r.PathValue("file") }) {
		err = &refusal{http.StatusNotFound, "unknown_file", fmt.Sprintf("%s/%s has no file %q", wv.Name, entry.Name, r.PathValue("file"))}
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

// findTarget reads W against monbooru's own list and M against W's catalog,
// or, without a file to send, against the models W lists too.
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
		return nil, wv, worker.CatalogEntry{}, &refusal{http.StatusNotFound, "unknown_model", fmt.Sprintf("%s lists no model %q", name, model)}
	}
	var entry worker.CatalogEntry
	if j >= 0 {
		entry = catalog[j]
	}
	return pool, wv, entry, nil
}

// passModel sends a model's registry files, with the signed manifest, to
// a worker, then reads the worker's catalog again; tooOld ends the refusal
// of a worker without the route.
func passModel(ctx context.Context, wv tagger.WorkerView, model string, b manifest.Bundle, tooOld string) (*tagger.Pool, tagger.WorkerView, worker.CatalogEntry, error) {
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

// lacksRoute is a worker's answer to a route it does not have, as a
// monworker before v1.1.0 answers its registry, file and removal routes.
func lacksRoute(err error) bool {
	var se *worker.StatusError
	return errors.As(err, &se) && (se.Status == http.StatusMethodNotAllowed || se.Status == http.StatusNotFound && se.Code == "")
}

// readyTarget refuses a paused or offline worker and wakes an on-demand
// one.
func readyTarget(ctx context.Context, pool *tagger.Pool, wv tagger.WorkerView) error {
	switch installWorkerState(wv) {
	case contract.WorkerPaused:
		return &refusal{http.StatusConflict, "worker_paused", wv.Name + " is paused"}
	case contract.WorkerOffline:
		return &refusal{http.StatusConflict, "worker_offline", wv.Name + " does not answer"}
	case contract.WorkerAsleep:
		ctx, cancel := context.WithTimeout(ctx, installWake)
		defer cancel()
		if err := pool.Wake(ctx, []string{wv.Name}, nil); err != nil {
			return &refusal{http.StatusGatewayTimeout, "worker_asleep", wv.Name + " did not come up: " + err.Error()}
		}
	}
	return nil
}

// workerAnswer writes the worker's refusal as it is when it is one the
// install routes name, else 502 worker_refused; an error that is no answer
// goes to the log, the caller told the worker stopped answering.
func workerAnswer(w http.ResponseWriter, name string, err error) {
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
	logx.Warnf("install: worker %s: %v", name, err)
	contract.WriteError(w, http.StatusBadGateway, "worker_refused", name+" stopped answering")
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
			contract.WriteError(w, http.StatusRequestTimeout, "idle", fmt.Sprintf("no byte moved for %s", installIdle))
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
	case errors.Is(err, manifest.ErrStale):
		err = &refusal{http.StatusUnprocessableEntity, "stale_manifest", staleManifest}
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
		contract.WriteJSON(w, http.StatusOK, contract.InstallCheck{Reason: why})
		return
	}
	pool.SetFailing(wv.Name, model, "")
	s.reconcileTaggers()
	contract.WriteJSON(w, http.StatusOK, contract.InstallCheck{OK: true})
}

// checkPicture is the built-in picture a check runs the model on.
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

// deleteModel has the worker name remove model, and goes on when ctx ends.
func deleteModel(ctx context.Context, pool *tagger.Pool, name, model string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeLimit)
	defer cancel()
	client, _ := pool.InstallClient(name)
	return client.DeleteModel(ctx, model)
}

// removeModel removes model from the worker name through remove, holding
// the job runner's reservation so no job sends it frames meanwhile. An
// enabled tagger whose last working copy goes is turned off, and off says
// so; its entry goes once no other worker holds it. A model of another kind
// takes part in no job, but may run for a plugin.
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
	if err := s.withConfig(func(c *config.Config) error {
		if holders == 0 {
			c.Tagger.Taggers = slices.DeleteFunc(c.Tagger.Taggers, func(t config.TaggerInstance) bool { return t.Name == model })
		} else if i := slices.IndexFunc(c.Tagger.Taggers, func(t config.TaggerInstance) bool { return t.Name == model }); i >= 0 {
			c.Tagger.Taggers[i].Enabled = false
		}
		return nil
	}); err != nil {
		return false, &refusal{http.StatusInternalServerError, "internal_error", err.Error()}
	}
	return last, nil
}
