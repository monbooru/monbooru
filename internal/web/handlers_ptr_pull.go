package web

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/webui"
)

type ptrPullRow struct{ Tag, Color, Note string }

func (s *Server) ptrPullDialog(w http.ResponseWriter, r *http.Request) {
	const refusal = "the Public Tag Repository is unavailable"
	id, sha, ok := s.ptrImageTarget(w, r, s.ml.PTRReady, refusal)
	if !ok {
		return
	}
	preview, err := s.ml.ImageContribPreview(r.Context(), s.TagSvc, id, sha)
	if err != nil || preview.Pull == nil {
		http.Error(w, refusal, http.StatusConflict)
		return
	}
	impliers, err := monloader.PullImpliers(s.TagSvc(), preview.Pull)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	color := s.contribTagColor()
	adds := make([]ptrPullRow, len(preview.Pull))
	for i, tag := range preview.Pull {
		adds[i] = ptrPullRow{Tag: tag, Color: color(tag)}
		if by := impliers[tag]; by != "" {
			adds[i].Note = "implied by " + by
		}
	}
	var held []ptrPullRow
	for _, tag := range s.ml.PTRUnattributed(r.Context(), s.TagSvc, id, preview) {
		held = append(held, ptrPullRow{Tag: tag, Color: color(tag), Note: "already here"})
	}
	s.RenderTemplate(w, "partials/ptr_pull_dialog.html", map[string]any{
		"ImageID": id, "SHA256": sha, "Adds": adds, "Held": held,
	})
}

func (s *Server) ptrPullPost(w http.ResponseWriter, r *http.Request) {
	id, cx, _, ok := s.ImageAndGallery(w, r)
	if !ok {
		return
	}
	refuse := func(msg string) {
		s.RenderTemplate(w, "partials/ptr_contrib_flash.html", map[string]any{"Err": msg})
	}
	sha, _, err := files.ImageSHAAndType(cx.DB.Read, id)
	if err != nil || sha != r.FormValue("sha256") {
		refuse("this image changed; reopen the dialog")
		return
	}
	sum, err := s.ml.PullPTR(r.Context(), cx, id, sha, r.Form["tag"])
	switch {
	case errors.Is(err, monloader.ErrNothingToPull), errors.Is(err, monloader.ErrPTRUnavailable):
		refuse(err.Error())
		return
	case err != nil:
		refuse("could not pull: " + err.Error())
		return
	}
	msg := "Recorded the Public Tag Repository as a source."
	if sum.TagsAdded > 0 {
		msg = fmt.Sprintf("Pulled %d %s from the Public Tag Repository.", sum.TagsAdded, webui.Plural(sum.TagsAdded, "tag", "tags"))
	}
	shell.HXDone(w, r, msg, "", fmt.Sprintf("/images/%d", id))
}
