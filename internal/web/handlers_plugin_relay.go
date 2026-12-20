package web

import (
	"cmp"
	"fmt"
	"html"
	"net/http"
	"regexp"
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

func pluginSays(name, text string) string {
	if text = strings.TrimSpace(text); text == "" {
		return ""
	}
	return name + ": " + text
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
	answer, err := plugins.CallRelay(forViewer(r).Context(), name, plan.target, plan.token, plan.request)
	err = s.peers.MaskError(name, err)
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
		if plugins.Refused(err) {
			s.peers.MarkDown(name)
		}
		logx.Warnf("plugin relay %s: %v", name, err)
		relayRefused(w, "plugin "+name+" did not answer")
		return
	}
	said := pluginSays(name, linkedText(answer.Message, plugins.MessageMax)+html.EscapeString(plan.narrowed))
	// The page then redraws the plugin's boxes, the form that was sent too.
	kind, then := "ok", map[string]any{"plugin-relayed": map[string]string{"plugin": name, "handle": r.FormValue("handle")}}
	if !answer.OK {
		kind, then = "err", nil
		if answer.Message == "" {
			said = html.EscapeString("plugin " + name + " refused the request" + plan.narrowed)
		}
		if answer.Level == plugins.LevelWarn {
			kind, said = "warn", `<div class="flash flash-warn">`+said+`</div>`
		}
	}
	setFlashHTML(w, said, kind, then)
	if answer.OK && answer.Refresh {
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
	var form map[string]any
	if handle := r.FormValue("handle"); handle != "" {
		var fields plugin.Settings
		if button, fields, ok = s.panelButton(p, r.FormValue("slot"), handle); !ok {
			http.Error(w, "This box is out of date. Reload the page.", http.StatusBadRequest)
			return nil, false
		}
		if len(fields) > 0 {
			values, err := s.readSettings(r, plugin.Manifest{Settings: fields}, nil)
			if err != nil {
				relayRefused(w, pluginSays(name, err.Error()))
				return nil, false
			}
			form = values
			all := plugins.Values(plugin.Manifest{Settings: fields}, values)
			for _, f := range fields {
				if f.Type == plugin.TypeSecret {
					form[f.Key] = all[f.Key]
				}
			}
		}
	}
	if !ok {
		relayRefused(w, "unknown plugin button")
		return nil, false
	}
	at, scope, err := s.pluginSubject(r, button.Slot)
	if err != nil {
		relayRefused(w, err.Error())
		return nil, false
	}
	// The peer never hears of the rows its media excluded, so its message
	// cannot account for them.
	var narrowed string
	if ids := scope.ImageIDs; button.Media != "" && len(ids) > 0 {
		all := len(ids)
		ids = plugins.Fitting(ids, button.AppliesTo, func(ids []int64) (map[int64]string, error) { return gallery.FileTypes(s.db(), ids) })
		if len(ids) == 0 {
			relayRefused(w, "nothing selected that "+name+" handles")
			return nil, false
		}
		if n := all - len(ids); n > 0 {
			narrowed = fmt.Sprintf(" (%d of %d sent; %d not handled by %s)", len(ids), all, n, name)
		}
		scope.ImageIDs = ids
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
		ImageIDs: append([]int64{}, scope.ImageIDs...),
	}}
	if p.Contract >= 2 {
		plan.request.Scope, plan.request.Form = &scope, form
		plan.target = base + plugin.Substitute(button.Path, at.Values)
	}
	return plan, true
}

// panelButton is the button, or the form with its fields, that a handle in one
// of the plugin's boxes stands for.
func (s *Server) panelButton(p config.PluginConfig, slotID, handle string) (config.PluginButton, plugin.Settings, bool) {
	m, _ := p.Approved()
	slot, ok := m.Slot(slotID)
	a, sealed := s.peers.Unseal(p.Name, slotID, handle)
	if !ok || !sealed {
		return config.PluginButton{}, nil, false
	}
	var fields plugin.Settings
	if len(a.Fields) > 0 {
		var err error
		if fields, err = plugins.ParseFields(a.Fields); err != nil {
			return config.PluginButton{}, nil, false
		}
	}
	return config.PluginButton{Slot: slot.Slot, Label: a.Label, Path: a.Path}, fields, true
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

var webAddress = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"]+`)

// linkedText is a plugin's text as HTML, limit characters of it, each web
// address in it a link. One the limit cuts is none: it would lead elsewhere.
func linkedText(text string, limit int) string {
	shown := truncateRunes(text, limit)
	var b strings.Builder
	at := 0
	for _, m := range webAddress.FindAllStringIndex(shown, -1) {
		if m[1] == len(shown) && len(shown) < len(text) {
			break
		}
		address, after := shown[m[0]:m[1]], ".,;:!?'"
		if !strings.Contains(address, "(") {
			after += ")"
		}
		address = strings.TrimRight(address, after)
		b.WriteString(html.EscapeString(shown[at:m[0]]))
		a := html.EscapeString(address)
		b.WriteString(`<a href="` + a + `" target="_blank" rel="noopener noreferrer">` + a + `</a>`)
		at = m[0] + len(address)
	}
	b.WriteString(html.EscapeString(shown[at:]))
	return b.String()
}
