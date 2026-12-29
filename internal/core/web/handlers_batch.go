package web

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire/loader"
)

func (s *Library[C]) ResolveBatchScope(w http.ResponseWriter, r *http.Request, errLabel string, viewOrder bool) ([]int64, bool) {
	scope := strings.TrimSpace(r.FormValue("scope"))
	switch scope {
	case "selection":
		return parseIDList(r.Form["ids"]), true
	case "search":
		return s.searchScopeIDs(w, r, errLabel, viewOrder)
	default:
		shell.FlashStatus(w, http.StatusBadRequest, "scope must be search or selection")
		return nil, false
	}
}

func (s *Library[C]) searchScopeIDs(w http.ResponseWriter, r *http.Request, errLabel string, viewOrder bool) ([]int64, bool) {
	sc := search.NewScope(search.Parse(r.FormValue("q")), s.ReadRatingCookie(r))
	if viewOrder {
		seed, _ := strconv.ParseInt(r.FormValue("seed"), 10, 64)
		sortStr, orderStr := search.ResolveSort(r.FormValue("q"), r.FormValue("sort"), r.FormValue("order"))
		sc = sc.InViewOrder(sortStr, orderStr, seed)
	}
	ids, err := sc.IDs(s.Source())
	if err != nil {
		logx.Errorf("%s search: %v", errLabel, err)
		shell.FlashStatus(w, http.StatusInternalServerError, "Search error.")
		return nil, false
	}
	return ids, true
}

func (s *Library[C]) BatchDelete(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	ids := parseIDList(r.Form["ids"])
	// Chunked IN lists: a query per row costs a read per checkbox, and
	// one list overruns SQLite's parameter limit.
	var known []int64
	err := db.Chunked(ids, 500, func(chunk []int64) error {
		placeholders, args := db.InPlaceholders(chunk)
		part, err := db.QueryIDs(s.Db().Read, `SELECT id FROM images WHERE id IN (`+placeholders+`)`, args...)
		known = append(known, part...)
		return err
	})
	if err != nil {
		logx.Warnf("batch delete: load targets: %v", err)
		shell.FlashStatus(w, http.StatusInternalServerError, "Could not load the selected images.")
		return
	}
	s.startIDsJob(w, jobs.JobTypeDelete, known, s.RunBulkDelete)
}

func (s *Library[C]) DeleteSearchPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	ids, ok := s.searchScopeIDs(w, r, "delete", false)
	if !ok {
		return
	}
	s.startIDsJob(w, jobs.JobTypeDelete, ids, s.RunBulkDelete)
}

func (s *Library[C]) RunBulkDelete(ids []int64) {
	total := len(ids)
	s.Jobs.Update(0, total, "deleting…")
	res, err := s.Active().DeleteImages(s.Jobs.Context(), ids, gallery.DeleteOptions{}, func(done, total int) {
		s.Jobs.Update(done, total, "deleting…")
	})
	deleted := len(res.Deleted)
	summary := fmt.Sprintf("Deleted %d image%s%s.", deleted, webui.Plural(deleted, "", "s"), keptChanged(res.Changed))
	s.Jobs.Finish(err, res.Cancelled, fmt.Sprintf("delete cancelled (%d/%d deleted)", deleted, total), summary)
}

// keptChanged is the clause a delete adds for the files it left on disk.
func keptChanged(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("; kept %d file%s changed since indexing", n, webui.Plural(n, "", "s"))
}

func (s *Library[C]) BatchPlace(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	var folder *string
	if r.Form.Has("folder") {
		raw := r.FormValue("folder")
		folder = &raw
	}
	p, err := gallery.ParsePlacement(folder, r.FormValue("name"), true)
	if err == nil {
		err = p.CheckFolder(s.Boundary())
	}
	if err != nil {
		shell.FlashStatus(w, http.StatusBadRequest, err.Error())
		return
	}
	if p.Folder == nil && !p.Renames() {
		shell.FlashStatus(w, http.StatusBadRequest, "Name or folder required.")
		return
	}

	// The check takes its own job type so its end does not refresh the
	// grid and drop the selection behind the open dialog. It walks the
	// run's display order, so {n} matches.
	if r.FormValue("check") == "1" {
		s.StartScopedJob(w, r, "batch-place-check", jobs.JobTypeCheck, true, func(ids []int64) {
			s.runBatchPlaceCheck(ids, p)
		})
		return
	}
	s.StartScopedJob(w, r, "batch-place", jobs.JobTypeMove, true, func(ids []int64) {
		s.runBatchPlace(ids, p)
	})
}

func (s *Library[C]) perImageLoop(ids []int64, verb, gerund string, op func(i int, id int64) error) (done, failed int, cancelled bool) {
	ctx := s.Jobs.Context()
	total := len(ids)
	s.Jobs.Update(0, total, gerund+"…")
	for i, id := range ids {
		if ctx.Err() != nil {
			return done, failed, true
		}
		if err := op(i, id); err != nil {
			logx.Warnf("batch %s %d: %v", verb, id, err)
			failed++
			continue
		}
		done++
		if (i+1)%25 == 0 || i == total-1 {
			s.Jobs.Update(i+1, total, gerund+"…")
		}
	}
	return done, failed, false
}

func (s *Library[C]) runBatchPlace(ids []int64, p gallery.Placement) {
	total := len(ids)
	verb, gerund, _ := placeVerbs(p.Folder != nil, p.Renames())
	cx := s.Active()
	tally := newPlaceTally()
	done, failed, cancelled := s.perImageLoop(ids, verb, gerund, func(i int, id int64) error {
		folder, name, err := s.Active().Destination(s.Jobs.Context(), p, i, total, id)
		if err != nil {
			return err
		}
		return tally.place(cx, id, folder, name)
	})

	// Named from what the run did: the folder field opens on {folder}, so
	// most renames move nothing.
	past := tally.past()
	summary := fmt.Sprintf("%s %d image%s.", titleCase(past), done, webui.Plural(done, "", "s"))
	if failed > 0 {
		summary = fmt.Sprintf("%s %d image%s, %d failed.", titleCase(past), done, webui.Plural(done, "", "s"), failed)
	}
	summary += tally.tail()
	s.Jobs.Finish(nil, cancelled, fmt.Sprintf("%s cancelled (%d/%d %s)", verb, done, total, past), summary)
}

type placeTally struct {
	moved, renamed, suffixed int
	sources                  map[string]struct{}
}

func newPlaceTally() *placeTally { return &placeTally{sources: map[string]struct{}{}} }

func (t *placeTally) place(cx *gallery.Gallery, id int64, folder, name *string) error {
	res, err := cx.PlaceImage(id, folder, name)
	if err != nil {
		return err
	}
	if res.PrevDir != "" {
		t.sources[res.PrevDir] = struct{}{}
	}
	if res.Moved {
		t.moved++
	}
	if res.Renamed {
		t.renamed++
	}
	if res.Suffixed {
		t.suffixed++
	}
	return nil
}

func (t *placeTally) past() string {
	_, _, past := placeVerbs(t.moved > 0, t.renamed > 0)
	return past
}

func (t *placeTally) tail() string {
	var tail string
	if t.suffixed > 0 {
		tail += fmt.Sprintf(" %d had a taken name and %s numbered.", t.suffixed, webui.Plural(t.suffixed, "was", "were"))
	}
	if n := countEmptiedDirs(t.sources); n > 0 {
		tail += fmt.Sprintf(" %d %s now empty.", n, webui.Plural(n, "folder is", "folders are"))
	}
	return tail
}

func countEmptiedDirs(dirs map[string]struct{}) int {
	n := 0
	for dir := range dirs {
		if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
			n++
		}
	}
	return n
}

func (s *Library[C]) runBatchPlaceCheck(ids []int64, p gallery.Placement) {
	total := len(ids)
	planned := make(map[string]bool, total)
	collisions := 0
	done, failed, cancelled := s.perImageLoop(ids, "check", "checking", func(i int, id int64) error {
		folder, name, err := s.Active().Destination(s.Jobs.Context(), p, i, total, id)
		if err != nil {
			return err
		}
		_, numbered, err := files.PlannedPath(s.Db(), s.Boundary(), id, folder, name, planned)
		if err != nil {
			return err
		}
		if numbered {
			collisions++
		}
		return nil
	})

	summary := fmt.Sprintf("Checked %d image%s: no name is already taken.", done, webui.Plural(done, "", "s"))
	if collisions > 0 {
		summary = fmt.Sprintf("Checked %d image%s: %d would be numbered, %s already taken.", done, webui.Plural(done, "", "s"), collisions, webui.Plural(collisions, "its name is", "their names are"))
	}
	if failed > 0 {
		summary += fmt.Sprintf(" %d could not be checked.", failed)
	}
	s.Jobs.Finish(nil, cancelled, fmt.Sprintf("check cancelled (%d/%d checked)", done, total), summary)
}

func (s *Library[C]) BatchTag(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	op := strings.TrimSpace(r.FormValue("op"))
	if op != "add" && op != "remove" {
		shell.FlashStatus(w, http.StatusBadRequest, "op must be add or remove")
		return
	}
	tagInput, ok := shell.RequiredFormFlash(w, r, "tags", "No tags provided.")
	if !ok {
		return
	}
	catTags, unknownCats, parseErrMsg := s.parseTagInput(tagInput)
	if parseErrMsg != "" {
		shell.FlashStatus(w, http.StatusBadRequest, parseErrMsg)
		return
	}
	if len(catTags) == 0 {
		shell.FlashStatus(w, http.StatusBadRequest, "No tags to apply.")
		return
	}

	note := unknownCategoryNote(unknownCats)
	s.StartScopedJob(w, r, "batch-tag", jobs.JobTypeTag, false, func(ids []int64) {
		s.runBatchTag(ids, op, catTags, note)
	})
}

func (s *Library[C]) runBatchTag(ids []int64, op string, catTags []catTag, note string) {
	var tagIDs []int64
	var refused skipReasons
	var unmatched []string
	if op == "add" {
		for _, ct := range catTags {
			t, err := s.TagSvc().GetOrCreateTag(ct.name, ct.catID)
			if err != nil {
				logx.Warnf("batch-tag get-or-create %q: %v", ct.name, err)
				refused.add(fmt.Errorf("%s: %w", ct.name, err))
				continue
			}
			tagIDs = append(tagIDs, t.ID)
		}
	} else {
		for _, ct := range catTags {
			t, err := s.TagSvc().FindTag(ct.name, ct.catID)
			if err != nil {
				unmatched = append(unmatched, s.tagTokenLabel(ct))
				continue
			}
			tagIDs = append(tagIDs, t.ID)
		}
	}
	if len(tagIDs) == 0 {
		if refused.any() {
			s.Jobs.Fail("nothing to add: " + refused.String())
			return
		}
		s.Jobs.Complete(fmt.Sprintf("nothing to %s (no matching tags)", op))
		return
	}

	label, summary := "tagging", "Tagged"
	if op == "remove" {
		label, summary = "untagging", "Untagged"
	}

	total := len(ids)
	progress := func(done, total int) { s.Jobs.Update(done, total, label+"…") }
	progress(0, total)
	batch := s.TagSvc().BatchRemoveTags
	if op == "add" {
		batch = s.TagSvc().BatchAddTags
	}
	res, err := batch(s.Jobs.Context(), ids, tagIDs, progress)

	done := fmt.Sprintf("%s %d of %d image%s (%d row change%s).", summary, res.Touched, res.Processed, webui.Plural(res.Processed, "", "s"), res.Changed, webui.Plural(res.Changed, "", "s"))
	if note != "" {
		done += " " + note + "."
	}
	if refused.any() {
		done += " Refused: " + refused.String() + "."
	}
	if note := joinLabeled("no tag matched: ", ", ", unmatched); note != "" {
		done += " " + note + "."
	}
	if res.Replaced > 0 {
		done += fmt.Sprintf(" Replaced the rating on %d image%s.", res.Replaced, webui.Plural(res.Replaced, "", "s"))
	}
	if res.Kept > 0 {
		done += fmt.Sprintf(" Kept %d row%s another tag on the image implies.", res.Kept, webui.Plural(res.Kept, "", "s"))
	}
	s.Jobs.Finish(err, res.Cancelled, fmt.Sprintf("%s cancelled (%d/%d processed)", label, res.Processed, total), done)
}

func (s *Library[C]) BatchStrip(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	mode := strings.TrimSpace(r.FormValue("mode"))
	switch mode {
	case "user", "auto", "all", "source", "source-all", "stale":
	default:
		shell.FlashStatus(w, http.StatusBadRequest, "mode must be user, auto, all, source, source-all, or stale")
		return
	}
	var filterName string
	switch mode {
	case "auto":
		filterName = strings.TrimSpace(r.FormValue("tagger_name"))
	case "source":
		var ok bool
		if filterName, ok = shell.RequiredFormFlash(w, r, "source", "pick a source"); !ok {
			return
		}
	}

	s.StartScopedJob(w, r, "batch-strip", jobs.JobTypeTag, false, func(ids []int64) {
		s.runBatchStrip(ids, mode, filterName)
	})
}

func (s *Library[C]) runBatchStrip(ids []int64, mode, filterName string) {
	var label, summary string
	switch mode {
	case "user":
		label, summary = "removing user tags", "Removed user tags from"
	case "auto":
		if filterName != "" {
			label = fmt.Sprintf("removing %s auto-tags", filterName)
			summary = fmt.Sprintf("Removed %s auto-tags from", filterName)
		} else {
			label, summary = "removing auto-tags", "Removed auto-tags from"
		}
	case "source":
		label = fmt.Sprintf("removing %s tags", filterName)
		summary = fmt.Sprintf("Removed %s tags from", filterName)
	case "source-all":
		label, summary = "removing source tags", "Removed source tags from"
	case "stale":
		label, summary = "removing stale tags", "Removed stale tags from"
	case "all":
		label, summary = "removing tags", "Removed all tags from"
	}

	total := len(ids)
	s.Jobs.Update(0, total, label+"…")
	res, err := s.TagSvc().StripTags(s.Jobs.Context(), ids, tags.StripSpec{Mode: mode, Name: filterName}, func(done, total int) {
		s.Jobs.Update(done, total, label+"…")
	})
	done := fmt.Sprintf("%s %d of %d image%s (%d row change%s).", summary, res.Touched, res.Processed, webui.Plural(res.Processed, "", "s"), res.Removed, webui.Plural(res.Removed, "", "s"))
	if res.Kept > 0 {
		done += fmt.Sprintf(" Kept %d row%s another tag on the image implies.", res.Kept, webui.Plural(res.Kept, "", "s"))
	}
	s.Jobs.Finish(err, res.Cancelled, fmt.Sprintf("%s cancelled (%d/%d processed)", label, res.Processed, total), done)
}

func (s *Library[C]) BatchInbox(w http.ResponseWriter, r *http.Request) {
	s.StartScopedJob(w, r, "batch-inbox", jobs.JobTypeTag, false, func(ids []int64) {
		s.runBulkToggle(ids, item.FlagInbox, "inbox state", "inbox toggle", "Toggled inbox state")
	})
}

func (s *Library[C]) BatchFavorite(w http.ResponseWriter, r *http.Request) {
	s.StartScopedJob(w, r, "batch-favorite", jobs.JobTypeTag, false, func(ids []int64) {
		s.runBulkToggle(ids, item.FlagFavorited, "favorite state", "favorite toggle", "Toggled favorite state")
	})
}

func (s *Library[C]) StartScopedJob(w http.ResponseWriter, r *http.Request, scopeLabel, jobType string, viewOrder bool, run func([]int64), others ...string) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	ids, ok := s.ResolveBatchScope(w, r, scopeLabel, viewOrder)
	if !ok {
		return
	}
	s.startIDsJob(w, jobType, ids, run, others...)
}

func (s *Library[C]) runBulkToggle(ids []int64, flag item.ImageFlag, progressNoun, cancelNoun, successNoun string) {
	ctx := s.Jobs.Context()
	const chunkSize = 500
	total := len(ids)
	cx := s.Active()

	processed, cancelled, err := jobs.Chunked(ctx, s.Jobs, ids, chunkSize, "toggling "+progressNoun, func(chunk []int64) error {
		return cx.ToggleFlags(chunk, flag)
	})
	s.Jobs.Finish(err, cancelled, fmt.Sprintf("%s cancelled (%d/%d toggled)", cancelNoun, processed, total), fmt.Sprintf("%s for %d image%s.", successNoun, processed, webui.Plural(processed, "", "s")))
}

func (s *Library[C]) BatchCollection(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	collectionVal, ok := shell.RequiredFormFlash(w, r, "collection", "Collection label required.")
	if !ok {
		return
	}
	if utf8.RuneCountInString(collectionVal) > loader.MaxCollection {
		shell.FlashStatus(w, http.StatusBadRequest, "Collection label too long.")
		return
	}
	mode := r.FormValue("mode")
	if mode != "remove" {
		mode = "add"
	}

	s.StartScopedJob(w, r, "batch-collection", jobs.JobTypeTag, false, func(ids []int64) {
		s.runBatchCollection(ids, collectionVal, mode)
	})
}

func (s *Library[C]) runBatchCollection(ids []int64, label, mode string) {
	ctx := s.Jobs.Context()
	const chunkSize = 500
	total := len(ids)
	remove := mode == "remove"
	verb := "adding to collection"
	if remove {
		verb = "removing from collection"
	}

	cx := s.Active()
	processed, cancelled, err := jobs.Chunked(ctx, s.Jobs, ids, chunkSize, verb, func(chunk []int64) error {
		return cx.Edit(func(d *db.DB) error {
			if remove {
				return collections.RemoveCollectionFromImages(d, chunk, label)
			}
			return collections.AddCollectionToImages(d, chunk, label)
		})
	})
	done := fmt.Sprintf("Added %d image%s to collection.", processed, webui.Plural(processed, "", "s"))
	if remove {
		done = fmt.Sprintf("Removed %d image%s from collection.", processed, webui.Plural(processed, "", "s"))
	}
	s.Jobs.Finish(err, cancelled, fmt.Sprintf("collection cancelled (%d/%d processed)", processed, total), done)
}
