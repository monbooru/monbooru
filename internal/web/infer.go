package web

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/infer"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/install"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/plugin"
	"github.com/monbooru/monwire/worker"
)

const maxInferFile = 64 << 20

type inferAsk struct {
	model    string
	image    int64
	gallery  string
	path     string
	fileType string
	spooled  bool
}

func (s *Server) pluginInfer(next http.HandlerFunc) http.HandlerFunc {
	return s.PluginAuth(func(w http.ResponseWriter, r *http.Request) {
		p, _ := s.Plugin(plugins.Of(r))
		if m, ok := p.Approved(); !ok || !slices.Contains(m.Grants, plugin.GrantInfer) {
			httpx.WriteError(w, http.StatusForbidden, monwire.CodeInsufficientScope, p.Name+" was not approved with the infer grant")
			return
		}
		next(w, r)
	}, web.Contract2Classes...)
}

func (s *Server) inferPost(w http.ResponseWriter, r *http.Request) {
	tok := apitoken.Of(r)
	if err := s.infers.Room(tok.ID); err != nil {
		writeInferError(w, err)
		return
	}
	ask, err := s.readInfer(w, r)
	if ask.spooled {
		defer func() { _ = os.Remove(ask.path) }()
	}
	var id string
	if err == nil {
		id, err = s.startInfer(r.Context(), tok.ID, plugins.Of(r), ask)
	}
	if err != nil {
		writeInferError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]string{"job": id})
}

func (s *Server) startInfer(ctx context.Context, token, name string, ask inferAsk) (string, error) {
	p, _ := s.Plugin(name)
	if m, ok := p.Approved(); !ok || !slices.Contains(m.Models, ask.model) {
		return "", &refusal{http.StatusForbidden, "model_not_approved", fmt.Sprintf("%s was not approved to run %q", name, ask.model)}
	}
	if s.signed.Withdraws("plugins", name) {
		return "", &refusal{http.StatusConflict, worker.CodeWithdrawn, name + " is " + install.ReasonWithdrawn}
	}
	pool := tagger.CurrentPool()
	m, err := pool.Upscaler(ask.model, p.Workers)
	if u, ok := errors.AsType[*tagger.Unavailable](err); ok && u.Code == tagger.CodeNoModel {
		// A model put on a worker since the last refresh is not known yet.
		glance, cancel := context.WithTimeout(ctx, 2*time.Second)
		pool.Glance(glance)
		cancel()
		m, err = pool.Upscaler(ask.model, p.Workers)
	}
	if err != nil {
		return "", err
	}
	if ask.path == "" {
		if ask.path, ask.fileType, err = s.inferImage(ask.gallery, ask.image); err != nil {
			return "", err
		}
	}
	frame, err := s.inferFrame(ask, m)
	if err != nil {
		return "", err
	}
	id, err := s.infers.Add(infer.Call{Token: token, Plugin: name, Model: ask.model, Gallery: ask.gallery, Image: ask.image, Frame: frame})
	if err != nil {
		_ = os.Remove(frame)
		return "", err
	}
	// A plugin turned off since the call came has had its jobs ended.
	if s.cfgSnapshot().Auth.Tokens.ByID(token) == nil {
		_ = s.infers.Drop(token, id)
		return "", &refusal{http.StatusUnauthorized, monwire.CodeUnauthorized, "the token was revoked"}
	}
	return id, nil
}

func (s *Server) inferImage(name string, id int64) (path, fileType string, err error) {
	s.Set.RLock()
	defer s.Set.RUnlock()
	cx := s.Get(name)
	if cx == nil {
		return "", "", &refusal{http.StatusBadRequest, "invalid_gallery", "unknown gallery: " + name}
	}
	err = cx.DB.Read.QueryRow(`SELECT canonical_path, file_type FROM images WHERE id = ?`, id).Scan(&path, &fileType)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !files.NamedInside(cx.GalleryPath, path) {
		err = &refusal{http.StatusNotFound, monwire.CodeNotFound, "image not found"}
	}
	if err == nil {
		if _, serr := os.Stat(path); serr != nil {
			err = &refusal{http.StatusNotFound, monwire.CodeNotFound, "image file not found"}
		}
	}
	return path, fileType, err
}

// inferDir is where the pictures of the infer calls wait. No gallery can take
// its name; a start empties it of what a killed monbooru left.
func (s *Server) inferDir() string { return filepath.Join(s.dataPath(), ".infer") }

func (s *Server) inferTemp(pattern string) (*os.File, error) {
	if err := os.MkdirAll(s.inferDir(), 0o700); err != nil {
		return nil, err
	}
	return os.CreateTemp(s.inferDir(), pattern)
}

// inferFrame writes the PNG the worker gets to a file, one at a time: a
// picture to upscale takes some 100 MB while it is read.
func (s *Server) inferFrame(ask inferAsk, m worker.Model) (string, error) {
	s.inferFrames.Lock()
	defer s.inferFrames.Unlock()
	f, err := s.inferTemp("frame-*.png")
	if err != nil {
		return "", err
	}
	err = tagger.UpscaleFrame(f, ask.path, ask.fileType, m.Scale, m.Input.Fill)
	if err = cmp.Or(err, f.Close()); err == nil {
		return f.Name(), nil
	}
	_ = os.Remove(f.Name())
	switch {
	case errors.Is(err, tagger.ErrFrameTooLarge):
		err = &refusal{http.StatusRequestEntityTooLarge, worker.CodeTooLarge, strings.TrimPrefix(err.Error(), tagger.ErrFrameTooLarge.Error()+": ")}
	case errors.Is(err, tagger.ErrNoPicture):
		err = &refusal{http.StatusUnsupportedMediaType, "unsupported_type", err.Error()}
	default:
		err = &refusal{http.StatusUnprocessableEntity, "unreadable_picture", "the picture does not read: " + err.Error()}
	}
	return "", err
}

func (s *Server) readInfer(w http.ResponseWriter, r *http.Request) (ask inferAsk, err error) {
	media, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media == "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, maxInferFile+1<<20)
		return s.readInferForm(multipart.NewReader(r.Body, params["boundary"]))
	}
	var body struct {
		Model   string `json:"model"`
		ImageID int64  `json:"image_id"`
	}
	if !httpx.DecodeJSON(w, r, &body, 1<<16) {
		return ask, errAnswered
	}
	ask.model, ask.image = body.Model, body.ImageID
	ask.gallery = cmp.Or(strings.TrimSpace(r.URL.Query().Get("gallery")), strings.TrimSpace(r.Header.Get(s.O.GalleryHeader)), s.ActiveGallery())
	if ask.model == "" || ask.image <= 0 {
		return ask, badInfer("model and image_id are needed, or a multipart body with model and file")
	}
	return ask, nil
}

var errAnswered = errors.New("answered")

func badInfer(msg string) error {
	return &refusal{http.StatusBadRequest, monwire.CodeInvalidRequest, msg}
}

func (s *Server) readInferForm(mr *multipart.Reader) (ask inferAsk, err error) {
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ask, cmp.Or(inferFileTooLarge(err), badInfer("invalid multipart body"))
		}
		switch {
		case part.FormName() == "model":
			name, err := io.ReadAll(io.LimitReader(part, 256))
			if err != nil {
				return ask, badInfer("invalid multipart body")
			}
			ask.model = strings.TrimSpace(string(name))
		case part.FormName() == loader.FieldFile && !ask.spooled:
			if ask, err = s.spoolInfer(ask, part); err != nil {
				return ask, err
			}
		}
	}
	if ask.model == "" || !ask.spooled {
		return ask, badInfer("model and file are needed")
	}
	if ask.fileType, err = picture.MagicFileType(ask.path); err != nil {
		return ask, &refusal{http.StatusUnsupportedMediaType, "unsupported_type", "the file is no picture monbooru reads"}
	}
	return ask, nil
}

func (s *Server) spoolInfer(ask inferAsk, part io.Reader) (inferAsk, error) {
	f, err := s.inferTemp("file-*.tmp")
	if err != nil {
		return ask, err
	}
	ask.path, ask.spooled = f.Name(), true
	n, err := io.Copy(f, io.LimitReader(part, maxInferFile+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxInferFile {
		err = &http.MaxBytesError{Limit: maxInferFile}
	}
	if err != nil {
		return ask, cmp.Or(inferFileTooLarge(err), badInfer("the file did not arrive whole"))
	}
	return ask, nil
}

func inferFileTooLarge(err error) error {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return &refusal{http.StatusRequestEntityTooLarge, monwire.CodeFileTooLarge, "the file is 64 MiB at most"}
	}
	return nil
}

func writeInferError(w http.ResponseWriter, err error) {
	var no *refusal
	var off *tagger.Unavailable
	switch {
	case errors.Is(err, errAnswered):
	case errors.As(err, &no):
		httpx.WriteError(w, no.status, no.code, no.msg)
	case errors.As(err, &off):
		httpx.WriteError(w, http.StatusConflict, off.Code, off.Reason)
	case errors.Is(err, infer.ErrFull):
		httpx.WriteError(w, http.StatusTooManyRequests, "too_many_jobs", err.Error())
	case errors.Is(err, infer.ErrGone):
		httpx.WriteError(w, http.StatusNotFound, worker.CodeJobGone, err.Error())
	case errors.Is(err, infer.ErrNotDone):
		httpx.WriteError(w, http.StatusConflict, worker.CodeNotDone, err.Error())
	default:
		logx.Warnf("infer: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, monwire.CodeInternal, err.Error())
	}
}

func (s *Server) inferGet(w http.ResponseWriter, r *http.Request) {
	at, err := s.infers.Progress(apitoken.Of(r).ID, r.PathValue("job"))
	if err != nil {
		writeInferError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, at)
}

func (s *Server) inferResult(w http.ResponseWriter, r *http.Request) {
	body, size, err := s.infers.Result(r.Context(), apitoken.Of(r).ID, r.PathValue("job"))
	switch {
	case errors.Is(err, infer.ErrGone), errors.Is(err, infer.ErrNotDone):
		writeInferError(w, err)
		return
	case err != nil:
		logx.Warnf("infer: %v", err)
		httpx.WriteError(w, http.StatusBadGateway, "worker_refused", "the worker that holds the result stopped answering")
		return
	}
	defer func() { _ = body.Close() }()
	w.Header().Set("Content-Type", "image/png")
	if size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	if _, err := io.Copy(w, body); err != nil {
		logx.Debugf("infer: result of %s: %v", r.PathValue("job"), err)
	}
}

func (s *Server) inferDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.infers.Drop(apitoken.Of(r).ID, r.PathValue("job")); err != nil {
		writeInferError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) endInfers() {
	s.cfgMu.RLock()
	tokens := slices.Clone(s.cfg.Auth.Tokens)
	s.cfgMu.RUnlock()
	s.infers.Keep(func(id string) bool { return tokens.ByID(id) != nil })
}

func (s *Server) pluginWorkers(name string) []string {
	p, _ := s.Plugin(name)
	return p.Workers
}

func (s *Server) pluginWorkersPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	var named []string
	if r.FormValue("mode") == "named" {
		for _, v := range tagger.CurrentPool().Workers() {
			if slices.Contains(r.Form["worker"], v.Name) {
				named = append(named, v.Name)
			}
		}
		if len(named) == 0 {
			w.Header().Set("HX-Reswap", "none")
			shell.WriteActionFlash(w, "err", "Tick a worker.")
			return
		}
	}
	err := s.WithConfig(func(c *config.Config) error {
		p := c.FindPlugin(name)
		if p == nil {
			return web.ErrNotInstalled
		}
		p.Workers = nil
		if m, _ := p.Approved(); slices.Contains(m.Grants, plugin.GrantInfer) {
			p.Workers = named
		}
		return nil
	})
	if err != nil {
		s.RenderPluginRows(w, r, false)
		shell.WriteActionFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("plugins: %s runs on %s, from %s", name, cmp.Or(strings.Join(named, ", "), "any worker"), session.ClientIP(r))
	s.RenderPluginRows(w, r, false)
	shell.WriteActionFlash(w, "ok", "Saved.")
}
