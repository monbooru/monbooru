package web

import "github.com/monbooru/monbooru/internal/core/plugins"

func (s *Library[C]) PluginsDir() string { return s.ConfigSubdir("plugins") }

func (s *Library[C]) EffectivePlugins() []plugins.Effective {
	return plugins.EffectiveList(s.Plugins(), s.PluginsDir())
}

func (s *Library[C]) Effective(name string) (plugins.Effective, bool) {
	return plugins.FindEffective(s.EffectivePlugins(), name)
}
