package web

import (
	"net/http"
	"net/url"
)

const PluginMountPrefix = "/plugins/"

func pluginMountBase(name string) string { return PluginMountPrefix + name }

// Pages sit one prefix deep: the plugin base header lets them build their
// own links, since a root-relative one would land on the app's routes.
func (s *Library[C]) PluginMount(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Service-Worker") != "" {
		http.Error(w, "a plugin's page cannot register a service worker", http.StatusForbidden)
		return
	}
	name := r.PathValue("name")
	p, ok := s.Plugin(name)
	base := s.PluginBase(p)
	if !ok {
		s.RenderNotFound(w, r)
		return
	}
	if p.PeerToken == "" || base == "" {
		http.Error(w, "plugin "+name+" is not available", http.StatusServiceUnavailable)
		return
	}
	target, err := url.Parse(base)
	if err != nil {
		s.RenderNotFound(w, r)
		return
	}
	s.Peers.MountProxy(r, name, target, base, p.PeerToken, pluginMountBase(name)).ServeHTTP(w, s.ForViewer(r))
}
