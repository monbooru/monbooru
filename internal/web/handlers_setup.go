package web

import (
	"net/http"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
)

type setupData struct {
	shell.Setup
	GalleryPath string
}

// The gallery goes first, the one input that can fail.
func (s *Server) firstRun() shell.FirstRun[config.Config] {
	return shell.FirstRun[config.Config]{
		New: func(c *config.Config) shell.SetupForm {
			d := &setupData{}
			if g := c.FindGallery(c.DefaultGallery); g != nil {
				d.GalleryPath = g.GalleryPath
			}
			return d
		},
		Read: func(r *http.Request) shell.SetupForm {
			return &setupData{GalleryPath: strings.TrimSpace(r.FormValue("gallery_path"))}
		},
		Draw: func(_ *http.Request, f shell.SetupForm) {
			f.(*setupData).Mascot = s.Themes.Mascots(s.Themes.Active())["hello"]
		},
		Before: func(f shell.SetupForm) string {
			if err := s.repointGallery(s.defaultGallery(), f.(*setupData).GalleryPath); err != nil {
				return err.Error()
			}
			return ""
		},
		Done: func(*http.Request, shell.SetupForm) string {
			if cx := s.get(s.defaultGallery()); cx != nil && !cx.Degraded {
				if err := s.jobs.Start(jobs.JobTypeSync, cx.Name); err != nil {
					logx.Warnf("setup: could not sync %s: %v", cx.Name, err)
				} else {
					s.goSync(cx)
				}
			}
			return ""
		},
	}
}
