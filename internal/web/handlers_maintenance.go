package web

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/monbooru/monbooru/internal/appdb"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/galleryext"
	"github.com/monbooru/monbooru/internal/metadata"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/desktop"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

func (s *Server) rebuildThumbnailsPost(w http.ResponseWriter, r *http.Request) {
	if err := s.startRebuildThumbsJob(s.Active()); err != nil {
		if errors.Is(err, jobs.ErrJobRunning) {
			shell.FlashStatus(w, http.StatusConflict, "A job is already running.")
			return
		}
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	shell.WriteInlineFlash(w, "ok", "Thumbnail rebuild started.")
}

func (s *Server) startRebuildThumbsJob(cx *gallery.Gallery) error {
	if cx == nil || cx.DB == nil {
		return fmt.Errorf("no gallery context")
	}
	if err := s.Jobs.Start(models.JobTypeRebuildThumbs); err != nil {
		return err
	}
	go func() {
		ctx := s.Jobs.Context()
		done, err := rebuildThumbs(ctx, cx, func(processed, total int) {
			s.Jobs.Update(processed, total, fmt.Sprintf("[%s] rebuilding…", cx.Name))
		})
		switch {
		case err != nil:
			s.Jobs.Fail(err.Error())
		case ctx.Err() != nil:
			s.Jobs.Complete(fmt.Sprintf("[%s] rebuild cancelled (%d/%d rebuilt%s)", cx.Name, done.rebuilt, done.total, done.failedNote()))
		default:
			s.Jobs.Complete(fmt.Sprintf("[%s] rebuilt %d thumbnail%s%s.", cx.Name, done.rebuilt, webui.Plural(done.rebuilt, "", "s"), done.failedNote()))
		}
	}()
	return nil
}

type thumbsRebuilt struct{ rebuilt, failed, total int }

func (d thumbsRebuilt) failedNote() string {
	if d.failed == 0 {
		return ""
	}
	return fmt.Sprintf(", %d failed", d.failed)
}

func rebuildThumbs(ctx context.Context, cx *gallery.Gallery, progress func(processed, total int)) (thumbsRebuilt, error) {
	type imgRow struct {
		ID       int64
		Path     string
		FileType string
		Width    sql.NullInt64
		Height   sql.NullInt64
	}
	imgs, err := db.QueryAll(cx.DB.Read, db.ScanRow(func(img *imgRow) []any {
		return []any{&img.ID, &img.Path, &img.FileType, &img.Width, &img.Height}
	}), `SELECT id, canonical_path, file_type, width, height FROM images WHERE is_missing = 0`)
	if err != nil {
		return thumbsRebuilt{}, err
	}
	done := thumbsRebuilt{total: len(imgs)}
	for i, img := range imgs {
		if ctx.Err() != nil {
			return done, nil
		}
		progress(i, done.total)
		if err := picture.Rebuild(img.Path, cx.ThumbnailsPath, img.ID, img.FileType); err != nil {
			logx.Warnf("rebuild thumbnail for %d: %v", img.ID, err)
			done.failed++
		} else {
			done.rebuilt++
			if _, err := galleryext.RecomputePhash(ctx, cx, img.ID); err != nil {
				logx.Debugf("rebuild phash %d: %v", img.ID, err)
			}
			if _, err := picture.RecomputeAndStoreColor(ctx, cx.DB, img.ID, cx.ThumbnailsPath); err != nil {
				logx.Debugf("rebuild color %d: %v", img.ID, err)
			}
		}
		// An AVIF or JPEG XL decodes to answer, so it is probed only
		// when its size is missing.
		if picture.IsVideoType(img.FileType) || (picture.IsFFmpegStill(img.FileType) && !img.Width.Valid) {
			if w, h, ok := picture.ProbeVideoDimensions(img.Path); ok {
				if err := galleryext.SetDimensions(ctx, cx, img.ID, w, h); err != nil {
					logx.Warnf("backfill video dimensions for %d: %v", img.ID, err)
				}
			}
		} else if img.FileType == models.FileTypeJPEG || img.FileType == models.FileTypeWEBP || img.FileType == models.FileTypeCBZ {
			if w, h, ok := picture.DisplayDimensions(img.Path, img.FileType); ok && (int64(w) != img.Width.Int64 || int64(h) != img.Height.Int64) {
				if err := galleryext.SetDimensions(ctx, cx, img.ID, w, h); err != nil {
					logx.Warnf("backfill dimensions for %d: %v", img.ID, err)
				}
			}
		}
	}
	return done, nil
}

// turnUpgradedThumbs rebuilds, once, the thumbnail and phash of every image
// an upgraded library holds that is not stored upright; Rebuild thumbnails
// covers the inner pages of a cbz.
func (s *Server) turnUpgradedThumbs() {
	var due []*gallery.Gallery
	for _, cx := range s.Set.All() {
		if cx.DB != nil && appdb.UnturnedThumbs(cx.DB) {
			due = append(due, cx)
		}
	}
	if len(due) == 0 {
		return
	}
	slices.SortFunc(due, func(a, b *gallery.Gallery) int { return cmp.Compare(a.Name, b.Name) })
	names := make([]string, len(due))
	for i, cx := range due {
		names[i] = cx.Name
	}
	go func() {
		for s.Jobs.Start(models.JobTypeRebuildThumbs, names...) != nil {
			select {
			case <-s.Done():
				return
			case <-time.After(time.Second):
			}
		}
		ctx := s.Jobs.Context()
		turned, failed := 0, 0
		for _, cx := range due {
			if cx.Closed() {
				continue
			}
			type imgRow struct {
				ID       int64
				Path     string
				FileType string
			}
			imgs, err := db.QueryAll(cx.DB.Read, db.ScanRow(func(img *imgRow) []any {
				return []any{&img.ID, &img.Path, &img.FileType}
			}), `SELECT id, canonical_path, file_type FROM images WHERE is_missing = 0 AND file_type IN (?, ?, ?) ORDER BY id`,
				models.FileTypeJPEG, models.FileTypeWEBP, models.FileTypeCBZ)
			if err != nil {
				s.Jobs.Fail(fmt.Sprintf("[%s] turning thumbnails: %v", cx.Name, err))
				return
			}
			for i, img := range imgs {
				if ctx.Err() != nil {
					s.Jobs.Complete(fmt.Sprintf("turning cancelled (%d turned); Rebuild thumbnails does the rest", turned))
					return
				}
				s.Jobs.Update(i, len(imgs), fmt.Sprintf("[%s] turning thumbnails…", cx.Name))
				var o int
				if img.FileType == models.FileTypeCBZ {
					o = picture.CoverOrientation(img.Path)
				} else {
					o, _ = metadata.EXIFOrientation(img.Path, img.FileType)
				}
				if o < 2 || o > 8 {
					continue
				}
				if err := picture.Rebuild(img.Path, cx.ThumbnailsPath, img.ID, img.FileType); err != nil {
					logx.Warnf("turn thumbnail for %d: %v", img.ID, err)
					failed++
					continue
				}
				if _, err := galleryext.RecomputePhash(ctx, cx, img.ID); err != nil {
					logx.Debugf("turn phash %d: %v", img.ID, err)
				}
				if _, err := picture.RecomputeAndStoreColor(ctx, cx.DB, img.ID, cx.ThumbnailsPath); err != nil {
					logx.Debugf("turn color %d: %v", img.ID, err)
				}
				if o >= 5 {
					if w, h, ok := picture.DisplayDimensions(img.Path, img.FileType); ok {
						if err := galleryext.SetDimensions(ctx, cx, img.ID, w, h); err != nil {
							logx.Warnf("turn dimensions for %d: %v", img.ID, err)
						}
					}
				}
				turned++
			}
		}
		summary := fmt.Sprintf("Turned %d %s by %s EXIF orientation", turned, webui.Plural(turned, "thumbnail", "thumbnails"), webui.Plural(turned, "its", "their"))
		if failed > 0 {
			summary += fmt.Sprintf(", %d failed", failed)
		}
		s.Jobs.Complete(summary + ".")
	}()
}

// phash first: it reads small thumbnails, so a cancel during the md5 pass
// over every original still leaves it done.
func (s *Server) computeHashesPost(w http.ResponseWriter, r *http.Request) {
	active := s.Active()
	s.GoJob(w, jobs.JobTypeHashes, "Hash backfill started.", func(ctx context.Context) {
		phashed, phashUpdated, err := galleryext.BackfillPhashes(ctx, active, func(p, total int, _ string) {
			s.Jobs.Update(p, total, "Perceptual hashes…")
		})
		if err != nil || ctx.Err() != nil {
			_ = s.Jobs.Settle(ctx, err, fmt.Sprintf("hashes cancelled (%d phash, 0 md5)", phashUpdated), "")
			return
		}
		summed, sumUpdated, err := active.BackfillMD5s(ctx, func(p, total int, _ string) {
			s.Jobs.Update(p, total, "MD5…")
		})
		_ = s.Jobs.Settle(ctx, err, fmt.Sprintf("hashes cancelled (%d phash, %d md5)", phashUpdated, sumUpdated),
			fmt.Sprintf("Computed %d perceptual %s of %d and %d md5 digest%s of %d.",
				phashUpdated, webui.Plural(phashUpdated, "hash", "hashes"), phashed, sumUpdated, webui.Plural(sumUpdated, "", "s"), summed))
	})
}

func (s *Server) generateMetaTagsPost(w http.ResponseWriter, r *http.Request) {
	active := s.Active()
	s.GoJob(w, models.JobTypeMetaTags, "Meta tag pass started.", func(ctx context.Context) {
		processed, updated, err := picture.BackfillMetaTags(ctx, active.Handle, func(p, total int, msg string) {
			s.Jobs.Update(p, total, cmp.Or(msg, "Meta tags…"))
		})
		_ = s.Jobs.Settle(ctx, err, fmt.Sprintf("meta tags cancelled (%d processed, %d updated)", processed, updated),
			fmt.Sprintf("Derived meta tags for %d image%s; %d changed.", processed, webui.Plural(processed, "", "s"), updated))
	})
}

func (s *Server) indexWorkflowsPost(w http.ResponseWriter, r *http.Request) {
	active := s.Active()
	s.GoJob(w, models.JobTypeIndexWork, "Workflow indexing started.", func(ctx context.Context) {
		var indexed int
		err := active.Edit(func(d *db.DB) error {
			var err error
			indexed, err = picture.RebuildComfyTerms(ctx, d, func(p, total int, msg string) {
				s.Jobs.Update(p, total, cmp.Or(msg, "Workflows…"))
			})
			return err
		})
		_ = s.Jobs.Settle(ctx, err, fmt.Sprintf("workflow index cancelled (%d indexed)", indexed),
			fmt.Sprintf("Indexed %d ComfyUI workflow%s.", indexed, webui.Plural(indexed, "", "s")))
	})
}

func (s *Server) removeMetaTagsPost(w http.ResponseWriter, r *http.Request) {
	active := s.Active()
	s.GoJob(w, models.JobTypeMetaTags, "Removing generated meta tags.", func(ctx context.Context) {
		processed, removed, err := picture.RemoveMetaTags(ctx, active.Handle, func(p, total int, msg string) {
			s.Jobs.Update(p, total, cmp.Or(msg, "Meta tags…"))
		})
		_ = s.Jobs.Settle(ctx, err, fmt.Sprintf("removal cancelled (%d image%s, %d tag%s removed)", processed, webui.Plural(processed, "", "s"), removed, webui.Plural(removed, "", "s")),
			fmt.Sprintf("Removed %d generated tag%s from %d image%s.", removed, webui.Plural(removed, "", "s"), processed, webui.Plural(processed, "", "s")))
	})
}

// Holds a job slot so no auto-tag call is in flight when the local worker
// restarts.
func (s *Server) freeMemoryPost(w http.ResponseWriter, r *http.Request) {
	if err := s.Jobs.Start(jobs.JobTypeFreeMemory); err != nil {
		shell.FlashStatus(w, http.StatusConflict, "A job is running; try again when it finishes.")
		return
	}
	defer s.Jobs.Complete("Memory caches released.")
	_, worker := s.localWorkerRSS()
	before := desktop.ProcStatus("self", "VmRSS") + worker.Total
	ctxs := s.AllContexts()
	for _, cx := range ctxs {
		if err := cx.ShrinkMemory(); errors.Is(err, db.ErrPoolBusy) {
			logx.Infof("free memory: shrink %q: %v", cx.Name, err)
		} else if err != nil {
			logx.Warnf("free memory: shrink %q: %v", cx.Name, err)
		}
	}
	db.FreeOSMemory()
	s.local.restart(s.Peers.Supervisor)
	_, worker = s.localWorkerRSS()
	after := desktop.ProcStatus("self", "VmRSS") + worker.Total
	if before > 0 && after > 0 && before > after {
		shell.WriteInlineFlash(w, "ok", "Freed "+webui.HumanBytes(int64(before-after))+".")
		return
	}
	shell.WriteInlineFlash(w, "ok", "Memory caches released.")
}

func sameSeed(a, b *int64) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func (s *Server) reExtractMetadataPost(w http.ResponseWriter, r *http.Request) {
	active := s.Active()
	s.GoJob(w, models.JobTypeReExtract, "Re-extraction started.", func(ctx context.Context) {
		type imgRow struct {
			ID        int64
			Path      string
			FileType  string
			sdHash    string
			comfyHash string
			sdSeed    *int64
			comfySeed *int64
			source    string
			duration  *float64
		}
		// Read into a slice rather than holding a read connection for the
		// whole run.
		imgs, err := db.QueryAll(active.DB.Read, db.ScanRow(func(img *imgRow) []any {
			return []any{&img.ID, &img.Path, &img.FileType, &img.source, &img.duration, &img.sdHash, &img.comfyHash, &img.sdSeed, &img.comfySeed}
		}), `
			SELECT i.id, i.canonical_path, i.file_type, i.source_type, i.duration_seconds,
			       COALESCE(sm.generation_hash, ''),
			       COALESCE(cm.generation_hash, ''),
			       sm.seed, cm.seed
			FROM images i
			LEFT JOIN sd_metadata sm ON sm.image_id = i.id
			LEFT JOIN comfyui_metadata cm ON cm.image_id = i.id
			WHERE i.is_missing = 0
		`)
		if err != nil {
			s.Jobs.Fail(err.Error())
			return
		}
		processed := 0
		updated := 0
		total := len(imgs)
		for _, img := range imgs {
			if ctx.Err() != nil {
				s.Jobs.Complete(fmt.Sprintf("re-extraction cancelled (%d/%d processed, %d updated)", processed, total, updated))
				return
			}
			s.Jobs.Update(processed, total, "Processing…")
			if _, err := galleryext.RecomputePhash(ctx, active, img.ID); err != nil {
				logx.Debugf("re-extract phash %d: %v", img.ID, err)
			}
			sdMeta, comfyMeta, sourceType := picture.ExtractGenerationMeta(img.Path, img.FileType)

			newSDHash := ""
			var newSDSeed *int64
			if sdMeta != nil {
				newSDHash, newSDSeed = sdMeta.GenerationHash, sdMeta.Seed
			}
			newComfyHash := ""
			var newComfySeed *int64
			if comfyMeta != nil {
				newComfyHash, newComfySeed = comfyMeta.GenerationHash, comfyMeta.Seed
			}

			var durationSec *float64
			if picture.IsVideoType(img.FileType) {
				if d, ok := picture.ProbeDurationSeconds(img.Path); ok && (img.duration == nil || *img.duration != d) {
					durationSec = &d
				}
			}

			var manga *models.MangaMetadata
			mangaMoved := false
			if img.FileType == models.FileTypeCBZ {
				if m, err := picture.ReadComicInfo(img.Path); err != nil {
					logx.Warnf("re-extract manga %d: %v", img.ID, err)
				} else {
					if m != nil {
						m.ImageID = img.ID
					}
					manga, mangaMoved = m, !reflect.DeepEqual(m, loadMangaMeta(ctx, active.DB, img.ID))
				}
			}

			// Unchanged hashes and seeds skip the rewrite (the hash leaves the
			// seed out).
			if newSDHash == img.sdHash && newComfyHash == img.comfyHash && sourceType == img.source && durationSec == nil && !mangaMoved &&
				sameSeed(newSDSeed, img.sdSeed) && sameSeed(newComfySeed, img.comfySeed) {
				processed++
				continue
			}

			if err := active.Edit(func(d *db.DB) error {
				return picture.ApplyReExtract(ctx, d, img.ID, sourceType, durationSec, sdMeta, comfyMeta, manga, mangaMoved)
			}); err != nil {
				logx.Warnf("re-extract image %d: %v", img.ID, err)
				processed++
				continue
			}
			processed++
			updated++
			// source_type moved, so the ai-generated tag has to follow it.
			if err := picture.ApplyMetaTags(active.Handle, img.ID); err != nil {
				logx.Debugf("re-extract meta tags %d: %v", img.ID, err)
			}
		}
		s.Jobs.Complete(fmt.Sprintf("Re-extracted metadata for %d image%s (%d updated).", processed, webui.Plural(processed, "", "s"), updated))
	})
}
