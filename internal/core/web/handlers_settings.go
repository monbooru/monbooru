package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

type ScheduleChoice struct {
	Name string
	Hint string
	On   bool
}

func (s *Library[C]) SettingsFilesPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	uploadFolder := strings.TrimSpace(r.FormValue("default_upload_folder"))
	folderTmpl, err := files.ParseNameTemplate(uploadFolder, files.ScopeUploadFolder)
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	// A tokened folder resolves per image, so only a literal one can be
	// checked here.
	if !folderTmpl.HasTokens() {
		if _, err := s.Boundary().ResolveSubdir(uploadFolder); err != nil {
			shell.WriteInlineFlash(w, "err", err.Error())
			return
		}
	}
	uploadName := strings.TrimSpace(r.FormValue("default_upload_name"))
	if _, err := files.ParseNameTemplate(uploadName, files.ScopeUploadName); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	saved := func() {}
	if err := s.WithConfig(func(c *C) error {
		sec := s.O.Sections(c)
		if s.EnvPinned("gallery.watch_enabled") == "" {
			sec.Gallery.WatchEnabled = r.FormValue("watch_enabled") == "on"
		}
		if n, err := strconv.Atoi(r.FormValue("max_file_size_mb")); err == nil && n >= 0 && s.EnvPinned("gallery.max_file_size_mb") == "" {
			sec.Gallery.MaxFileSizeMB = n
		}
		sec.Gallery.DefaultUploadFolder = uploadFolder
		sec.Gallery.DefaultUploadName = uploadName
		sec.Gallery.RenameOnIngest = r.FormValue("rename_on_ingest") == "on"
		if s.O.Files != nil {
			saved = s.O.Files(c, r)
		}
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	saved()
	logx.Infof("settings: files updated")
	shell.WriteInlineFlash(w, "ok", "Saved.")
}

func (s *Library[C]) SettingsInterfacePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	if err := s.WithConfig(func(c *C) error {
		sec := s.O.Sections(c)
		if n, err := strconv.Atoi(r.FormValue("page_size")); err == nil && n > 0 {
			sec.UI.PageSize = min(n, gallery.MaxPageSize)
		}
		if fit := r.FormValue("thumbnail_fit"); fit == "square" || fit == "natural" {
			sec.UI.ThumbnailFit = fit
		}
		sec.UI.HideAliasSuggestions = r.FormValue("hide_alias_suggestions") == "on"
		sec.UI.SkipConfirmRemoveTags = r.FormValue("skip_confirm_remove_tags") == "on"
		sec.UI.SkipConfirmDeleteImage = r.FormValue("skip_confirm_delete_image") == "on"
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: interface updated")
	trigger, _ := json.Marshal(map[string]string{"confirm-muted": s.confirmMuted()})
	w.Header().Set("HX-Trigger", string(trigger))
	shell.WriteInlineFlash(w, "ok", "Saved.")
}

// confirmMuted names what the pages do not ask before, as data-confirm-mute
// words it.
func (s *Library[C]) confirmMuted() string {
	var muted []string
	ui := s.conf().UI
	if ui.SkipConfirmRemoveTags {
		muted = append(muted, "removing tags, aliases or implications")
	}
	if ui.SkipConfirmDeleteImage {
		muted = append(muted, "deleting an image")
	}
	return strings.Join(muted, "|")
}

func (s *Library[C]) SkipConfirmRemoveTagsPost(w http.ResponseWriter, r *http.Request) {
	if err := s.WithConfig(func(c *C) error {
		s.O.Sections(c).UI.SkipConfirmRemoveTags = true
		return nil
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	logx.Infof("settings: no question before removing tags")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Library[C]) SettingsIgnorePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	ignore, err := gallery.NormalizeIgnore(strings.Split(r.FormValue("ignore"), "\n"))
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error()+".")
		return
	}
	uploadFolder := s.conf().Gallery.DefaultUploadFolder
	if tmpl, err := files.ParseNameTemplate(uploadFolder, files.ScopeUploadFolder); err == nil && !tmpl.HasTokens() {
		if _, err := s.Set.Draw(ignore)[s.ActiveGallery()].ResolveSubdir(uploadFolder); err != nil {
			shell.WriteInlineFlash(w, "err", "Received files go to a folder this list leaves out: "+err.Error()+".")
			return
		}
	}
	var changed bool
	if err := s.WithConfig(func(c *C) error {
		g := s.O.Sections(c).Gallery
		changed = !slices.Equal(g.Ignore, ignore)
		g.Ignore = ignore
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	msg := "Saved."
	if changed {
		s.Set.Redraw()
		if n := s.Set.LeftOutBy(ignore); n > 0 {
			msg = fmt.Sprintf("Saved. The next sync leaves out %d indexed %s. Their tags are kept.",
				n, webui.Plural(n, "image", "images"))
		}
	}
	logx.Infof("settings: ignore list updated")
	shell.WriteInlineFlash(w, "ok", msg)
	s.RenderTemplate(w, "partials/ignore_list.html", map[string]any{"Ignore": ignore, "OOB": true})
}
