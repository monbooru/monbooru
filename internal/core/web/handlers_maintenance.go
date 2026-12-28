package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

func (s *Library[C]) PruneMissingImagesPost(w http.ResponseWriter, r *http.Request) {
	missing, err := db.QueryIDs(s.Db().Read, `SELECT id FROM images WHERE is_missing = 1`)
	if err != nil {
		shell.WriteInlineFlash(w, "err", "Error: "+err.Error())
		return
	}
	if len(missing) == 0 {
		shell.WriteInlineFlash(w, "ok", "Removed 0 missing images.")
		return
	}

	active := s.Active()
	s.GoJob(w, jobs.JobTypeDelete, "Prune started.", func(ctx context.Context) {
		// The flag is also set for a path the gallery leaves out, or a file
		// sync skipped; only a file gone from disk takes its row.
		s.Jobs.Update(0, len(missing), "checking files…")
		res, err := active.DeleteImages(ctx, missing, gallery.DeleteOptions{FilesGone: true}, func(done, total int) {
			s.Jobs.Update(done, total, "pruning…")
		})
		removed := len(res.Deleted)
		summary := fmt.Sprintf("Removed %d missing image%s.", removed, webui.Plural(removed, "", "s"))
		if res.Kept > 0 {
			summary = fmt.Sprintf("Removed %d missing image%s; kept %d whose file is still on disk.", removed, webui.Plural(removed, "", "s"), res.Kept)
		}
		total := len(missing) - res.Kept
		s.Jobs.Finish(err, res.Cancelled, fmt.Sprintf("prune cancelled (%d/%d removed)", removed, total), summary)
	})
}

func (s *Library[C]) PruneOrphanedThumbnailsPost(w http.ResponseWriter, r *http.Request) {
	cx := s.Active()
	if cx == nil {
		shell.WriteInlineFlash(w, "err", "No active gallery.")
		return
	}
	s.GoJob(w, jobs.JobTypePruneThumbs, "Thumbnail prune started.", func(ctx context.Context) {
		removed, processed, total, err := files.PruneOrphanThumbnails(ctx, cx.DB, cx.ThumbnailsPath, func(done, total int) {
			s.Jobs.Update(done, total, fmt.Sprintf("[%s] pruning…", cx.Name))
		})
		s.Jobs.Finish(err, ctx.Err() != nil,
			fmt.Sprintf("orphan sweep cancelled (%d/%d scanned, %d removed)", processed, total, removed),
			fmt.Sprintf("Removed %d orphaned thumbnail%s.", removed, webui.Plural(removed, "", "s")))
	})
}

// emptyFolderListCap bounds the review list; past it the operator removes
// what is listed and scans again.
const emptyFolderListCap = 2000

func (s *Library[C]) EmptyFoldersScanPost(w http.ResponseWriter, r *http.Request) {
	cx := s.Active()
	// Every outcome but the list clears the list slot, so an old list
	// never stays under a new flash.
	if cx == nil || cx.Degraded {
		shell.WriteFlashOOB(w, "flash-empty-folders", "", "")
		shell.WriteInlineFlash(w, "err", "Gallery path is unreadable.")
		return
	}
	dirs, err := files.ScanEmptyDirs(cx.Boundary())
	if err != nil {
		shell.WriteFlashOOB(w, "flash-empty-folders", "", "")
		shell.WriteInlineFlash(w, "err", "Error: "+err.Error())
		return
	}
	if len(dirs) == 0 {
		shell.WriteFlashOOB(w, "flash-empty-folders", "", "")
		shell.WriteInlineFlash(w, "ok", "No empty folders.")
		return
	}
	s.RenderTemplate(w, "partials/empty_folders.html", map[string]any{
		"Dirs":     dirs[:min(len(dirs), emptyFolderListCap)],
		"Withheld": max(len(dirs)-emptyFolderListCap, 0),
	})
}

// Holds a job slot so a concurrent move cannot lose a folder it just created.
func (s *Library[C]) EmptyFoldersRemovePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	paths := r.Form["folder"]
	if len(paths) == 0 {
		shell.WriteInlineFlash(w, "err", "No folders selected.")
		return
	}
	if !s.StartJob(w, jobs.JobTypePruneDirs) {
		return
	}
	s.Active().WaitIngests(s.Jobs.Context())
	removed := files.RemoveEmptyDirs(s.Boundary(), paths)
	s.Jobs.Complete(fmt.Sprintf("Removed %d empty folder%s.", removed, webui.Plural(removed, "", "s")))
	kept := ""
	if n := len(paths) - removed; n > 0 {
		kept = fmt.Sprintf(", %d no longer empty", n)
	}
	shell.WriteFlashOOB(w, "flash-empty-folders", "", "")
	shell.WriteInlineFlash(w, "ok", fmt.Sprintf("Removed %d empty folder%s%s.", removed, webui.Plural(removed, "", "s"), kept))
}

func (s *Library[C]) RecalcTagsPost(w http.ResponseWriter, r *http.Request) {
	updated, err := s.TagSvc().RecalcCount()
	if err != nil {
		shell.WriteInlineFlash(w, "err", fmt.Sprintf("Recalc partially completed (%d updated): %s", updated, err.Error()))
		return
	}
	shell.WriteInlineFlash(w, "ok", fmt.Sprintf("Recalculated %d tag count%s.", updated, webui.Plural(int(updated), "", "s")))
}

func (s *Library[C]) UnusedTagsGet(w http.ResponseWriter, r *http.Request) {
	if !shell.IsHTMXRequest(r) {
		http.Redirect(w, r, "/settings#maintenance", http.StatusSeeOther)
		return
	}
	plain, kept, err := s.TagSvc().UnusedTags()
	data := map[string]any{"Unused": len(plain), "Kept": len(kept), "All": len(plain) + len(kept)}
	if err != nil {
		data["Err"] = "Error: " + err.Error()
	}
	s.RenderTemplate(w, "partials/unused_tags.html", data)
}

func (s *Library[C]) UnusedTagsPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	ids, kept, err := s.TagSvc().UnusedTags()
	if err != nil {
		shell.WriteInlineFlash(w, "err", "Error: "+err.Error())
		return
	}
	if r.FormValue("include_kept") == "1" {
		ids = append(ids, kept...)
	}
	if len(ids) == 0 {
		shell.WriteInlineFlash(w, "ok", "No unused tags to delete.")
		return
	}
	s.GoJob(w, jobs.JobTypeTag, fmt.Sprintf("Deleting %d unused tag%s.", len(ids), webui.Plural(len(ids), "", "s")), func(context.Context) {
		s.runDeleteTagsByIDs(ids)
	})
}

func (s *Library[C]) ResetTagsGet(w http.ResponseWriter, r *http.Request) {
	if !shell.IsHTMXRequest(r) {
		http.Redirect(w, r, "/settings#maintenance", http.StatusSeeOther)
		return
	}
	_, ids, global, aliases, implications, err := s.TagSvc().TagResetScope()
	data := map[string]any{"Gallery": s.Active().Name, "Tags": len(ids), "Global": len(global), "Aliases": aliases, "Implications": implications}
	if err != nil {
		data["Err"] = "Error: " + err.Error()
	}
	s.RenderTemplate(w, "partials/reset_tags.html", data)
}

func (s *Library[C]) ResetTagsPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	if strings.TrimSpace(r.FormValue("confirm_name")) != s.Active().Name {
		shell.WriteInlineFlash(w, "err", "type-to-confirm name does not match")
		return
	}
	ratingAliases, ids, global, _, _, err := s.TagSvc().TagResetScope()
	if err != nil {
		shell.WriteInlineFlash(w, "err", "Error: "+err.Error())
		return
	}
	if len(ids) == 0 && len(ratingAliases) == 0 && len(global) == 0 {
		shell.WriteInlineFlash(w, "ok", "No tags to reset.")
		return
	}
	s.GoJob(w, jobs.JobTypeTag, fmt.Sprintf("Resetting the tags: deleting %d tag%s.", len(ids), webui.Plural(len(ids), "", "s")), func(context.Context) {
		for _, id := range ratingAliases {
			if err := s.TagSvc().DeleteTag(id); err != nil {
				logx.Warnf("delete tag %d: %v", id, err)
			}
		}
		for _, id := range global {
			if err := s.TagSvc().StripTagFromAllImages(id); err != nil {
				logx.Warnf("strip tag %d: %v", id, err)
			}
		}
		s.runDeleteTagsByIDs(ids)
	})
}

func (s *Library[C]) TagCategoryConflictsPost(w http.ResponseWriter, r *http.Request) {
	n, err := s.TagSvc().ConflictsCount()
	if err != nil {
		shell.WriteInlineFlash(w, "err", "Error: "+err.Error())
		return
	}
	settled, err := s.TagSvc().DistinctSettledCount()
	if err != nil {
		shell.WriteInlineFlash(w, "err", "Error: "+err.Error())
		return
	}
	more := ""
	if settled > 0 {
		word := "more"
		if n == 0 {
			word = webui.Plural(settled, "tag", "tags")
		}
		more = fmt.Sprintf(` <strong>%d</strong> %s %s <a href="/tags?conflicts=distinct">marked distinct</a> and not counted.`,
			settled, word, webui.Plural(settled, "is", "are"))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if n == 0 {
		_, _ = fmt.Fprintf(w, `<div class="flash flash-ok">No tags share a name across categories.%s</div>`, more)
		return
	}
	_, _ = fmt.Fprintf(w,
		`<div class="flash flash-ok"><strong>%d</strong> tag%s share a name across categories - <a href="/tags?conflicts=1">review them on the Tags page</a>.%s</div>`,
		n, webui.Plural(n, "", "s"), more)
}

func (s *Library[C]) FindFoldedDuplicatesPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	s.GoJob(w, jobs.JobTypeFold, "Folded-duplicate scan started.", func(context.Context) {
		n, err := s.TagSvc().ScanFoldedDuplicates()
		if err != nil {
			s.Jobs.Fail(err.Error())
			return
		}
		s.Jobs.Complete(fmt.Sprintf("Found %d folded duplicate%s.", n, webui.Plural(n, "", "s")))
	})
}

func (s *Library[C]) RemoveDuplicatesPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}

	// all=true is required, so a stray POST cannot wipe every alias file.
	if r.FormValue("all") != "true" {
		shell.WriteInlineFlash(w, "err", "No duplicate paths selected.")
		return
	}
	// Ceiling-filtered, so delete-all cannot take aliases the operator
	// cannot see.
	query := `
		SELECT ip.id
		FROM image_paths ip
		JOIN images i ON i.id = ip.image_id
		WHERE ip.is_canonical = 0`
	var args []any
	if where, wargs := s.ResolveCeiling(r, s.Active()).WhereOne("i.id"); where != "" {
		query += ` AND ` + where
		args = append(args, wargs...)
	}

	pathIDs, err := db.QueryIDs(s.Db().Read, query, args...)
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}

	if len(pathIDs) == 0 {
		shell.WriteInlineFlash(w, "ok", "Removed 0 duplicate paths.")
		return
	}

	cx := s.Active()
	s.GoJob(w, jobs.JobTypeDelete, "Duplicate-path removal started.", func(ctx context.Context) {
		total := len(pathIDs)
		s.Jobs.Update(0, total, "removing…")
		res, err := cx.DeleteCopies(ctx, pathIDs, func(done, total int) {
			s.Jobs.Update(done, total, "removing…")
		})
		s.Jobs.Finish(err, res.Cancelled, fmt.Sprintf("remove duplicates cancelled (%d/%d)", res.Removed, total), copiesSummary(res))
	})
}

func copiesSummary(res gallery.CopiesResult) string {
	var changed, gone, failed int
	for _, k := range res.Kept {
		switch {
		case errors.Is(k.Reason, files.ErrChangedSinceIndexed):
			changed++
		case errors.Is(k.Reason, files.ErrCanonicalGone):
			gone++
		default:
			failed++
		}
	}
	var kept []string
	if changed > 0 {
		kept = append(kept, fmt.Sprintf("%d changed since indexing", changed))
	}
	if gone > 0 {
		kept = append(kept, fmt.Sprintf("%d whose canonical file is gone", gone))
	}
	if failed > 0 {
		kept = append(kept, fmt.Sprintf("%d that could not be removed", failed))
	}
	if len(kept) == 0 {
		return fmt.Sprintf("Removed %d duplicate path%s.", res.Removed, webui.Plural(res.Removed, "", "s"))
	}
	return fmt.Sprintf("Removed %d duplicate path%s; kept %s.", res.Removed, webui.Plural(res.Removed, "", "s"), strings.Join(kept, ", "))
}

func (s *Library[C]) VacuumDBPost(w http.ResponseWriter, r *http.Request) {
	s.GoJob(w, jobs.JobTypeVacuum, "Vacuum started.", func(context.Context) {
		cx := s.Active()
		beforeSize := DbFileSize(cx.DBPath)
		if err := cx.DB.Vacuum(context.Background()); errors.Is(err, db.ErrCheckpoint) {
			logx.Warnf("vacuum: %v", err)
		} else if err != nil {
			s.Jobs.Fail(err.Error())
			return
		}
		afterSize := DbFileSize(cx.DBPath)
		freed := max(beforeSize-afterSize, 0)
		s.Jobs.Complete(fmt.Sprintf("Vacuumed (reclaimed %s).", webui.HumanBytes(freed)))
	})
}

// Counts the WAL and shm too: after a mass delete the WAL can hold most
// of the pages.
func DbFileSize(path string) int64 {
	var total int64
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if info, err := os.Stat(p); err == nil {
			total += info.Size()
		}
	}
	return total
}
