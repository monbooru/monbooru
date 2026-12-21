package web

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// viewerVariant is a copy a plugin offers in the viewer. Named is one whose
// label another plugin's copy has too: its button names the plugin.
type viewerVariant struct {
	plugins.Declared
	Named bool
}

// viewerVariants are the copies plugins offer in the viewer, by name: the
// first one on is the one u flips.
func (s *Server) viewerVariants() []viewerVariant {
	declared := s.peers.Declared(s.cfgSnapshot(), plugin.SlotViewerVariant)
	slices.SortStableFunc(declared, func(a, b plugins.Declared) int { return strings.Compare(a.Plugin.Name, b.Plugin.Name) })
	var out []viewerVariant
	labels := make([]string, len(declared))
	for i, d := range declared {
		labels[i] = d.Slot.Label
	}
	for i, named := range sharedLabels(labels) {
		out = append(out, viewerVariant{declared[i], named})
	}
	return out
}

// sharedLabels marks each label another one equals, letter case ignored.
func sharedLabels(labels []string) []bool {
	out := make([]bool, len(labels))
	for i, a := range labels {
		for j, b := range labels {
			if i != j && strings.EqualFold(a, b) {
				out[i] = true
			}
		}
	}
	return out
}

type variantPlan struct {
	name, slotID, gallery string
	target, token         string
	image                 int64
}

// planVariant answers the request itself when it returns false.
func (s *Server) planVariant(w http.ResponseWriter, r *http.Request) (variantPlan, bool) {
	s.set.RLock()
	defer s.set.RUnlock()
	active := s.activeGallery()
	if !parseFormOK(w, r) {
		return variantPlan{}, false
	}
	if page := cmp.Or(r.FormValue("gallery"), active); page != active {
		http.Error(w, "another gallery is active", http.StatusConflict)
		return variantPlan{}, false
	}
	p, _ := s.plugin(r.PathValue("name"))
	m, _ := p.Approved()
	slot, ok := m.Slot(r.FormValue("slot"))
	why, shown := s.peers.Standing(s.cfgSnapshot(), p)
	if !ok || !shown || slot.Slot != plugin.SlotViewerVariant {
		http.Error(w, "no such copy", http.StatusNotFound)
		return variantPlan{}, false
	}
	switch {
	case why == plugins.Starting && r.Method == http.MethodGet:
		// Asked again until its hello.
		contract.WriteJSON(w, http.StatusAccepted, map[string]any{"progress": 0})
		return variantPlan{}, false
	case why != "":
		http.Error(w, p.Name+" is "+why, http.StatusServiceUnavailable)
		return variantPlan{}, false
	}
	at, _, err := s.pluginSubject(r, slot.Slot)
	base := s.pluginBase(p)
	if err != nil || base == "" || at.Values[plugin.VarSHA256] == "" || !slot.AppliesTo(models.MediaKind(at.FileType)) {
		w.WriteHeader(http.StatusNoContent)
		return variantPlan{}, false
	}
	image, _ := strconv.ParseInt(at.Values[plugin.VarImageID], 10, 64)
	return variantPlan{name: p.Name, slotID: slot.ID, gallery: active, image: image,
		target: base + plugin.Substitute(slot.Path, at.Values), token: p.PeerToken}, true
}

// pluginVariant passes a plugin's copy of an image on, outside the gallery
// lock: its bytes and its type, none of its other headers.
func (s *Server) pluginVariant(w http.ResponseWriter, r *http.Request) {
	if !ownPage(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	plan, ok := s.planVariant(w, r)
	if !ok {
		return
	}
	defer s.peers.Want(plan.name, plan.gallery, plan.image)()
	v, err := plugins.CallVariant(forViewer(r).Context(), plan.name, plan.target, plan.token)
	err = s.peers.MaskError(plan.name, err)
	if r.Context().Err() != nil {
		return
	}
	s.peers.Note(plan.name, "copy "+plan.slotID, err)
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case err != nil:
		logx.Warnf("plugin %s: copy of image %d: %v", plan.name, plan.image, err)
		msg := plan.name + " did not answer with a copy"
		var refused plugins.VariantRefused
		if errors.As(err, &refused) {
			msg = plan.name + ": " + s.peers.Mask(plan.name, refused.Why)
		}
		http.Error(w, msg, http.StatusBadGateway)
	case v.Working:
		contract.WriteJSON(w, http.StatusAccepted, map[string]any{"progress": v.Progress})
	case v.Body == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		defer func() { _ = v.Body.Close() }()
		w.Header().Set("Content-Type", v.Type)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if v.Length >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(v.Length, 10))
		}
		if _, err := io.Copy(w, v.Body); err != nil && r.Context().Err() == nil {
			logx.Warnf("plugin %s: copy of image %d cut short: %v", plan.name, plan.image, s.peers.MaskError(plan.name, err))
		}
	}
}

func (s *Server) pluginVariantLeave(w http.ResponseWriter, r *http.Request) {
	plan, ok := s.planVariant(w, r)
	if !ok {
		return
	}
	s.peers.Unwant(plan.name, plan.gallery, plan.image)
	// The page that left may be gone before the plugin has heard.
	err := plugins.LeaveVariant(context.WithoutCancel(forViewer(r).Context()), plan.name, plan.target, plan.token)
	if err != nil {
		logx.Debugf("plugin %s: leaving image %d: %v", plan.name, plan.image, s.peers.MaskError(plan.name, err))
	}
	w.WriteHeader(http.StatusNoContent)
}
