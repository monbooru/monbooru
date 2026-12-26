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

func (s *Library[C]) switchGallery(name string) error { return s.set.Switch(name) }

func (s *Library[C]) setDefault(name string) error {
	s.set.Lock()
	if s.set.Get(name) == nil {
		s.set.Unlock()
		return fmt.Errorf("unknown gallery %q", name)
	}
	if s.defaultGallery() == name {
		s.set.Unlock()
		return nil
	}
	err := s.WithConfig(func(c *C) error {
		*s.o.Sections(c).DefaultGallery = name
		return nil
	})
	s.set.Unlock()
	if err != nil {
		return fmt.Errorf("persist default gallery: %w", err)
	}
	logx.Infof("gallery: default set to %q", name)
	return nil
}

func (s *Library[C]) addGallery(name, galleryPath string) error {
	name, galleryPath = strings.TrimSpace(name), strings.TrimSpace(galleryPath)
	if err := s.set.Add(name, galleryPath); err != nil {
		return err
	}
	logx.Infof("gallery: added %q (path=%q)", name, galleryPath)
	return nil
}

func (s *Library[C]) removeGallery(name string, removeFolder bool) ([]string, error) {
	kept, err := s.set.Remove(name, removeFolder)
	if err != nil {
		return nil, err
	}
	logx.Infof("gallery: removed %q (folder removed=%t)", name, removeFolder)
	return kept, nil
}

func (s *Library[C]) renameGallery(oldName, newName string) error {
	if err := s.set.Rename(strings.TrimSpace(oldName), strings.TrimSpace(newName)); err != nil {
		return err
	}
	s.o.Plugins.Resend()
	return nil
}

func (s *Library[C]) repointGallery(name, galleryPath string) error {
	galleryPath = strings.TrimSpace(galleryPath)
	changed, err := s.set.Repoint(name, galleryPath)
	if err != nil || !changed {
		return err
	}
	logx.Infof("gallery: %q now points at %q", name, filepath.Clean(galleryPath))
	return nil
}

func (s *Library[C]) galleryList() []gallery.GalleryEntry {
	out := s.galleries()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type galleryRow struct {
	gallery.GalleryEntry
	Images    int
	Tags      int
	LeavesOut []string
}

// The active row takes the caller's counts, which the footer shows: a
// second cache read could straddle an invalidation and disagree.
func (s *Library[C]) galleryRowsWithSnapshot(activeName string, activeImages, activeTags int) []galleryRow {
	galleries := s.galleryList()
	out := make([]galleryRow, len(galleries))
	for i, g := range galleries {
		out[i].GalleryEntry = g
		cx := s.get(g.Name)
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

func (s *Library[C]) gallerySwitchHandler(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if err := s.switchGallery(name); err != nil {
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

func (s *Library[C]) settingsGalleriesPost(w http.ResponseWriter, r *http.Request) {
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
	req := importRequest{name: name, size: r.ContentLength}
	filename := ""
	if filePart != nil {
		file := bufio.NewReader(filePart)
		if _, err := file.Peek(1); err != io.EOF {
			req.upload, filename = file, filePart.FileName()
		}
	} else if filename = fields["server_file"]; filename != "" {
		var ok bool
		if req.path, req.size, ok = s.importFilePath(filename); !ok {
			shell.WriteInlineFlash(w, "err", filename+noServerFile)
			return
		}
	}
	if filename != "" {
		req.format = galleryio.FormatFromExt(filename)
		if req.format == "" {
			shell.WriteInlineFlash(w, "err", "Import file must be .db, .json, or .zip.")
			return
		}
		if req.format == "zip" {
			galleryPath := strings.TrimSpace(fields["gallery_path"])
			if entries, err := os.ReadDir(galleryPath); err == nil && len(entries) > 0 {
				shell.WriteInlineFlash(w, "err", galleryPath+" is not empty: an imported .zip replaces what a gallery folder holds, so it needs an empty folder. Add the gallery without the file, then use its Import, which asks you to confirm.")
				return
			}
		}
	}
	if err := s.addGallery(name, fields["gallery_path"]); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}

	nesting := s.set.NestingNote(name)
	if filename == "" {
		if switchErr := s.switchGallery(name); switchErr != nil {
			logx.Infof("gallery %q: post-add switch skipped: %v", name, switchErr)
		}
		s.queueGlobalPull(name)
		shell.WriteInlineFlash(w, "ok", "Gallery "+name+" added and now active."+nesting)
		return
	}
	req.added = "Gallery " + name + " added and imported." + nesting
	done, err := s.startImport(req)
	if err != nil {
		s.queueGlobalPull(name)
		shell.WriteInlineFlash(w, "err", createdOnly+err.Error())
		return
	}
	s.answerImport(w, name, done)
}

func (s *Library[C]) settingsGalleryRenamePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	oldName := r.PathValue("name")
	newName := strings.TrimSpace(r.FormValue("new_name"))
	var renamed func(context.Context) string
	if oldName != newName && s.o.GalleryRenaming != nil {
		renamed = s.o.GalleryRenaming(oldName, newName)
	}
	if err := s.renameGallery(oldName, newName); err != nil {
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

func (s *Library[C]) settingsGalleryDeletePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	confirm := strings.TrimSpace(r.FormValue("confirm_name"))
	if confirm != name {
		shell.WriteInlineFlash(w, "err", "type-to-confirm name does not match")
		return
	}
	removeFolder := r.FormValue("remove_folder") == "on"
	kept, err := s.removeGallery(name, removeFolder)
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

func (s *Library[C]) settingsGalleryDefaultPost(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.setDefault(name); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	shell.SetSettingsChanged(w, "", "galleries")
	shell.WriteInlineFlash(w, "ok", name+" is the default gallery.")
}
