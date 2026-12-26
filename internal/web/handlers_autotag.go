package web

import (
	"context"
	"fmt"
	"html"
	"mime/multipart"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	corefiles "github.com/monbooru/monbooru/internal/core/files"
	coregallery "github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/desktop"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

// A non-zero imageID settles the run as that one image's.
func (s *Server) spawnAutoTagJob(ids []int64, selected []tagger.TaggerStatus, imageID int64, only []string) {
	cfg := s.cfgSnapshot()
	cx := s.active()
	peak := autotagMemoryMark()
	go func() {
		ctx := s.jobs.Context()
		res, err := tagger.RunOn(ctx, cx.Handle, cfg, ids, selected, only, s.jobs)
		if imageID != 0 {
			if finished, _ := tagger.SettleImage(ctx, s.jobs, imageID, res, err); finished {
				peak(fmt.Sprintf("image #%d", imageID))
			}
			return
		}
		if finished, _ := tagger.Settle(ctx, s.jobs, "", "", len(ids), res, err); finished {
			peak(fmt.Sprintf("batch %d %s", len(ids), webui.Plural(len(ids), "image", "images")))
		}
	}()
}

// autotagMemoryMark resets the peak, so the func it returns logs the job's
// own peak over the RSS at the mark; the inference's memory is the
// worker's.
func autotagMemoryMark() func(scope string) {
	desktop.ResetPeak("self")
	baseline := desktop.ProcStatus("self", "VmRSS")
	return func(scope string) {
		if baseline == 0 {
			return
		}
		if peak := desktop.ProcStatus("self", "VmHWM"); peak > baseline {
			logx.Infof("autotag %s: peak RSS +%s", scope, webui.HumanBytes(int64(peak-baseline)))
		}
	}
}

func uploadMaxBytes(maxFileSizeMB int) int64 { return int64(maxFileSizeMB) * 10 << 20 }

func (s *Server) uploadPost(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfgSnapshot()
	maxFileSizeMB := cfg.Gallery.MaxFileSizeMB
	maxBytes := int64(maxFileSizeMB) * 1024 * 1024
	if total := uploadMaxBytes(maxFileSizeMB); total > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, total+1<<20)
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		shell.WriteInlineFlash(w, "err", "Upload too large or invalid.")
		return
	}
	cx, destDir, naming, ok := s.uploadTarget(w, r, cfg)
	if !ok {
		return
	}
	files := r.MultipartForm.File["files"]

	var totalBytes int64
	for _, fh := range files {
		totalBytes += fh.Size
	}
	logx.Infof("upload: ingesting %d %s (%s)", len(files), webui.Plural(len(files), "file", "files"), webui.HumanBytes(totalBytes))

	var addedIDs []int64
	var dupeIDs []int64
	var refused, tooBig []string
	added, dupes, oversized := 0, 0, 0
	unsupported, ignored, unsaved, noPreview, abandoned := 0, 0, 0, 0, 0
	for i, fh := range files {
		// The body limit only bounds the total, so one file can still be
		// over the cap.
		if maxBytes > 0 && fh.Size > maxBytes {
			oversized++
			tooBig = append(tooBig, fh.Filename)
			continue
		}
		landed, current, err := s.landUploadFile(r.Context(), cx, destDir, naming, fh)
		if !current {
			abandoned = len(files) - i
			break
		}
		if err != nil {
			coregallery.LogLandFailure(fmt.Sprintf("upload %q", fh.Filename), err)
			switch coregallery.LandStageOf(err) {
			case coregallery.LandPlace:
				ignored++
			case coregallery.LandType:
				unsupported++
			default:
				unsaved++
			}
			refused = append(refused, fh.Filename)
			continue
		}
		img := landed.Image
		if landed.Duplicate {
			dupeIDs = append(dupeIDs, img.ID)
			dupes++
			continue
		}
		// Ingest only logs a failed thumbnail, so the missing file is the
		// one signal.
		if _, statErr := os.Stat(gallery.ThumbnailPath(cx.ThumbnailsPath, img.ID)); statErr != nil {
			noPreview++
		}
		addedIDs = append(addedIDs, img.ID)
		added++
	}

	inboxOOB := ""
	s.set.RLock()
	if s.set.Get(cx.Name) == cx {
		if added > 0 {
			if err := cx.StampUploadBatch(addedIDs, time.Now().UnixNano()); err != nil {
				logx.Warnf("upload: stamp batch token: %v", err)
			}
		}
		inboxOOB = inboxNavOOB(r, cx)
	}
	s.set.RUnlock()

	// Assembled as HTML for the duplicate links: numbers are safe, and
	// every operator or file supplied string must be escaped.
	var msg strings.Builder
	fmt.Fprintf(&msg, "%d added", added)
	if dupes > 0 {
		fmt.Fprintf(&msg, ", %d duplicate%s", dupes, webui.Plural(dupes, "", "s"))
		if len(dupeIDs) > 0 {
			msg.WriteString(" (")
			for i, id := range dupeIDs {
				if i > 0 {
					msg.WriteString(", ")
				}
				fmt.Fprintf(&msg, `<a href="/images/%d">#%d</a>`, id, id)
			}
			msg.WriteString(")")
		}
	}
	if noPreview > 0 {
		fmt.Fprintf(&msg, ", %d without a preview", noPreview)
	}
	if oversized > 0 {
		fmt.Fprintf(&msg, ", %d skipped over %d MB%s", oversized, maxFileSizeMB, namedFiles(tooBig))
	}
	failed := unsupported + ignored + unsaved
	if failed > 0 {
		fmt.Fprintf(&msg, ", %d error%s: %s", failed, webui.Plural(failed, "", "s"), uploadErrorReasons(unsupported, ignored, unsaved, refused))
	}
	if abandoned > 0 {
		fmt.Fprintf(&msg, ", %d not saved: the gallery changed during the upload", abandoned)
		failed += abandoned
	}
	kind := "ok"
	switch {
	case added == 0 && (failed > 0 || oversized > 0):
		kind = "err"
	case failed > 0 || oversized > 0:
		kind = "warn"
	}
	shell.WriteInlineFlashHTML(w, kind, msg.String())
	_, _ = w.Write([]byte(inboxOOB))
}

// The body is read and parsed before the gallery lock, which a slow upload
// would otherwise hold with every request queued behind a gallery switch.
func (s *Server) uploadTarget(w http.ResponseWriter, r *http.Request, cfg *config.Config) (cx *coregallery.Gallery, destDir string, naming corefiles.Naming, ok bool) {
	s.set.RLock()
	defer s.set.RUnlock()
	if pageGalleryStale(w, r, s.activeGallery()) {
		return nil, "", naming, false
	}
	cx = s.active()
	if cx == nil || cx.Degraded {
		shell.FlashStatus(w, http.StatusServiceUnavailable, "Upload unavailable: gallery path is unreadable.")
		return nil, "", naming, false
	}
	folderInput, naming := corefiles.ReceivedNaming(cx.Name,
		strings.TrimSpace(r.FormValue("folder")),
		strings.TrimSpace(cfg.Gallery.DefaultUploadFolder),
		strings.TrimSpace(cfg.Gallery.DefaultUploadName))
	if len(r.MultipartForm.File["files"]) == 0 {
		shell.WriteInlineFlash(w, "err", "No files selected.")
		return nil, "", naming, false
	}
	destDir, err := cx.Boundary().ResolveSubdir(folderInput)
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return nil, "", naming, false
	}
	return cx, destDir, naming, true
}

// The read lock is held for one file, so a gallery switch waits for at
// most one ingest; current is false once cx is no longer the member by its
// name (removed, repointed or replaced).
func (s *Server) landUploadFile(ctx context.Context, cx *coregallery.Gallery, destDir string, naming corefiles.Naming, fh *multipart.FileHeader) (landed coregallery.LandResult, current bool, err error) {
	s.set.RLock()
	defer s.set.RUnlock()
	if s.set.Get(cx.Name) != cx {
		return landed, false, nil
	}
	file, err := fh.Open()
	if err != nil {
		return landed, true, err
	}
	defer func() { _ = file.Close() }()
	landed, err = cx.Land(ctx, destDir, corefiles.SanitizeReceivedName(fh.Filename), coregallery.FromReader(file),
		coregallery.LandSpec{Origin: item.OriginUpload, Naming: naming, KeepOnFailure: true})
	return landed, true, err
}

const maxNamedRefusals = 3

func namedFiles(names []string) string {
	if len(names) == 0 || len(names) > maxNamedRefusals {
		return ""
	}
	return " (" + html.EscapeString(strings.Join(names, ", ")) + ")"
}

func uploadErrorReasons(unsupported, ignored, unsaved int, refused []string) string {
	reason := "could not be saved"
	var counted []string
	for _, r := range []struct {
		n             int
		bare, counted string
	}{
		{unsupported, "unsupported file type", "%d unsupported file type" + webui.Plural(unsupported, "", "s")},
		{ignored, "on the ignore list", "%d on the ignore list"},
		{unsaved, "could not be saved", "%d could not be saved"},
	} {
		if r.n > 0 {
			reason = r.bare
			counted = append(counted, fmt.Sprintf(r.counted, r.n))
		}
	}
	if len(counted) > 1 {
		reason = strings.Join(counted, ", ")
	}
	return reason + namedFiles(refused)
}

// jobWorkersRefusal says why a job cannot run on the workers named, ""
// when it can or names none.
func jobWorkersRefusal(only []string, selected []tagger.TaggerStatus) string {
	if len(only) == 0 {
		return ""
	}
	can := map[string]tagger.JobWorker{}
	for _, w := range tagger.CurrentPool().JobWorkers() {
		can[w.Name] = w
	}
	for _, name := range only {
		if _, ok := can[name]; !ok {
			return "Worker " + name + " cannot take a job now."
		}
	}
	for _, t := range selected {
		if !slices.ContainsFunc(only, func(name string) bool { return slices.Contains(can[name].Holds, t.Name) }) {
			return "No ticked worker holds " + t.Name + "."
		}
	}
	return ""
}

func withoutUnnamedOnDemand(only []string, selected []tagger.TaggerStatus) []tagger.TaggerStatus {
	if len(only) == 0 {
		return selected
	}
	var held []string
	for _, w := range tagger.CurrentPool().JobWorkers() {
		if slices.Contains(only, w.Name) {
			held = append(held, w.Holds...)
		}
	}
	left := slices.DeleteFunc(slices.Clone(selected), func(t tagger.TaggerStatus) bool {
		return t.OnDemand && !slices.Contains(held, t.Name)
	})
	if len(left) == 0 {
		return selected
	}
	return left
}

func (s *Server) autotagTrigger(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfgSnapshot()
	if !tagger.IsAvailable(cfg) {
		shell.FlashStatus(w, http.StatusServiceUnavailable, "Auto-tagging not available: "+tagger.UnavailableReason(cfg)+".")
		return
	}

	if !shell.ParseFormOK(w, r) {
		return
	}
	taggerName := strings.TrimSpace(r.FormValue("tagger_name"))

	selected, selErr := tagger.SelectForGallery(cfg, s.activeGallery(), taggerName)
	if selErr != nil {
		shell.FlashStatus(w, http.StatusBadRequest, selErr.Error())
		return
	}

	only := slices.Compact(slices.Sorted(slices.Values(r.Form["workers"])))
	if msg := jobWorkersRefusal(only, selected); msg != "" {
		shell.FlashStatus(w, http.StatusBadRequest, msg)
		return
	}

	ids, ok := s.resolveBatchScope(w, r, "autotag", false)
	if !ok {
		return
	}
	if len(ids) == 0 {
		shell.FlashStatus(w, http.StatusBadRequest, "No images to tag.")
		return
	}

	if err := s.jobs.Start(models.JobTypeAutotag); err != nil {
		shell.FlashStatus(w, http.StatusConflict, "A job is already running.")
		return
	}
	s.jobs.Update(0, len(ids), "loading models…")

	s.spawnAutoTagJob(ids, selected, 0, only)

	if shell.IsHTMXRequest(r) {
		shell.SetFlashHeader(w, fmt.Sprintf("Auto-tagging started for %d image%s.", len(ids), webui.Plural(len(ids), "", "s")), "ok", nil)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) autotagImage(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfgSnapshot()
	if !tagger.IsAvailable(cfg) {
		reason := tagger.UnavailableReason(cfg)
		shell.HXErr(w, r, "Auto-tagging not available: "+reason+".", "auto-tagging not available: "+reason, http.StatusServiceUnavailable)
		return
	}

	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	taggerName := strings.TrimSpace(r.FormValue("tagger_name"))

	selected, selErr := tagger.SelectForGallery(cfg, s.activeGallery(), taggerName)
	if selErr != nil {
		shell.ExternalErr(w, r, selErr.Error(), http.StatusBadRequest)
		return
	}

	only := slices.Compact(slices.Sorted(slices.Values(r.Form["workers"])))
	if taggerName == "" {
		selected = withoutUnnamedOnDemand(only, selected)
	}
	if msg := jobWorkersRefusal(only, selected); msg != "" {
		shell.ExternalErr(w, r, msg, http.StatusBadRequest)
		return
	}

	if err := s.jobs.Start(models.JobTypeAutotag); err != nil {
		shell.HXErr(w, r, "A job is already running.", "job already running", http.StatusConflict)
		return
	}
	s.jobs.Update(0, 1, "loading models…")

	s.spawnAutoTagJob([]int64{id}, selected, id, only)

	if shell.IsHTMXRequest(r) {
		shell.SetFlashHeader(w, "Auto-tagging started for this image.", "ok", nil)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/images/%d", id), http.StatusSeeOther)
}
