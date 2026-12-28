package web

import (
	"net/http"
	"slices"
	"strconv"

	coreapi "github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monwire/plugin"
)

type PluginSlotView []plugins.SlotPeer

// OpensPages is a view with a button that opens a page, or a box that may
// hold one.
func (v PluginSlotView) OpensPages() bool {
	return slices.ContainsFunc(v, func(p plugins.SlotPeer) bool {
		return len(p.Panels) > 0 || slices.ContainsFunc(p.Buttons, func(b plugins.SlotButton) bool { return b.Mode == plugin.ModeOpen })
	})
}

// WithoutBox are the plugins with no box of their own to hold their buttons.
func (v PluginSlotView) WithoutBox() PluginSlotView {
	return slices.DeleteFunc(slices.Clone(v), func(p plugins.SlotPeer) bool { return len(p.Panels) > 0 || len(p.Buttons) == 0 })
}

func (s *Library[C]) PluginSlots(r *http.Request, at plugins.Place, slots ...string) PluginSlotView {
	values := map[string]string{plugin.VarGallery: s.ActiveGallery(), plugin.VarBackURL: s.pageURL(r)}
	for k, v := range at.Values {
		values[k] = v
	}
	at.Values = values
	return s.Peers.Slots(s.conf().Plugins, at, pluginMountBase, slots...)
}

func ImagePlace(id int64, sha, fileType string) plugins.Place {
	return plugins.Place{FileType: fileType, Values: map[string]string{plugin.VarImageID: strconv.FormatInt(id, 10), plugin.VarSHA256: sha}}
}

func (s *Library[C]) pageURL(r *http.Request) string { return s.BrowserOrigin(r) + r.URL.RequestURI() }

// The host is the one the browser reached: base_url defaults to
// localhost, which sends a LAN browser nowhere.
func (s *Library[C]) BrowserOrigin(r *http.Request) string {
	return coreapi.ReachedOrigin(s.sharedConf().Server.BaseURL, r)
}
