package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

func (s *Library[C]) RejectTagsPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	fallback, err := strconv.ParseInt(r.FormValue("category_id"), 10, 64)
	if err != nil {
		shell.ExternalErr(w, r, "Invalid category.", http.StatusBadRequest)
		return
	}
	tokens, err := splitTagTokens(r.FormValue("name"))
	if err != nil {
		shell.ExternalErr(w, r, err.Error(), http.StatusBadRequest)
		return
	}
	if len(tokens) == 0 {
		shell.ExternalErr(w, r, "Name required.", http.StatusBadRequest)
		return
	}
	var rejected, refused, namespaces []string
	seen := map[string]bool{}
	for _, token := range tokens {
		name, catID, ns, err := s.typedCategory(token, fallback)
		namespaces = append(namespaces, ns)
		if err == nil {
			key := strconv.FormatInt(catID, 10) + ":" + tags.NormalizeTagName(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			tag, terr := s.TagSvc().RejectTagName(name, catID)
			if terr == nil {
				rejected = append(rejected, tag.Name)
				continue
			}
			err = terr
		}
		refused = append(refused, token+": "+err.Error())
	}
	if len(rejected) == 0 {
		shell.ExternalErr(w, r, strings.Join(refused, "; "), http.StatusBadRequest)
		return
	}
	msg := "Rejected " + rejected[0] + "."
	if len(rejected) > 1 {
		msg = fmt.Sprintf("Rejected %d names: %s.", len(rejected), strings.Join(rejected, ", "))
	}
	msg = withNote(msg, unknownPrefixNote(namespaces...))
	if len(refused) > 0 {
		msg += " Refused " + strings.Join(refused, "; ") + "."
	}
	if !shell.IsHTMXRequest(r) {
		http.Redirect(w, r, "/tags?type=rejected", http.StatusSeeOther)
		return
	}
	kind := "ok"
	if len(refused) > 0 {
		kind = "warn"
	}
	shell.SetFlashHeader(w, msg, kind, nil)
	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Library[C]) RejectTagPost(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.PathInt64(w, r, "id")
	if !ok {
		return
	}
	tag, err := s.TagSvc().GetTag(id)
	if err == nil {
		err = s.TagSvc().RejectTag(id)
	}
	if err != nil {
		msg := "Error: " + err.Error()
		if errors.Is(err, tags.ErrTagNotFound) {
			msg = "Tag not found."
		}
		shell.HXRefuse(w, r, http.StatusBadRequest, msg)
		return
	}
	shell.SetFlashHeader(w, "Rejected "+tag.Name+".", "ok",
		map[string]any{"tag-relations-changed": ""})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Library[C]) UnrejectTagPost(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.PathInt64(w, r, "id")
	if !ok {
		return
	}
	tag, err := s.TagSvc().GetTag(id)
	if err == nil {
		err = s.TagSvc().UnrejectTag(id)
	}
	if err != nil {
		msg := "Error: " + err.Error()
		if errors.Is(err, tags.ErrTagNotFound) {
			msg = "Tag not found."
		}
		shell.FlashHeaderErr(w, http.StatusBadRequest, msg)
		return
	}
	if !shell.IsHTMXRequest(r) {
		http.Redirect(w, r, "/tags/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	shell.SetFlashHeader(w, tag.Name+" is a tag again.", "ok", nil)
	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Library[C]) RejectTagsSearchPost(w http.ResponseWriter, r *http.Request) {
	s.StartTagScopeRun(w, r, s.runRejectTagsByIDs)
}

func (s *Library[C]) runRejectTagsByIDs(ids []int64) {
	rejected, skipped, reasons, cancelled := s.runTagScopeLoop(ids, "rejecting tags…", 50, func(id int64) (bool, error) {
		if err := s.TagSvc().RejectTag(id); err != nil {
			logx.Warnf("reject tag %d: %v", id, err)
			return false, err
		}
		return true, nil
	})

	summary := skippedSuffix(fmt.Sprintf("rejected %d tag%s", rejected, webui.Plural(rejected, "", "s")), skipped)
	s.finishTagScopeJob(rejected, reasons, cancelled, "reject tags", summary)
}
