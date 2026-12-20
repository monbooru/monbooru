package web

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

type pluginSlotView []plugins.SlotPeer

// OpensPages is a view with a button that opens a page, or a box that may
// hold one.
func (v pluginSlotView) OpensPages() bool {
	return slices.ContainsFunc(v, func(p plugins.SlotPeer) bool {
		return len(p.Panels) > 0 || slices.ContainsFunc(p.Buttons, func(b plugins.SlotButton) bool { return b.Mode == config.ModeOpen })
	})
}

// WithoutBox are the plugins with no box of their own to hold their buttons.
func (v pluginSlotView) WithoutBox() pluginSlotView {
	return slices.DeleteFunc(slices.Clone(v), func(p plugins.SlotPeer) bool { return len(p.Panels) > 0 || len(p.Buttons) == 0 })
}

// pluginSlots are the plugins with something to show on this page.
func (s *Server) pluginSlots(r *http.Request, at plugins.Place, slots ...string) pluginSlotView {
	values := map[string]string{plugin.VarGallery: s.activeGallery(), plugin.VarBackURL: s.pageURL(r)}
	for k, v := range at.Values {
		values[k] = v
	}
	at.Values = values
	return s.peers.Slots(s.cfgSnapshot(), at, pluginMountBase, slots...)
}

func imagePlace(id int64, sha, fileType string) plugins.Place {
	return plugins.Place{FileType: fileType, Values: map[string]string{plugin.VarImageID: strconv.FormatInt(id, 10), plugin.VarSHA256: sha}}
}

func (s *Server) pageURL(r *http.Request) string { return s.browserOrigin(r) + r.URL.RequestURI() }

// The host is the one the browser reached: base_url defaults to
// localhost, which sends a LAN browser nowhere.
func (s *Server) browserOrigin(r *http.Request) string {
	s.cfgMu.RLock()
	configured := s.cfg.Server.BaseURL
	s.cfgMu.RUnlock()
	return api.ReachedOrigin(configured, r)
}
