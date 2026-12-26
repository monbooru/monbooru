package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monwire/plugin"
)

// Named: another plugin's page has the same label, so the entry names its
// plugin.
type pluginNavEntry struct {
	Plugin, Label, Href, Why string
	Named                    bool
}

func pluginPageHref(name, slotID string) string { return "/p/" + name + "/" + slotID + "/" }

func (s *Server) pluginNav() []pluginNavEntry {
	var out []pluginNavEntry
	for _, d := range s.peers.Declared(s.cfgSnapshot(), plugin.SlotNav) {
		e := pluginNavEntry{Plugin: d.Plugin.Name, Label: d.Slot.Label, Href: pluginPageHref(d.Plugin.Name, d.Slot.ID)}
		if d.Why != "" {
			e.Why = d.Plugin.Name + " is " + d.Why
		}
		out = append(out, e)
	}
	labels := make([]string, len(out))
	for i, e := range out {
		labels[i] = e.Label
	}
	for i, named := range sharedLabels(labels) {
		out[i].Named = named
	}
	return out
}

func (s *Server) pluginPage(w http.ResponseWriter, r *http.Request) {
	name, id := r.PathValue("name"), r.PathValue("slot")
	declared := s.peers.Declared(s.cfgSnapshot(), plugin.SlotNav)
	i := slices.IndexFunc(declared, func(d plugins.Declared) bool { return d.Plugin.Name == name && d.Slot.ID == id })
	if i < 0 {
		s.RenderNotFound(w, r)
		return
	}
	d := declared[i]
	base := s.base(r, pluginPageHref(name, id), d.Slot.Label+" - "+s.AppName())
	// It would stand empty beside the page.
	base.SidebarCollapsed = true
	s.RenderTemplate(w, "plugin_page.html", struct {
		baseData
		Plugin, Label, Src, Why string
		Starting                bool
	}{
		baseData: base,
		Plugin:   name,
		Label:    d.Slot.Label,
		Src:      pluginMountBase(name) + plugin.Substitute(d.Slot.Path, map[string]string{plugin.VarGallery: s.activeGallery()}),
		Why:      d.Why,
		Starting: d.Why == plugins.Starting,
	})
}

type pluginSort struct{ Value, Label string }

// pluginSorts are the sorts plugins add to the list, and the one in use when
// its plugin is off: the listing stays sorted by what it left.
func (s *Server) pluginSorts(sort string) []pluginSort {
	var out []pluginSort
	for _, d := range s.peers.Declared(s.cfgSnapshot(), plugin.SlotSort) {
		out = append(out, pluginSort{
			Value: item.DataSortPrefix + d.Plugin.Name + "." + d.Slot.Key,
			Label: sortLabel(d.Slot.Label, d.Plugin.Name),
		})
	}
	name, key, ok := search.DataSort(sort)
	if ok && !slices.ContainsFunc(out, func(p pluginSort) bool { return p.Value == sort }) {
		out = append(out, pluginSort{Value: sort, Label: sortLabel(key, name)})
	}
	return out
}

func sortLabel(label, plugin string) string {
	if strings.EqualFold(label, plugin) {
		return label
	}
	return label + " (" + plugin + ")"
}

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
