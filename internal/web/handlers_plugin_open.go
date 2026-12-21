package web

import (
	"net/http"
	"net/url"
)

const pluginMountPrefix = "/plugins/"

func pluginMountBase(name string) string { return pluginMountPrefix + name }

// Pages sit one prefix deep: X-Monbooru-Plugin-Base lets them build their
// own links, since a root-relative one would land on monbooru's routes.
func (s *Server) pluginMount(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Service-Worker") != "" {
		http.Error(w, "a plugin's page cannot register a service worker", http.StatusForbidden)
		return
	}
	name := r.PathValue("name")
	p, ok := s.plugin(name)
	base := s.pluginBase(p)
	if !ok {
		s.renderNotFound(w, r)
		return
	}
	if p.PeerToken == "" || base == "" {
		http.Error(w, "plugin "+name+" is not available", http.StatusServiceUnavailable)
		return
	}
	target, err := url.Parse(base)
	if err != nil {
		s.renderNotFound(w, r)
		return
	}
	s.peers.MountProxy(r, name, target, base, p.PeerToken, pluginMountBase(name)).ServeHTTP(w, forViewer(r))
}
