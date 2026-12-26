package api

import (
	"net/http"

	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/monwire/loader"
)

type taggerResponse struct {
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	Applies   bool   `json:"applies"`
	Reason    string `json:"reason,omitempty"`
}

func (h *Handler) listTaggers(w http.ResponseWriter, r *http.Request) {
	g, ok := h.ResolveGallery(w, r)
	if !ok {
		return
	}
	list := tagger.InSettingsOrder(tagger.DiscoverTaggers(h.cfg()))
	out := make([]taggerResponse, 0, len(list))
	for _, t := range list {
		out = append(out, taggerResponse{
			Name:      t.Name,
			Enabled:   t.Enabled,
			Available: t.Available,
			Applies:   t.Enabled && t.Available && !t.OnDemand && t.AppliesToGallery(g.Name),
			Reason:    t.Reason,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// listTaggerRules serves every tagger's mappings as a rule set's tagger
// rules, in the taggers' order.
func (h *Handler) listTaggerRules(w http.ResponseWriter, r *http.Request) {
	cfg := h.cfg()
	out := loader.TaggerRules{Rules: []loader.TaggerRule{}}
	for _, t := range tagger.InSettingsOrder(tagger.DiscoverTaggers(cfg)) {
		out.Rules = append(out.Rules, tagger.ShareableRules(t.Name, tagger.OverlayDispatchRules(cfg.Paths.DataPath, t.Name))...)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
