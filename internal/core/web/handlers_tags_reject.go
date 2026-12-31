package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/app/shell"
)

func (s *Library[C]) RejectTagsPost(w http.ResponseWriter, r *http.Request) {
	fallback, tokens, ok := tagBoxForm(w, r)
	if !ok {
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
	tagBoxDone(w, r, withNote(msg, unknownPrefixNote(namespaces...)), refused, "/tags?type=rejected")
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
	shell.HXDone(w, r, tag.Name+" is a tag again.", "", "/tags/"+strconv.FormatInt(id, 10))
}

func (s *Library[C]) RejectTagsSearchPost(w http.ResponseWriter, r *http.Request) {
	s.StartTagScopeRun(w, r, s.runRejectTagsByIDs)
}

func (s *Library[C]) runRejectTagsByIDs(ids []int64) {
	s.runEachTag(ids, "reject", "rejecting", "rejected", s.TagSvc().RejectTag)
}
