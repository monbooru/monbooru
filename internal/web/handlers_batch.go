package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/galleryext"
	"github.com/monbooru/monbooru/internal/lookup"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire/loader"
)

func (s *Server) batchSource(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	site := strings.TrimSpace(r.FormValue("site"))
	url := strings.TrimSpace(r.FormValue("url"))
	if site == "" && url == "" {
		shell.FlashStatus(w, http.StatusBadRequest, "source label or url required")
		return
	}
	if utf8.RuneCountInString(site) > loader.MaxSourceLabel {
		shell.FlashStatus(w, http.StatusBadRequest, fmt.Sprintf("source too long (max %d chars)", loader.MaxSourceLabel))
		return
	}
	if url != "" {
		if utf8.RuneCountInString(url) > loader.MaxURL {
			shell.FlashStatus(w, http.StatusBadRequest, fmt.Sprintf("url too long (max %d chars)", loader.MaxURL))
			return
		}
		if !picture.ValidExternalURL(url) {
			shell.FlashStatus(w, http.StatusBadRequest, "url must start with http:// or https://")
			return
		}
	}

	s.StartScopedJob(w, r, "batch-source", jobs.JobTypeTag, false, func(ids []int64) {
		s.runBatchSource(ids, site, url)
	})
}

func (s *Server) runBatchSource(ids []int64, site, url string) {
	ctx := s.Jobs.Context()
	const chunkSize = 500
	total := len(ids)
	cx := s.Active()

	var n picture.AddedSources
	processed, cancelled, err := jobs.Chunked(ctx, s.Jobs, ids, chunkSize, "adding a source", func(chunk []int64) error {
		return cx.Edit(func(d *db.DB) error {
			c, err := picture.AddSourceToImages(d, chunk, site, url)
			if err != nil {
				return err
			}
			n.Added += c.Added
			n.Had += c.Had
			n.OtherURL += c.OtherURL
			n.NoURL += c.NoURL
			return nil
		})
	})

	var left []string
	if n.Had > 0 {
		left = append(left, fmt.Sprintf("%d already had it", n.Had))
	}
	if n.OtherURL > 0 {
		left = append(left, fmt.Sprintf("%d kept %s other URL", n.OtherURL, webui.Plural(n.OtherURL, "its", "their")))
	}
	if n.NoURL > 0 {
		left = append(left, fmt.Sprintf("%d already had the label, without a URL", n.NoURL))
	}
	done := fmt.Sprintf("Added the source to %d image%s.", n.Added, webui.Plural(n.Added, "", "s"))
	if len(left) > 0 {
		done = fmt.Sprintf("Added the source to %d of %d image%s (%s).", n.Added, processed, webui.Plural(processed, "", "s"), strings.Join(left, ", "))
	}
	s.Jobs.Finish(err, cancelled, fmt.Sprintf("source cancelled (%d/%d processed)", processed, total), done)
}

func (s *Server) batchLookup(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	opts := monloader.BatchLookupOpts{
		Mode:      r.FormValue("mode"),
		PTR:       r.FormValue("ptr") == "1",
		Booru:     r.FormValue("booru") == "1",
		Unsourced: r.FormValue("unsourced") == "1",
	}
	on := r.FormValue("on") == "1"
	switch opts.Mode {
	case "refresh", "schedule":
	case "hash":
		if !opts.PTR && !opts.Booru {
			http.Error(w, "pick at least one lookup backend", http.StatusBadRequest)
			return
		}
	default:
		http.Error(w, "unknown lookup mode", http.StatusBadRequest)
		return
	}
	s.StartScopedJob(w, r, "batch-lookup", jobs.JobTypeTag, false, func(ids []int64) {
		s.runBatchLookup(opts, on, ids)
	})
}

func (s *Server) batchLookupCount(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	ids, ok := s.ResolveBatchScope(w, r, "batch-lookup-count", false)
	if !ok {
		return
	}
	// One read of every sourced id, intersected in memory: a chunked EXISTS
	// probe over a whole-library scope is thousands of round trips.
	withURL, err := lookup.SourcedIDs(s.Db().Read)
	if err != nil {
		shell.FlashStatus(w, http.StatusInternalServerError, "Count failed.")
		return
	}
	slices.Sort(withURL)
	sourced := 0
	for _, id := range ids {
		if _, found := slices.BinarySearch(withURL, id); found {
			sourced++
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int{"total": len(ids), "sourced": sourced, "unsourced": len(ids) - sourced})
}

func (s *Server) runBatchLookup(opts monloader.BatchLookupOpts, on bool, ids []int64) {
	ctx := s.Jobs.Context()
	cx := s.Active()
	if cx == nil {
		s.Jobs.Fail("no active gallery")
		return
	}
	if opts.Mode == "schedule" {
		s.runBatchSchedule(ctx, cx, on, ids)
		return
	}
	s.ml.BatchLookup(ctx, cx, opts, ids)
}

func (s *Server) runBatchSchedule(ctx context.Context, cx *gallery.Gallery, on bool, ids []int64) {
	processed, cancelled, err := jobs.Chunked(ctx, s.Jobs, ids, 500, "setting scheduled lookup", func(chunk []int64) error {
		return galleryext.SetScheduledLookup(cx, chunk, []string{loader.LookupBooru, loader.LookupPTR}, on)
	})
	onOff := "off"
	if on {
		onOff = "on"
	}
	s.Jobs.Finish(err, cancelled, fmt.Sprintf("Scheduled lookup cancelled (%d/%d set)", processed, len(ids)),
		fmt.Sprintf("Scheduled lookup turned %s for %d image%s.", onOff, processed, webui.Plural(processed, "", "s")))
}
