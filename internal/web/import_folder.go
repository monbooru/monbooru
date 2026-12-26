package web

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/galleryio"
	"github.com/monbooru/moncore/logx"
)

func (s *Library[C]) importDir() string {
	sec := s.conf()
	if sec.Paths.DataPath == "" {
		return ""
	}
	dir, err := filepath.Abs(filepath.Join(sec.Paths.DataPath, "import"))
	if err != nil {
		return ""
	}
	for _, g := range sec.Galleries {
		if files.SameFolder(filepath.Dir(g.DBPath), dir) {
			return ""
		}
	}
	return dir
}

func (s *Library[C]) ensureImportDir() {
	if dir := s.importDir(); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logx.Warnf("import folder: %v", err)
		}
	}
}

type importFile struct {
	Name string
	Size int64
}

func (s *Library[C]) importFiles() (string, []importFile) {
	dir := s.importDir()
	if dir == "" {
		return "", nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		logx.Warnf("import folder: %v", err)
		return "", nil
	}
	var files []importFile
	for _, e := range entries {
		if !e.Type().IsRegular() || galleryio.FormatFromExt(e.Name()) == "" {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, importFile{Name: e.Name(), Size: info.Size()})
		}
	}
	return dir, files
}

func (s *Library[C]) importFilePath(name string) (string, int64, bool) {
	dir, files := s.importFiles()
	for _, f := range files {
		if f.Name == name {
			return filepath.Join(dir, f.Name), f.Size, true
		}
	}
	return "", 0, false
}

func (s *Library[C]) importFilesGet(w http.ResponseWriter, _ *http.Request) {
	dir, files := s.importFiles()
	s.RenderTemplate(w, "partials/import_files.html", map[string]any{"Dir": dir, "Files": files})
}
