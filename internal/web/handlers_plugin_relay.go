package web

import (
	"cmp"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// A 204 with a flash, not an error status: the click swaps nothing, and
// htmx would discard an error body unseen.
func relayRefused(w http.ResponseWriter, msg string) {
	setFlashHeader(w, msg, "err", nil)
	w.WriteHeader(http.StatusNoContent)
}

type relayPlan struct {
	name, target, token string
	request             plugins.RelayRequest
	narrowed            string
}

func (s *Server) pluginRelay(w http.ResponseWriter, r *http.Request) {
	plan, ok := s.planRelay(w, r)
	if !ok {
		return
	}
	name := plan.name
	answer, err := plugins.CallRelay(r.Context(), name, plan.target, plan.token, plan.request)
	if r.Context().Err() == nil {
		s.peers.Note(name, "relay "+plan.request.Button, err)
	}
	switch {
	case err != nil && r.Context().Err() != nil:
		return
	case peer.IsStatusError(err):
		logx.Warnf("plugin relay %s: %v", name, err)
		relayRefused(w, err.Error())
		return
	case err != nil:
		s.peers.MarkDown(name)
		logx.Warnf("plugin relay %s: %v", name, err)
		relayRefused(w, "plugin "+name+" did not answer")
		return
	}
	message := truncateRunes(answer.Message, plugins.MessageMax)
	if !answer.OK {
		relayRefused(w, cmp.Or(message, "plugin "+name+" refused the request")+plan.narrowed)
		return
	}
	setFlashHeader(w, message+plan.narrowed, "ok", nil)
	if answer.Refresh {
		w.Header().Set("HX-Refresh", "true")
	}
	w.WriteHeader(http.StatusNoContent)
}

// The route is gallery-free so the peer call never runs under the set's
// lock; the plan holds it so the stale check, the narrowing and the
// payload's gallery all read one gallery.
func (s *Server) planRelay(w http.ResponseWriter, r *http.Request) (*relayPlan, bool) {
	s.set.RLock()
	defer s.set.RUnlock()
	galleryName := s.activeGallery()
	if !parseFormOK(w, r) || pageGalleryStale(w, r, galleryName) {
		return nil, false
	}
	name := r.FormValue("plugin")
	p, ok := s.plugin(name)
	if why, shown := s.peers.Standing(s.cfgSnapshot(), p); !ok || !shown || why != "" {
		relayRefused(w, "plugin "+name+" is "+cmp.Or(why, "not available"))
		return nil, false
	}
	button, ok := pluginButton(p, r.FormValue("button"))
	if !ok {
		relayRefused(w, "unknown plugin button")
		return nil, false
	}
	ids := parseIDList(r.Form["ids"])
	if len(ids) == 0 {
		relayRefused(w, "no images selected")
		return nil, false
	}
	scoped := s.scopeForButton(button, ids)
	if len(scoped) == 0 {
		relayRefused(w, "nothing selected that "+name+" handles")
		return nil, false
	}
	// The peer never hears of the rows its media excluded, so its message
	// cannot account for them.
	var narrowed string
	if n := len(ids) - len(scoped); n > 0 {
		narrowed = fmt.Sprintf(" (%d of %d sent; %d not handled by %s)", len(scoped), len(ids), n, name)
	}
	base := s.pluginBase(p)
	if base == "" || p.PeerToken == "" {
		relayRefused(w, "plugin "+name+" has no address to call")
		return nil, false
	}
	plan := &relayPlan{name: name, target: base + button.Path, token: p.PeerToken, narrowed: narrowed, request: plugins.RelayRequest{
		Payload:  plugins.PayloadVersion,
		Monbooru: Version,
		Gallery:  galleryName,
		Slot:     button.Slot,
		Button:   button.Label,
		ImageIDs: scoped,
	}}
	if p.Contract >= 2 {
		plan.request.Scope = &plugins.RelayScope{ImageIDs: scoped}
		plan.target = base + plugin.Substitute(button.Path, s.relayValues(r, galleryName, button.Path, scoped))
	}
	return plan, true
}

// pluginButton is the relay button key names: an index in what a contract 1
// plugin offered, a slot id in a contract 2 manifest.
func pluginButton(p config.PluginConfig, key string) (config.PluginButton, bool) {
	if m, ok := p.Approved(); ok {
		s, ok := m.Slot(key)
		return config.PluginButton{Slot: s.Slot, Label: s.Label, Mode: s.Mode, Path: s.Path, Media: s.Media}, ok && s.Mode == plugin.ModeRelay
	}
	idx, err := strconv.Atoi(key)
	if err != nil || idx < 0 || idx >= len(p.Buttons) {
		return config.PluginButton{}, false
	}
	return p.Buttons[idx], p.Buttons[idx].Mode == config.ModeRelay
}

func (s *Server) relayValues(r *http.Request, galleryName, path string, ids []int64) map[string]string {
	values := map[string]string{plugin.VarGallery: galleryName, plugin.VarBackURL: r.Header.Get("HX-Current-URL")}
	if d := s.db(); d != nil && len(ids) == 1 {
		values[plugin.VarImageID] = strconv.FormatInt(ids[0], 10)
		if strings.Contains(path, plugin.VarSHA256) {
			values[plugin.VarSHA256], _, _ = gallery.ImageSHAAndType(d.Read, ids[0])
		}
	}
	return values
}

func (s *Server) scopeForButton(b config.PluginButton, ids []int64) []int64 {
	d := s.db()
	if d == nil || b.Media == "" {
		return ids
	}
	return plugins.Fitting(ids, b.AppliesTo, func(ids []int64) (map[int64]string, error) { return gallery.FileTypes(d, ids) })
}

// Byte length bounds rune count, so a short string skips the conversion.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
