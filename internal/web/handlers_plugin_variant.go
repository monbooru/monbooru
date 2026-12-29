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

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/plugin"
)

// variantTypes are the types of the stills monbooru keeps: never a page, nor
// an SVG, which can hold one.
var variantTypes = func() []string {
	var out []string
	for _, ft := range models.FileTypes {
		if models.PictureTypeOf(ft).PageImage {
			out = append(out, ft.MIME)
		}
	}
	return out
}()

// Named: another plugin's copy has the same label, so the button names its
// plugin.
type viewerVariant struct {
	plugins.Declared
	Named bool
}

// Sorted by plugin name: the first one on is the one the u key flips.
func (s *Server) viewerVariants() []viewerVariant {
	declared := s.Peers.Declared(s.Conf.Current(), plugin.SlotViewerVariant)
	slices.SortStableFunc(declared, func(a, b plugins.Declared) int { return strings.Compare(a.Plugin.Name, b.Plugin.Name) })
	var out []viewerVariant
	labels := make([]string, len(declared))
	for i, d := range declared {
		labels[i] = d.Slot.Label
	}
	for i, named := range web.SharedLabels(labels) {
		out = append(out, viewerVariant{declared[i], named})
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
	s.Set.RLock()
	defer s.Set.RUnlock()
	active := s.ActiveGallery()
	if !shell.ParseFormOK(w, r) {
		return variantPlan{}, false
	}
	if page := cmp.Or(r.FormValue("gallery"), active); page != active {
		http.Error(w, "another gallery is active", http.StatusConflict)
		return variantPlan{}, false
	}
	p, _ := s.Plugin(r.PathValue("name"))
	m, _ := p.Approved()
	slot, ok := m.Slot(r.FormValue("slot"))
	why, shown := s.Peers.Standing(s.Conf.Current(), p)
	if !ok || !shown || slot.Slot != plugin.SlotViewerVariant {
		http.Error(w, "no such copy", http.StatusNotFound)
		return variantPlan{}, false
	}
	switch {
	case why == plugins.Starting && r.Method == http.MethodGet:
		// Asked again until its hello.
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"progress": 0})
		return variantPlan{}, false
	case why != "":
		http.Error(w, p.Name+" is "+why, http.StatusServiceUnavailable)
		return variantPlan{}, false
	}
	at, _, err := s.PluginSubject(r, slot.Slot)
	base := s.PluginBase(p)
	if err != nil || base == "" || at.Values[plugin.VarSHA256] == "" || !slot.AppliesTo(item.MediaKind(at.FileType)) {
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
	if !web.OwnPage(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	plan, ok := s.planVariant(w, r)
	if !ok {
		return
	}
	defer s.Peers.Want(plan.name, plan.gallery, plan.image)()
	v, err := plugins.CallVariant(s.ForViewer(r).Context(), plan.name, plan.target, plan.token, variantTypes)
	err = s.Peers.MaskError(plan.name, err)
	if r.Context().Err() != nil {
		return
	}
	s.Peers.Note(plan.name, "copy "+plan.slotID, err)
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case err != nil:
		logx.Warnf("plugin %s: copy of image %d: %v", plan.name, plan.image, err)
		msg := plan.name + " did not answer with a copy"
		var refused plugins.VariantRefused
		if errors.As(err, &refused) {
			msg = plan.name + ": " + s.Peers.Mask(plan.name, refused.Why)
		}
		http.Error(w, msg, http.StatusBadGateway)
	case v.Working:
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"progress": v.Progress})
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
			logx.Warnf("plugin %s: copy of image %d cut short: %v", plan.name, plan.image, s.Peers.MaskError(plan.name, err))
			// The headers are out: a clean end would pass a cut copy off as
			// whole.
			panic(http.ErrAbortHandler)
		}
	}
}

func (s *Server) pluginVariantLeave(w http.ResponseWriter, r *http.Request) {
	plan, ok := s.planVariant(w, r)
	if !ok {
		return
	}
	s.Peers.Unwant(plan.name, plan.gallery, plan.image)
	// The page that left may be gone before the plugin has heard.
	err := plugins.LeaveVariant(context.WithoutCancel(s.ForViewer(r).Context()), plan.name, plan.target, plan.token)
	if err != nil {
		logx.Debugf("plugin %s: leaving image %d: %v", plan.name, plan.image, s.Peers.MaskError(plan.name, err))
	}
	w.WriteHeader(http.StatusNoContent)
}
