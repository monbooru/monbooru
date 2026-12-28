package web

import (
	"net/http"
	"path/filepath"

	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/tagger"
)

// A kind, never a path, so no operator string reaches the launcher.
var openFolderKinds = []string{"config", "data", "gallery", "logs", "models"}

// A tagger name passes the allowlist, so it cannot leave the models folder.
func modelFolder(r *http.Request, kind, dir string) (string, error) {
	name := r.FormValue("name")
	if kind != "models" || name == "" {
		return dir, nil
	}
	if err := tagger.ValidateTaggerName(name); err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// The gallery is not ours to create: an empty one would be a second library.
func (s *Server) desktopFolder(kind string) (string, bool) {
	s.cfgMu.RLock()
	dataPath := s.cfg.Paths.DataPath
	modelPath := s.cfg.Paths.ModelPath
	s.cfgMu.RUnlock()
	switch kind {
	case "config":
		return filepath.Dir(s.ConfigPath), true
	case "data":
		return dataPath, true
	case "logs":
		return s.LogDir, true
	case "models":
		return modelPath, true
	case "gallery":
		if cx := s.Active(); cx != nil {
			return cx.GalleryPath, false
		}
	}
	return "", false
}

func (s *Server) desktopJobWarning() string {
	st := s.Jobs.Get()
	if st == nil || !st.Running {
		return ""
	}
	return web.RunningJobName(st.JobType) + " is running and will not resume."
}
