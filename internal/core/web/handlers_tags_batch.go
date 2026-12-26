package web

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

// Capped at three: the job summary is one line and the only place they show.
type skipReasons struct {
	seen    []string
	dropped int
}

func (s *skipReasons) add(err error) {
	msg := err.Error()
	if slices.Contains(s.seen, msg) {
		return
	}
	if len(s.seen) >= 3 {
		s.dropped++
		return
	}
	s.seen = append(s.seen, msg)
}

func (s *skipReasons) any() bool { return len(s.seen) > 0 }

func (s *skipReasons) String() string {
	out := strings.Join(s.seen, "; ")
	if s.dropped > 0 {
		out += fmt.Sprintf("; and %d more", s.dropped)
	}
	return out
}

// No change plus a refusal fails: every completion shows a green check.
func (s *Library[C]) finishTagScopeJob(changed int, reasons skipReasons, cancelled bool, noun, summary string) {
	if reasons.any() {
		summary += ": " + reasons.String()
	}
	var failed error
	if !cancelled && changed == 0 && reasons.any() {
		failed = errors.New(summary)
	}
	s.Jobs.Finish(failed, cancelled, fmt.Sprintf("%s cancelled (%s)", noun, summary), summary)
}

func (s *Library[C]) resolveTagScope(r *http.Request) ([]int64, error) {
	q := r.Form
	// An empty ids is an empty selection; a missing one means the filter.
	if q.Has("ids") {
		idsStr := strings.TrimSpace(q.Get("ids"))
		if idsStr == "" {
			return nil, nil
		}
		var ids []int64
		for _, part := range strings.Split(idsStr, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("bad tag id %q", part)
			}
			ids = append(ids, id)
		}
		return ids, nil
	}
	// The listing's own filter, so the escalation acts on what the page shows.
	filter := s.tagListingFilter(tagListingParamsFrom(q))
	filter.PageIndex, filter.Limit = 0, 0
	return s.TagSvc().ListTagIDs(filter)
}

func (s *Library[C]) StartTagScopeRun(w http.ResponseWriter, r *http.Request, run func(ids []int64)) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	ids, err := s.resolveTagScope(r)
	if err != nil {
		shell.FlashStatus(w, http.StatusBadRequest, err.Error())
		return
	}
	s.startIDsJob(w, jobs.JobTypeTag, ids, run)
}

// op returns true for a changed row, false for a skip; an error is a refusal.
func (s *Library[C]) runTagScopeLoop(ids []int64, gerund string, stride int, op func(id int64) (bool, error)) (changed, skipped int, reasons skipReasons, cancelled bool) {
	ctx := s.Jobs.Context()
	total := len(ids)
	s.Jobs.Update(0, total, gerund)
	for i, id := range ids {
		if ctx.Err() != nil {
			return changed, skipped, reasons, true
		}
		switch ok, err := op(id); {
		case err != nil:
			reasons.add(err)
			skipped++
		case ok:
			changed++
		default:
			skipped++
		}
		if (i+1)%stride == 0 || i+1 == total {
			s.Jobs.Update(i+1, total, gerund)
		}
	}
	return changed, skipped, reasons, false
}

func skippedSuffix(summary string, skipped int) string {
	if skipped > 0 {
		summary += fmt.Sprintf(", skipped %d", skipped)
	}
	return summary
}

func (s *Library[C]) BatchTagCategoryPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	catID, err := strconv.ParseInt(r.FormValue("category_id"), 10, 64)
	if err != nil {
		shell.FlashStatus(w, http.StatusBadRequest, "Invalid category.")
		return
	}
	merge := r.FormValue("merge") == "1"
	keep := r.FormValue("keep_alias") == "1"
	s.StartTagScopeRun(w, r, func(ids []int64) { s.runBatchTagCategory(ids, catID, merge, keep) })
}

func (s *Library[C]) runBatchTagCategory(ids []int64, catID int64, merge, keep bool) {
	mergedCount := 0
	changed, skipped, reasons, cancelled := s.runTagScopeLoop(ids, "moving tags…", 50, func(id int64) (bool, error) {
		var current int64
		if err := s.Db().Read.QueryRow(`SELECT category_id FROM tags WHERE id = ?`, id).Scan(&current); err == nil && current == catID {
			return false, nil
		}
		if !merge {
			move := s.TagSvc().ChangeTagCategory
			if keep {
				move = s.TagSvc().ChangeTagCategoryKeepAlias
			}
			if err := move(id, catID); err != nil {
				logx.Warnf("batch category tag %d: %v", id, err)
				return false, err
			}
			return true, nil
		}
		didMerge, err := s.TagSvc().ChangeTagCategoryMerge(id, catID, keep)
		if err != nil {
			logx.Warnf("batch category tag %d: %v", id, err)
			return false, err
		}
		if didMerge {
			mergedCount++
		}
		return true, nil
	})

	summary := fmt.Sprintf("moved %d tag%s", changed-mergedCount, webui.Plural(changed-mergedCount, "", "s"))
	if mergedCount > 0 {
		summary += fmt.Sprintf(", merged %d", mergedCount)
	}
	s.finishTagScopeJob(changed, reasons, cancelled, "category move", skippedSuffix(summary, skipped))
}

func (s *Library[C]) BatchTagAliasPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	canon, msg := s.resolveCanonicalTagInput(r.FormValue("canonical_id"), true)
	if msg != "" {
		shell.FlashStatus(w, http.StatusBadRequest, msg)
		return
	}
	s.StartTagScopeRun(w, r, func(ids []int64) {
		canonID, err := s.canonicalID(canon)
		if err != nil {
			s.Jobs.Fail(err.Error())
			return
		}
		s.runBatchTagAlias(ids, canonID)
	})
}

func (s *Library[C]) runBatchTagAlias(ids []int64, canonID int64) {
	ids = slices.DeleteFunc(ids, func(id int64) bool { return id == canonID })
	aliased, skipped, reasons, cancelled := s.runTagScopeLoop(ids, "aliasing tags…", 50, func(id int64) (bool, error) {
		if err := s.TagSvc().MergeTags(id, canonID); err != nil {
			logx.Warnf("batch alias tag %d: %v", id, err)
			return false, err
		}
		return true, nil
	})

	summary := skippedSuffix(fmt.Sprintf("aliased %d tag%s to %s", aliased, webui.Plural(aliased, "", "s"), s.qualifiedTagName(canonID)), skipped)
	s.finishTagScopeJob(aliased, reasons, cancelled, "alias", summary)
}

func (s *Library[C]) BatchMergeFoldedPost(w http.ResponseWriter, r *http.Request) {
	s.StartTagScopeRun(w, r, s.runMergeFolded)
}

func (s *Library[C]) runMergeFolded(ids []int64) {
	s.Jobs.Update(0, len(ids), "merging folded tags…")
	res, err := s.TagSvc().MergeFolded(s.Jobs.Context(), ids)
	if err != nil {
		s.Jobs.Fail(err.Error())
		return
	}
	var reasons skipReasons
	for _, e := range res.Refused {
		reasons.add(e)
	}
	summary := skippedSuffix(fmt.Sprintf("merged %d folded tag%s", res.Merged, webui.Plural(res.Merged, "", "s")), res.Skipped)
	s.finishTagScopeJob(res.Merged, reasons, res.Cancelled, "folded merge", summary)
}

func (s *Library[C]) BatchTagImplyPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	remove := r.FormValue("mode") == "remove"
	tokens, err := splitTagTokens(r.FormValue("target"))
	if err != nil {
		shell.FlashStatus(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(tokens) == 0 {
		shell.FlashStatus(w, http.StatusBadRequest, "Tag name is required.")
		return
	}
	// Every token resolves before the job starts: one bad token refuses the
	// run rather than leaving it half applied.
	targets := make([]canonicalRef, 0, len(tokens))
	for _, token := range tokens {
		ref, msg := s.resolveCanonicalTagInput(token, !remove)
		if msg != "" {
			if len(tokens) > 1 {
				msg = token + ": " + msg
			}
			shell.FlashStatus(w, http.StatusBadRequest, msg)
			return
		}
		targets = append(targets, ref)
	}
	s.StartTagScopeRun(w, r, func(ids []int64) {
		var targetIDs []int64
		for _, ref := range targets {
			id, err := s.canonicalID(ref)
			if err != nil {
				s.Jobs.Fail(err.Error())
				return
			}
			if !slices.Contains(targetIDs, id) {
				targetIDs = append(targetIDs, id)
			}
		}
		s.runBatchTagImply(ids, targetIDs, remove)
	})
}

func (s *Library[C]) runBatchTagImply(ids, targetIDs []int64, remove bool) {
	ctx := s.Jobs.Context()
	verb := "declaring implications…"
	if remove {
		verb = "removing implications…"
	}

	var removeClosure []int64
	if remove {
		for _, targetID := range targetIDs {
			closure, err := s.TagSvc().ImplicationClosure(targetID)
			if err != nil {
				s.Jobs.Fail(err.Error())
				return
			}
			for _, id := range closure {
				if !slices.Contains(removeClosure, id) {
					removeClosure = append(removeClosure, id)
				}
			}
		}
	}

	edges, reapplied := 0, 0
	var partial skipReasons
	changed, skipped, reasons, cancelled := s.runTagScopeLoop(ids, verb, 10, func(parentID int64) (bool, error) {
		touched := 0
		var refusal error
		for _, targetID := range targetIDs {
			if targetID == parentID {
				continue
			}
			var err error
			if remove {
				err = s.TagSvc().RemoveImplication(parentID, targetID)
			} else {
				var created bool
				if created, err = s.TagSvc().AddImplicationFrom(parentID, targetID, "user"); err == nil && !created {
					reapplied++
				}
			}
			if err != nil {
				logx.Warnf("batch imply parent %d -> %d: %v", parentID, targetID, err)
				if refusal == nil {
					refusal = err
				}
				continue
			}
			touched++
		}
		edges += touched
		if touched > 0 {
			var err error
			if remove {
				_, err = s.TagSvc().SweepImplicationRemoval(ctx, parentID, removeClosure, nil)
			} else {
				_, err = s.TagSvc().PropagateImplication(ctx, parentID, nil)
			}
			if err != nil {
				logx.Warnf("batch imply walk parent %d: %v", parentID, err)
			}
		}
		if refusal != nil && touched == 0 {
			return false, refusal
		}
		if refusal != nil {
			partial.add(refusal)
		}
		return touched > 0, nil
	})
	for _, msg := range partial.seen {
		reasons.add(errors.New(msg))
	}
	reasons.dropped += partial.dropped

	names := make([]string, len(targetIDs))
	for i, id := range targetIDs {
		names[i] = s.qualifiedTagName(id)
	}
	noun := "declared"
	if remove {
		noun = "removed"
	}
	summary := fmt.Sprintf("%s %d implication%s of %s", noun, edges-reapplied, webui.Plural(edges-reapplied, "", "s"), strings.Join(names, ", "))
	if reapplied > 0 {
		summary += fmt.Sprintf(", re-applied %d", reapplied)
	}
	summary = skippedSuffix(summary, skipped)
	s.finishTagScopeJob(changed, reasons, cancelled, "implication batch", summary)
}

func cleanTagName(name, chars string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(chars, r) {
			return -1
		}
		return r
	}, name)
}

type cleanStep struct {
	ID      int64
	Name    string
	Cleaned string
	// rename, merge or skip; empty when the name holds none of the characters.
	Action string
	Into   int64
	// The merge target's name, or why the tag is skipped.
	Note string
}

// planClean decides one tag's fate against the catalog as it stands, plus
// planned, the names earlier steps of a dry run would have taken.
func (s *Library[C]) planClean(t *tags.Tag, chars string, planned map[string]int64) cleanStep {
	step := cleanStep{ID: t.ID, Name: t.Name}
	cleaned := cleanTagName(t.Name, chars)
	if cleaned == t.Name {
		return step
	}
	step.Action = "skip"
	switch {
	case t.IsAlias:
		step.Note = "an alias"
		return step
	case t.CategoryID == s.TagSvc().RatingCategoryID():
		step.Note = "a rating"
		return step
	}
	normalized, err := tags.ValidateTagName(cleaned)
	if err != nil {
		step.Note = err.Error()
		return step
	}
	step.Cleaned = normalized
	key := strconv.FormatInt(t.CategoryID, 10) + ":" + normalized
	into, ok := planned[key]
	if !ok {
		if _, into, err = s.TagSvc().NameHolder(normalized, t.CategoryID, t.ID); err != nil {
			step.Note = err.Error()
			return step
		}
	}
	switch into {
	case 0:
		step.Action = "rename"
		if planned != nil {
			planned[key] = t.ID
		}
	case t.ID:
		step.Note = "its own alias holds " + normalized
	default:
		step.Action, step.Into = "merge", into
		step.Note = s.qualifiedTagName(into)
		if ok {
			step.Note = t.CategoryName + ":" + normalized
		}
	}
	return step
}

const cleanPreviewRows = 50

func (s *Library[C]) BatchTagCleanPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	chars := r.FormValue("chars")
	if strings.TrimSpace(chars) == "" {
		if r.FormValue("check") == "1" {
			return
		}
		shell.FlashStatus(w, http.StatusBadRequest, "Type the characters to remove.")
		return
	}
	if r.FormValue("check") == "1" {
		s.batchTagCleanPreview(w, r, chars)
		return
	}
	s.StartTagScopeRun(w, r, func(ids []int64) { s.runBatchTagClean(ids, chars) })
}

func (s *Library[C]) batchTagCleanPreview(w http.ResponseWriter, r *http.Request, chars string) {
	ids, err := s.resolveTagScope(r)
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	data := struct {
		Steps                                   []cleanStep
		Renames, Merges, Skips, Unchanged, More int
	}{}
	planned := map[string]int64{}
	err = db.Chunked(ids, 500, func(chunk []int64) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		found, err := s.TagSvc().GetTags(chunk)
		if err != nil {
			return err
		}
		for _, id := range chunk {
			t := found[id]
			if t == nil {
				continue
			}
			step := s.planClean(t, chars, planned)
			switch step.Action {
			case "":
				data.Unchanged++
				continue
			case "rename":
				data.Renames++
			case "merge":
				data.Merges++
			default:
				data.Skips++
			}
			if len(data.Steps) == cleanPreviewRows {
				data.More++
				continue
			}
			data.Steps = append(data.Steps, step)
		}
		return nil
	})
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	s.RenderTemplate(w, "partials/tag_clean_preview.html", data)
}

// A merge leaves the old name behind as an alias, and a rename keeps it
// as one, so a source still sending the old spelling lands on the
// cleaned tag.
func (s *Library[C]) runBatchTagClean(ids []int64, chars string) {
	renamed, merged := 0, 0
	changed, skipped, reasons, cancelled := s.runTagScopeLoop(ids, "cleaning names…", 20, func(id int64) (bool, error) {
		t, err := s.TagSvc().GetTag(id)
		if err != nil {
			return false, err
		}
		switch step := s.planClean(t, chars, nil); step.Action {
		case "rename":
			if err := s.TagSvc().RenameTagKeepAlias(id, step.Cleaned); err != nil {
				return false, err
			}
			renamed++
		case "merge":
			if err := s.TagSvc().MergeTags(id, step.Into); err != nil {
				return false, err
			}
			merged++
		default:
			return false, nil
		}
		return true, nil
	})
	summary := fmt.Sprintf("renamed %d tag%s, merged %d", renamed, webui.Plural(renamed, "", "s"), merged)
	s.finishTagScopeJob(changed, reasons, cancelled, "name cleanup", skippedSuffix(summary, skipped))
}

func (s *Library[C]) BatchTagDistinctPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	ids, err := s.resolveTagScope(r)
	if err != nil {
		shell.FlashHeaderErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if r.FormValue("mode") == "remove" {
		n, err := s.TagSvc().UnmarkDistinct(ids)
		if err != nil {
			shell.FlashHeaderErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n == 0 {
			shell.FlashHeaderErr(w, http.StatusBadRequest, "None of the selected tags is marked distinct.")
			return
		}
		shell.HXDone(w, r, fmt.Sprintf("Unmarked %d distinct pair%s.", n, webui.Plural(n, "", "s")), "", "/tags")
		return
	}
	marked, skipped, err := s.TagSvc().MarkDistinct(ids)
	if err != nil {
		shell.FlashHeaderErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if marked == 0 {
		msg := "The selected tags are already marked distinct."
		if len(ids)-skipped < 2 {
			msg = "Select two or more tags that share a name."
		}
		shell.FlashHeaderErr(w, http.StatusBadRequest, msg)
		return
	}
	msg := fmt.Sprintf("Marked %d pair%s distinct.", marked, webui.Plural(marked, "", "s"))
	if skipped > 0 {
		msg += fmt.Sprintf(" Skipped %d tag%s with no same-name tag selected.", skipped, webui.Plural(skipped, "", "s"))
	}
	shell.HXDone(w, r, msg, "", "/tags")
}

func (s *Library[C]) UnmarkTagDistinctDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.PathInt64(w, r, "id")
	if !ok {
		return
	}
	otherID, ok := shell.PathInt64(w, r, "otherID")
	if !ok {
		return
	}
	if _, err := s.TagSvc().UnmarkDistinctPair(id, otherID); err != nil {
		shell.FlashHeaderErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	shell.HXDone(w, r, "Unmarked: the pair counts as a conflict again.", "", fmt.Sprintf("/tags/%d", id))
}
