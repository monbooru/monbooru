package web

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/galleryio"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
)

func (s *Server) switchGallery(name string) error { return s.set.Switch(name) }

func (s *Server) setDefault(name string) error {
	s.set.Lock()
	if s.set.Get(name) == nil {
		s.set.Unlock()
		return fmt.Errorf("unknown gallery %q", name)
	}
	if s.defaultGallery() == name {
		s.set.Unlock()
		return nil
	}
	err := s.WithConfig(func(c *config.Config) error {
		c.DefaultGallery = name
		return nil
	})
	s.set.Unlock()
	if err != nil {
		return fmt.Errorf("persist default gallery: %w", err)
	}
	logx.Infof("gallery: default set to %q", name)
	return nil
}

func (s *Server) addGallery(name, galleryPath string) error {
	name, galleryPath = strings.TrimSpace(name), strings.TrimSpace(galleryPath)
	if err := s.set.Add(name, galleryPath); err != nil {
		return err
	}
	logx.Infof("gallery: added %q (path=%q)", name, galleryPath)
	return nil
}

func (s *Server) removeGallery(name string, removeFolder bool) ([]string, error) {
	kept, err := s.set.Remove(name, removeFolder)
	if err != nil {
		return nil, err
	}
	logx.Infof("gallery: removed %q (folder removed=%t)", name, removeFolder)
	return kept, nil
}

func (s *Server) renameGallery(oldName, newName string) error {
	if err := s.set.Rename(strings.TrimSpace(oldName), strings.TrimSpace(newName)); err != nil {
		return err
	}
	for _, p := range s.plugins() {
		if len(p.Settings) > 0 {
			go s.sendSettings(p.Name)
		}
	}
	return nil
}

func renameGalleryInConfig(cfg *config.Config, oldName, newName, newDB, newThumbs string) {
	if g := cfg.FindGallery(oldName); g != nil {
		g.Name, g.DBPath, g.ThumbnailsPath = newName, newDB, newThumbs
		// The Danbooru address is bound to the name: after two renames an
		// old one would open the gallery that took the name.
		g.Booru = false
	}
	if cfg.DefaultGallery == oldName {
		cfg.DefaultGallery = newName
	}
	cfg.RenameGalleryRefs(oldName, newName)
}

func (s *Server) repointGallery(name, galleryPath string) error {
	galleryPath = strings.TrimSpace(galleryPath)
	changed, err := s.set.Repoint(name, galleryPath)
	if err != nil || !changed {
		return err
	}
	logx.Infof("gallery: %q now points at %q", name, filepath.Clean(galleryPath))
	return nil
}

func (s *Server) galleryList() []gallery.GalleryEntry {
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
func (s *Server) galleryRowsWithSnapshot(activeName string, activeImages, activeTags int) []galleryRow {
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

func (s *Server) gallerySwitchHandler(w http.ResponseWriter, r *http.Request) {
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

func (s *Server) settingsGalleriesPost(w http.ResponseWriter, r *http.Request) {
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

func (s *Server) settingsGalleryRenamePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	oldName := r.PathValue("name")
	newName := strings.TrimSpace(r.FormValue("new_name"))
	g := s.cfgSnapshot().FindGallery(oldName)
	shared := g != nil && g.Booru && oldName != newName
	if err := s.renameGallery(oldName, newName); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	notes := ""
	if oldName != newName {
		if err := s.ml.GalleryRenamed(r.Context(), oldName, newName); err != nil {
			logx.Warnf("gallery: telling monloader about the rename of %q: %v", oldName, err)
			notes = fmt.Sprintf(" monloader could not be told, so its default gallery and site targets still name %s.", oldName)
		}
	}
	if shared {
		notes += " Its Danbooru compatible address is off now: turn it on again in Authentication and give the apps the new one."
	}
	if notes != "" {
		shell.WriteInlineFlash(w, "warn", fmt.Sprintf("Renamed %s to %s.", oldName, newName)+notes)
		return
	}
	shell.SetFlashHeader(w, fmt.Sprintf("Renamed %s to %s.", oldName, newName), "ok", nil)
	w.Header().Set("HX-Refresh", "true")
}

func (s *Server) settingsGalleryDeletePost(w http.ResponseWriter, r *http.Request) {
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

func (s *Server) settingsGalleryDefaultPost(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.setDefault(name); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	shell.SetSettingsChanged(w, "", "galleries")
	shell.WriteInlineFlash(w, "ok", name+" is the default gallery.")
}

type setHost struct{ s *Server }

func (h setHost) Layout() gallery.Layout {
	s := h.s
	c := s.cfgSnapshot()
	return gallery.Layout{
		Galleries:   c.Entries(),
		DataPath:    c.Paths.DataPath,
		ModelPath:   c.Paths.ModelPath,
		ThemesDir:   s.ThemesDir(),
		PluginsDir:  s.pluginsDir(),
		ImportDir:   s.importDir(),
		Ignore:      slices.Clone(c.Gallery.Ignore),
		DerivePaths: c.Paths.DerivePaths,
	}
}

func (h setHost) Background(name string) gallery.Background { return h.s.background(name) }

func (h setHost) DefaultGallery() string { return h.s.defaultGallery() }

func (h setHost) Added(g gallery.GalleryEntry) error {
	return h.s.WithConfig(func(cfg *config.Config) error {
		cfg.Galleries = append(cfg.Galleries, config.Gallery{GalleryEntry: g})
		return nil
	})
}

func (h setHost) Removed(name string) error {
	return h.s.WithConfig(func(cfg *config.Config) error {
		cfg.Galleries = slices.DeleteFunc(cfg.Galleries, func(g config.Gallery) bool { return g.Name == name })
		cfg.DropGalleryRefs(name)
		return nil
	})
}

func (h setHost) Repointed(name, galleryPath string) error {
	return h.s.WithConfig(func(cfg *config.Config) error {
		if g := cfg.FindGallery(name); g != nil {
			g.GalleryPath = galleryPath
		}
		return nil
	})
}

func (h setHost) Renamed(oldName, newName, dbPath, thumbnailsPath string) error {
	return h.s.WithConfig(func(cfg *config.Config) error {
		renameGalleryInConfig(cfg, oldName, newName, dbPath, thumbnailsPath)
		return nil
	})
}
