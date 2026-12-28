package gallery

import (
	"fmt"
	"path/filepath"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
)

type Layout struct {
	Galleries   []GalleryEntry
	DataPath    string
	ModelPath   string
	ThemesDir   string
	PluginsDir  string
	ImportDir   string
	Ignore      []string
	DerivePaths func(name string) (dbPath, thumbnailsPath string)
}

func (l Layout) galleryOnFolder(folder, skip string) string {
	for _, g := range l.Galleries {
		if g.Name != skip && files.SameFolder(g.GalleryPath, folder) {
			return g.Name
		}
	}
	return ""
}

type ownFolder struct{ path, what string }

func (l Layout) appFolders() []ownFolder {
	app := db.AppName()
	return []ownFolder{
		{l.ModelPath, app + "'s model folder"},
		{l.ThemesDir, app + "'s theme folder"},
		{l.PluginsDir, app + "'s plugin folder"},
		{l.ImportDir, app + "'s import folder"},
	}
}

func holds(outer, inner string) bool {
	return outer != "" && inner != "" && (files.SameFolder(outer, inner) || files.Encloses(outer, inner))
}

// inOwnFolder refuses a gallery folder inside one the app writes to: its
// files would go with that folder's cleanup or rename. names are galleries
// not configured yet, whose data folders count too.
func (l Layout) inOwnFolder(galleryPath string, names ...string) error {
	folders := make([]ownFolder, 0, len(l.Galleries)+len(names))
	for _, g := range l.Galleries {
		folders = append(folders, ownFolder{filepath.Dir(g.DBPath), "the data folder of gallery " + g.Name})
	}
	for _, name := range names {
		db, _ := l.DerivePaths(name)
		folders = append(folders, ownFolder{filepath.Dir(db), "the data folder of gallery " + name})
	}
	if files.SameFolder(galleryPath, l.DataPath) {
		return fmt.Errorf("%s is %s's data folder; pick a folder outside it", galleryPath, db.AppName())
	}
	for _, f := range append(folders, l.appFolders()...) {
		if holds(f.path, galleryPath) {
			return fmt.Errorf("%s is inside %s; pick a folder outside it", galleryPath, f.what)
		}
	}
	return nil
}

func (l Layout) dataFolderHolds(name string) (dir, what string) {
	db, _ := l.DerivePaths(name)
	dir = filepath.Dir(db)
	held := l.appFolders()
	for _, g := range l.Galleries {
		held = append(held, ownFolder{g.GalleryPath, "the folder of gallery " + g.Name})
	}
	for _, h := range held {
		if holds(dir, h.path) {
			return dir, h.what
		}
	}
	return dir, ""
}
