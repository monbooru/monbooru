package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/galleryio"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

type importRequest struct {
	name, format string
	merge        bool
	upload       io.Reader
	path         string
	size         int64
	added        string
}

type importResult struct {
	msg string
	err error
}

var importAnswerWait = 5 * time.Second

func (s *Library[C]) startImport(req importRequest) (<-chan importResult, error) {
	jobType := jobs.JobTypeMerge
	if !req.merge {
		jobType = jobs.JobTypeImport
		if err := s.set.CanReplace(req.name); err != nil {
			return nil, err
		}
	}
	if err := s.jobs.Start(jobType, req.name); err != nil {
		return nil, gallery.ErrJobRunning
	}
	s.jobs.KeepResult()
	cx := s.set.Get(req.name)
	if cx == nil || req.merge && cx.Closed() {
		err := fmt.Errorf("unknown gallery %q", req.name)
		s.jobs.Fail(err.Error())
		return nil, err
	}
	src, err := s.importSource(req, filepath.Dir(cx.DBPath))
	if err != nil {
		if errors.Is(err, errUploadCut) {
			s.jobs.CompletePartial(err.Error())
		} else {
			s.jobs.Fail(err.Error())
		}
		return nil, err
	}
	done := make(chan importResult, 1)
	go func() {
		if src != req.path {
			defer func() { _ = os.Remove(src) }()
		}
		var res importResult
		if req.merge {
			res = s.runMerge(cx, req.format, src)
		} else {
			res = s.runReplace(req, src)
		}
		done <- res
	}()
	return done, nil
}

const createdOnly = "Gallery created. Import failed: "

const noServerFile = " is not in the import folder any more: open this again to see what is."

func (s *Library[C]) importSource(req importRequest, dataDir string) (string, error) {
	if req.path == "" {
		return s.storeImport(dataDir, req.upload, req.size, "receiving")
	}
	if req.format != "db" {
		return req.path, nil
	}
	f, err := os.Open(req.path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	tmp, err := s.storeImport(dataDir, f, req.size, "copying")
	if errors.Is(err, errUploadCut) {
		err = fmt.Errorf("%s could not be read to its end", filepath.Base(req.path))
	}
	return tmp, err
}

var errUploadCut = errors.New("the upload stopped before its end: nothing was imported")

type uploadReader struct {
	r    io.Reader
	tick func(read int64)
	read int64
	next time.Time
	err  error
}

func (u *uploadReader) Read(p []byte) (int, error) {
	n, err := u.r.Read(p)
	u.read += int64(n)
	if err != nil && err != io.EOF {
		u.err = err
	}
	if now := time.Now(); now.After(u.next) {
		u.next = now.Add(time.Second)
		u.tick(u.read)
	}
	return n, err
}

func (s *Library[C]) storeImport(dataDir string, upload io.Reader, size int64, verb string) (string, error) {
	tmp, err := os.CreateTemp(dataDir, "import-*.upload")
	if err != nil {
		return "", fmt.Errorf("create temp: %w", err)
	}
	src := &uploadReader{r: upload, tick: func(read int64) {
		msg := verb + " " + webui.HumanBytes(read)
		if size > 0 {
			msg += " of " + webui.HumanBytes(size)
		}
		s.jobs.Update(0, 0, msg)
	}}
	_, err = io.Copy(tmp, src)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		return tmp.Name(), nil
	}
	_ = os.Remove(tmp.Name())
	if src.err != nil {
		return "", errUploadCut
	}
	return "", fmt.Errorf("store the file: %w", err)
}

func (s *Library[C]) runReplace(req importRequest, tmpPath string) importResult {
	ctx := s.jobs.Context()
	var leftOut int
	cx, err := s.set.Replace(req.name, func(dbPath, thumbnailsPath string, bound *files.Boundary, quiesce func() error) error {
		var err error
		leftOut, err = galleryio.ApplyImport(req.format, tmpPath, dbPath, thumbnailsPath, bound, s.maxFileSizeMB(), galleryio.ReplaceRun{
			Ctx: ctx,
			Quiesce: func() error {
				if err := s.jobs.Commit(); err != nil {
					return err
				}
				return quiesce()
			},
			Progress: s.jobs.Update,
		})
		return err
	})
	s.jobs.Uncommit()
	if err != nil {
		end := s.jobs.Fail
		if errors.Is(err, context.Canceled) {
			err, end = errors.New("import cancelled: nothing was changed"), s.jobs.CompletePartial
		}
		if req.added != "" {
			s.queueGlobalPull(req.name)
			err = errors.New(createdOnly + err.Error())
		}
		end(err.Error())
		return importResult{err: err}
	}
	logx.Infof("gallery: imported %q (format=%s)", req.name, req.format)

	// The import wiped the thumbnails directory.
	var rebuilt, failed, total int
	if s.o.RedrawThumbs != nil {
		var err error
		rebuilt, failed, total, err = s.o.RedrawThumbs(ctx, cx, func(processed, total int) {
			s.jobs.Update(processed, total, "making thumbnails")
		})
		if err != nil {
			logx.Warnf("gallery %q: post-import thumbnails: %v", req.name, err)
		}
	}
	msg := "Gallery " + req.name + " imported and now active."
	if req.added != "" {
		msg = req.added
	}
	msg += leftOutNote(leftOut)
	if made := rebuilt + failed; made < total {
		msg += fmt.Sprintf(" Thumbnails stopped at %d of %d: Maintenance rebuilds them.", made, total)
	} else if failed > 0 {
		msg += fmt.Sprintf(" %d thumbnail%s failed.", failed, webui.Plural(failed, "", "s"))
	}
	s.queueGlobalPull(req.name)
	s.jobs.Complete(msg)
	return importResult{msg: msg}
}

func (s *Library[C]) answerImport(w http.ResponseWriter, name string, done <-chan importResult) {
	select {
	case res := <-done:
		if res.err != nil {
			shell.WriteInlineFlash(w, "err", res.err.Error())
			return
		}
		shell.WriteInlineFlash(w, "ok", res.msg)
	case <-time.After(importAnswerWait):
		shell.WriteInlineFlashHTML(w, "ok", `<span data-import-running>Importing into `+html.EscapeString(name)+`. You can leave this page.</span>`)
	}
}

func leftOutNote(leftOut int) string {
	if leftOut == 0 {
		return ""
	}
	if leftOut == 1 {
		return " 1 file in the archive sits in a folder this gallery leaves out and was not extracted."
	}
	return fmt.Sprintf(" %d files in the archive sit in folders this gallery leaves out and were not extracted.", leftOut)
}

func (s *Library[C]) settingsGalleryExport(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	withImages := r.URL.Query().Get("with_images") == "true"

	if s.get(name) == nil {
		http.Error(w, "unknown gallery", http.StatusNotFound)
		return
	}
	switch format {
	case "db", "json", "light":
	default:
		http.Error(w, "format must be db, json, or light", http.StatusBadRequest)
		return
	}

	filename, contentType := exportFilename(name, format, withImages)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)

	var err error
	switch {
	case format == "light" && withImages:
		err = s.exportGallery(name, func(cx *gallery.Gallery) error { return galleryio.ExportGalleryLight(cx.Handle, w) })
	case format == "light":
		err = s.exportGallery(name, func(cx *gallery.Gallery) error { return galleryio.ExportGalleryLightManifest(cx.Handle, w) })
	case withImages:
		err = s.exportGallery(name, func(cx *gallery.Gallery) error { return galleryio.ExportGalleryArchive(cx.Handle, format, w) })
	case format == "db":
		err = s.exportGallery(name, func(cx *gallery.Gallery) error { return galleryio.ExportGalleryDB(cx.Handle, w) })
	case format == "json":
		err = s.exportGallery(name, func(cx *gallery.Gallery) error { return galleryio.ExportGalleryJSON(cx.Handle, w, nil) })
	}
	if err != nil {
		logx.Warnf("gallery export %q: %v", name, err)
		// The headers are out: a clean end would pass a truncated file
		// off as whole.
		panic(http.ErrAbortHandler)
	}
}

func exportFilename(name, format string, withImages bool) (string, string) {
	if format == "light" && withImages {
		return name + "-light.zip", "application/zip"
	}
	if format == "light" {
		return name + "-light.json", "application/json"
	}
	if withImages {
		return name + ".zip", "application/zip"
	}
	switch format {
	case "db":
		return name + ".db", "application/vnd.sqlite3"
	case "json":
		return name + ".json", "application/json"
	}
	return name, "application/octet-stream"
}

// The file part comes back unread, so an upload streams instead of spooling
// to a temp file.
func readFieldsToFile(mr *multipart.Reader) (map[string]string, *multipart.Part, error) {
	const maxFieldBytes = 1 << 20
	fields := map[string]string{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return fields, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		if part.FileName() != "" {
			return fields, part, nil
		}
		body, err := io.ReadAll(io.LimitReader(part, maxFieldBytes))
		_ = part.Close()
		if err != nil {
			return nil, nil, err
		}
		fields[part.FormName()] = strings.TrimSpace(string(body))
	}
}

// Parts are read in order so the name check runs before the file is
// consumed: the form must put mode and confirm_name ahead of the file.
func (s *Library[C]) settingsGalleryImport(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	mr, err := r.MultipartReader()
	if err != nil {
		shell.WriteInlineFlash(w, "err", "expected multipart/form-data")
		return
	}
	fields, filePart, err := readFieldsToFile(mr)
	if err != nil {
		shell.WriteInlineFlash(w, "err", "malformed upload")
		return
	}
	req := importRequest{name: name, size: r.ContentLength}
	filename := fields["server_file"]
	if filePart != nil {
		defer func() { _ = filePart.Close() }()
		req.upload, filename = filePart, filePart.FileName()
	}
	if filename == "" {
		shell.WriteInlineFlash(w, "err", "missing file")
		return
	}

	mode := cmp.Or(fields["mode"], "replace")
	if mode != "replace" && mode != "merge" {
		shell.WriteInlineFlash(w, "err", "mode must be replace or merge")
		return
	}
	if mode == "replace" {
		if fields["confirm_name"] != name {
			shell.WriteInlineFlash(w, "err", "type-to-confirm name does not match")
			return
		}
	}
	req.merge = mode == "merge"
	if req.format = galleryio.FormatFromExt(filename); req.format == "" {
		shell.WriteInlineFlash(w, "err", "file must be .db, .json, or .zip")
		return
	}
	if filePart == nil {
		var ok bool
		if req.path, req.size, ok = s.importFilePath(filename); !ok {
			shell.WriteInlineFlash(w, "err", filename+noServerFile)
			return
		}
	}

	done, err := s.startImport(req)
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	s.answerImport(w, name, done)
}

func (s *Library[C]) batchTransfer(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	dstCx, removeAfter, ok := s.transferTarget(w, r)
	if !ok {
		return
	}
	s.startScopedJob(w, r, "batch-transfer", jobs.JobTypeTransfer, false, func(ids []int64) {
		s.runBatchTransfer(ids, dstCx, removeAfter)
	}, dstCx.Name)
}

func (s *Library[C]) transferImage(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	dstCx, removeAfter, ok := s.transferTarget(w, r)
	if !ok {
		return
	}
	if !s.startJob(w, jobs.JobTypeTransfer, dstCx.Name) {
		return
	}
	srcCx := s.active()
	srcCx.WaitIngests(s.jobs.Context())
	dstCx.WaitIngests(s.jobs.Context())
	kept, err := galleryio.TransferOneImage(srcCx, dstCx, id, removeAfter)
	if err != nil {
		s.jobs.Fail(err.Error())
		shell.ExternalErr(w, r, err.Error(), http.StatusBadRequest)
		return
	}
	msg := fmt.Sprintf("Transferred image to %s%s.", dstCx.Name, keptChanged(kept))
	s.jobs.Complete(msg)

	dest := fmt.Sprintf("/images/%d", id)
	if removeAfter {
		dest = "/"
	}
	if shell.IsHTMXRequest(r) {
		shell.SetFlashHeader(w, msg, "ok", nil)
		w.Header().Set("HX-Redirect", dest)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

func (s *Library[C]) transferTarget(w http.ResponseWriter, r *http.Request) (*gallery.Gallery, bool, bool) {
	target := strings.TrimSpace(r.FormValue("target"))
	msg := ""
	switch target {
	case "":
		msg = "Pick a target gallery."
	case s.activeGallery():
		msg = "The target must be a different gallery."
	}
	if msg == "" {
		if dst := s.get(target); dst == nil || dst.DB == nil {
			msg = "Unknown target gallery."
		} else if dst.Degraded {
			msg = "The target gallery is unavailable."
		} else {
			return dst, r.FormValue("remove_after") != "", true
		}
	}
	shell.ExternalErr(w, r, msg, http.StatusBadRequest)
	return nil, false, false
}

func (s *Library[C]) runBatchTransfer(ids []int64, dstCx *gallery.Gallery, removeAfter bool) {
	srcCx := s.active()
	dstCx.WaitIngests(s.jobs.Context())
	total := len(ids)
	keptFiles := 0
	transferred, failed, cancelled := s.perImageLoop(ids, "transfer", "transferring", func(_ int, id int64) error {
		kept, err := galleryio.TransferOneImage(srcCx, dstCx, id, removeAfter)
		keptFiles += kept
		return err
	})
	summary := fmt.Sprintf("Transferred %d image%s to %s", transferred, webui.Plural(transferred, "", "s"), dstCx.Name)
	if failed > 0 {
		summary += fmt.Sprintf(", %d failed", failed)
	}
	s.jobs.Finish(nil, cancelled, fmt.Sprintf("transfer cancelled (%d/%d done)", transferred, total), summary+keptChanged(keptFiles)+".")
}

// Streams without the set's lock, which would stall a queued switch and
// every request behind it; the pin is taken under the lock so nothing
// closes the gallery first.
func (s *Library[C]) exportGallery(name string, write func(*gallery.Gallery) error) error {
	s.set.RLock()
	cx := s.get(name)
	if cx != nil {
		cx.BeginExport()
	}
	s.set.RUnlock()
	if cx == nil {
		return fmt.Errorf("unknown gallery %q", name)
	}
	defer cx.EndExport()
	return write(cx)
}

func (s *Library[C]) runMerge(cx *gallery.Gallery, format, tmpPath string) importResult {
	ctx := s.jobs.Context()
	cx.WaitIngests(ctx)
	total := 0
	res, err := galleryio.MergeGallery(ctx, cx, format, tmpPath, s.maxFileSizeMB(), func(done, n int) {
		total = n
		s.jobs.Update(done, n, "merging")
	})
	done := res.Added + res.Tagged + res.Unchanged + res.Skipped + res.LeftOut
	switch {
	case errors.Is(err, context.Canceled):
		err = fmt.Errorf("merge cancelled after %d of %d record%s: %s", done, total, webui.Plural(total, "", "s"), res.Summary())
		s.jobs.Complete(fmt.Sprintf("merge cancelled (%d/%d records)", done, total))
	case errors.Is(err, galleryio.ErrDiskFull):
		err = fmt.Errorf("%w: the merge stopped after %d of %d record%s (%s). Free some space and import the same file again: what is already in is kept", err, done, total, webui.Plural(total, "", "s"), res.Summary())
		s.jobs.Fail(err.Error())
	case err != nil:
		s.jobs.Fail(err.Error())
	default:
		msg := "Gallery " + cx.Name + " merged: " + res.Summary() + "."
		s.jobs.Complete(msg)
		return importResult{msg: msg}
	}
	return importResult{err: err}
}
