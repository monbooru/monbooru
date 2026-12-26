package web

import (
	"github.com/monbooru/monbooru/internal/plugins"
)

func (s *Server) pluginsDir() string { return s.ConfigSubdir("plugins") }

func (s *Server) effectivePlugins() []plugins.Effective {
	return plugins.EffectiveList(s.plugins(), s.pluginsDir())
}

func (s *Server) effective(name string) (plugins.Effective, bool) {
	return plugins.FindEffective(s.effectivePlugins(), name)
}
