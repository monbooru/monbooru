package web

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/galleryio"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
)

func (s *Library[C]) SwitchGallery(name string) error { return s.Set.Switch(name) }

func (s *Library[C]) SetDefault(name string) error {
	s.Set.Lock()
	if s.Set.Get(name) == nil {
		s.Set.Unlock()
		return fmt.Errorf("unknown gallery %q", name)
	}
	if s.DefaultGallery() == name {
		s.Set.Unlock()
		return nil
	}
	err := s.WithConfig(func(c *C) error {
		*s.O.Sections(c).DefaultGallery = name
		return nil
	})
	s.Set.Unlock()
	if err != nil {
		return fmt.Errorf("persist default gallery: %w", err)
	}
	logx.Infof("gallery: default set to %q", name)
	return nil
}

func (s *Library[C]) AddGallery(name, galleryPath string) error {
	name, galleryPath = strings.TrimSpace(name), strings.TrimSpace(galleryPath)
	if err := s.Set.Add(name, galleryPath); err != nil {
		return err
	}
	logx.Infof("gallery: added %q (path=%q)", name, galleryPath)
	return nil
}

func (s *Library[C]) RemoveGallery(name string, removeFolder bool) ([]string, error) {
	kept, err := s.Set.Remove(name, removeFolder)
	if err != nil {
		return nil, err
	}
	logx.Infof("gallery: removed %q (folder removed=%t)", name, removeFolder)
	return kept, nil
}

func (s *Library[C]) RenameGallery(oldName, newName string) error {
	if err := s.Set.Rename(strings.TrimSpace(oldName), strings.TrimSpace(newName)); err != nil {
		return err
	}
	s.resendPluginSettings()
	return nil
}

func (s *Library[C]) RepointGallery(name, galleryPath string) error {
	galleryPath = strings.TrimSpace(galleryPath)
	changed, err := s.Set.Repoint(name, galleryPath)
	if err != nil || !changed {
		return err
	}
	logx.Infof("gallery: %q now points at %q", name, filepath.Clean(galleryPath))
	return nil
}

func (s *Library[C]) GalleryList() []gallery.GalleryEntry {
	out := s.Galleries()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type GalleryRow struct {
	gallery.GalleryEntry
	Images    int
	Tags      int
	LeavesOut []string
}

// The active row takes the caller's counts, which the footer shows: a
// second cache read could straddle an invalidation and disagree.
func (s *Library[C]) GalleryRowsWithSnapshot(activeName string, activeImages, activeTags int) []GalleryRow {
	galleries := s.GalleryList()
	out := make([]GalleryRow, len(galleries))
	for i, g := range galleries {
		out[i].GalleryEntry = g
		cx := s.Get(g.Name)
		if cx != nil {
			for _, e := range cx.Boundary().Fenced() {
				out[i].LeavesOut = append(out[i].LeavesOut, e.Rel+" ("+e.OwnerName()+")")
			}
		}
		if g.Name == activeName {
			out[i].Images = activeImages
			out[i].Tags = activeTags
			continue
		}
		if cx == nil || cx.DB == nil {
			continue
		}
		if n, ok := cx.VisibleCount(); ok {
			out[i].Images = n
		}
		if n, ok := cx.TagCount(); ok {
			out[i].Tags = n
		}
	}
	return out
}

func (s *Library[C]) GallerySwitchHandler(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if err := s.SwitchGallery(name); err != nil {
		shell.ExternalErr(w, r, err.Error(), http.StatusBadRequest)
		return
	}
	if shell.IsHTMXRequest(r) {
		// Home, not a refresh: the ids in the current URL mean other rows
		// in the new gallery.
		w.Header().Set("HX-Redirect", "/")
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Library[C]) SettingsGalleriesPost(w http.ResponseWriter, r *http.Request) {
	mr, err := r.MultipartReader()
	if err != nil {
		shell.WriteInlineFlash(w, "err", "bad form data: "+err.Error())
		return
	}
	fields, filePart, err := readFieldsToFile(mr)
	if err != nil {
		shell.WriteInlineFlash(w, "err", "bad form data: "+err.Error())
		return
	}
	if filePart != nil {
		defer func() { _ = filePart.Close() }()
	}
	name := fields["name"]
	req := ImportRequest{Name: name, size: r.ContentLength}
	filename := ""
	if filePart != nil {
		file := bufio.NewReader(filePart)
		if _, err := file.Peek(1); err != io.EOF {
			req.Upload, filename = file, filePart.FileName()
		}
	} else if filename = fields["server_file"]; filename != "" {
		var ok bool
		if req.path, req.size, ok = s.importFilePath(filename); !ok {
			shell.WriteInlineFlash(w, "err", filename+noServerFile)
			return
		}
	}
	if filename != "" {
		req.Format = galleryio.FormatFromExt(filename)
		if req.Format == "" {
			shell.WriteInlineFlash(w, "err", "Import file must be .db, .json, or .zip.")
			return
		}
		if req.Format == "zip" {
			galleryPath := strings.TrimSpace(fields["gallery_path"])
			if entries, err := os.ReadDir(galleryPath); err == nil && len(entries) > 0 {
				shell.WriteInlineFlash(w, "err", galleryPath+" is not empty: an imported .zip replaces what a gallery folder holds, so it needs an empty folder. Add the gallery without the file, then use its Import, which asks you to confirm.")
				return
			}
		}
	}
	if err := s.AddGallery(name, fields["gallery_path"]); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}

	nesting := s.Set.NestingNote(name)
	if filename == "" {
		if switchErr := s.SwitchGallery(name); switchErr != nil {
			logx.Infof("gallery %q: post-add switch skipped: %v", name, switchErr)
		}
		s.QueueGlobalPull(name)
		shell.WriteInlineFlash(w, "ok", "Gallery "+name+" added and now active."+nesting)
		return
	}
	req.added = "Gallery " + name + " added and imported." + nesting
	done, err := s.StartImport(req)
	if err != nil {
		s.QueueGlobalPull(name)
		shell.WriteInlineFlash(w, "err", createdOnly+err.Error())
		return
	}
	s.answerImport(w, name, done)
}

func (s *Library[C]) SettingsGalleryRenamePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	oldName := r.PathValue("name")
	newName := strings.TrimSpace(r.FormValue("new_name"))
	var renamed func(context.Context) string
	if oldName != newName && s.O.GalleryRenaming != nil {
		renamed = s.O.GalleryRenaming(oldName, newName)
	}
	if err := s.RenameGallery(oldName, newName); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	notes := ""
	if renamed != nil {
		notes = renamed(r.Context())
	}
	if notes != "" {
		shell.WriteInlineFlash(w, "warn", fmt.Sprintf("Renamed %s to %s.", oldName, newName)+notes)
		return
	}
	shell.SetFlashHeader(w, fmt.Sprintf("Renamed %s to %s.", oldName, newName), "ok", nil)
	w.Header().Set("HX-Refresh", "true")
}

// refuseConfirmName answers a dialog whose box did not get the gallery's name.
func refuseConfirmName(w http.ResponseWriter, name string) {
	shell.WriteInlineFlash(w, "err", "That is not the gallery's name: "+name)
}

func (s *Library[C]) SettingsGalleryDeletePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	confirm := strings.TrimSpace(r.FormValue("confirm_name"))
	if confirm != name {
		refuseConfirmName(w, name)
		return
	}
	removeFolder := r.FormValue("remove_folder") == "on"
	kept, err := s.RemoveGallery(name, removeFolder)
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	if len(kept) > 0 {
		shell.WriteInlineFlash(w, "ok", fmt.Sprintf("Deleted %s. Kept what it leaves out: %s.", name, gallery.KeptList(kept)))
		return
	}
	shell.SetFlashHeader(w, "Deleted "+name+".", "ok", nil)
	w.Header().Set("HX-Refresh", "true")
}

func (s *Library[C]) SettingsGalleryDefaultPost(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.SetDefault(name); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	shell.SetSettingsChanged(w, "", "galleries")
	shell.WriteInlineFlash(w, "ok", name+" is the default gallery.")
}
