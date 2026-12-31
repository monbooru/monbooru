package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/markup"
	"github.com/monbooru/monwire/plugin"
)

type panelView struct {
	Plugin, Slot, ID, Label string
	Said, Why               string
	Off                     bool
	Groups                  []panelGroup
	Refresh                 int
	Gallery                 string
	Peer                    *plugins.SlotPeer
}

// panelGroup is a run of blocks drawn together: a table's rows, a row of
// buttons, or one block of any other kind.
type panelGroup struct {
	Rows    []panelRow
	Buttons []panelButton
	plugins.Block
	TagLinks []panelTag
	Percent  string
	Handle   string
	Inputs   []SettingField
}

type panelRow struct {
	Label, Text, Percent string
	Link, Search         string
	TagLinks             []panelTag
}

type panelButton struct {
	Label, Href, Handle, Confirm string
}

type panelTag struct {
	Name, Href string
	Color      template.CSS
	Known      bool
}

type panelPlan struct {
	view          panelView
	target, token string
}

// The plugin is called outside the gallery lock.
func (s *Library[C]) PluginPanel(w http.ResponseWriter, r *http.Request) {
	if !OwnPage(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	plan, ok := s.planPanel(w, r)
	if !ok {
		return
	}
	v := &plan.view
	if plan.target != "" {
		panel, err := plugins.CallPanel(s.ForViewer(r).Context(), v.Plugin, plan.target, plan.token)
		err = s.Peers.MaskError(v.Plugin, err)
		if errors.Is(r.Context().Err(), context.Canceled) {
			return
		}
		s.Peers.Note(v.Plugin, "box "+v.ID, err)
		if err != nil {
			logx.Warnf("plugin %s: box %s: %v", v.Plugin, v.ID, err)
		}
		switch {
		case panel != nil:
			s.drawPanel(r, v, panel)
		case err != nil:
			v.Said = v.Plugin + " did not answer"
			if f, ok := s.Peers.Fault(v.Plugin); ok {
				v.Why = f.Text
			}
		case v.Peer == nil:
			return
		}
	}
	s.RenderTemplate(w, "partials/plugin_panel.html", v)
}

// OwnPage keeps another site's page from making a plugin work.
func OwnPage(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin" || site == "none"
}

func (s *Library[C]) planPanel(w http.ResponseWriter, r *http.Request) (panelPlan, bool) {
	s.Set.RLock()
	defer s.Set.RUnlock()
	active := s.ActiveGallery()
	if !shell.ParseFormOK(w, r) || s.PageGalleryStale(w, r, active) {
		return panelPlan{}, false
	}
	p, _ := s.Plugin(r.PathValue("name"))
	m, _ := p.Approved()
	slot, ok := m.Slot(r.FormValue("slot"))
	why, shown := s.Peers.Standing(s.conf().Plugins, p)
	// An empty answer takes the box off the page.
	if !ok || !shown || !plugins.IsPanel(slot.Slot) {
		return panelPlan{}, false
	}
	plan := panelPlan{token: p.PeerToken, view: panelView{Plugin: p.Name, Slot: slot.Slot, ID: slot.ID, Label: slot.Label, Gallery: active}}
	at, scope, err := s.PluginSubject(r, slot.Slot)
	if err == nil && slot.Slot == plugin.SlotDetailPanel {
		plan.view.Peer = s.boxButtons(p.Name, slot.ID, at)
	}
	if why != "" {
		plan.view.Off, plan.view.Said = true, why
		if why == plugins.Starting {
			plan.view.Refresh = 2
		}
		return plan, true
	}
	base := s.PluginBase(p)
	if err != nil || len(scope.ImageIDs) > 1 || base == "" {
		return panelPlan{}, false
	}
	plan.target = base + plugin.Substitute(slot.Path, at.Values)
	return plan, true
}

// boxButtons are the plugin's image page buttons when this box is the first
// it has there: they are drawn in it rather than on their own.
func (s *Library[C]) boxButtons(name, id string, at plugins.Place) *plugins.SlotPeer {
	for _, p := range s.Peers.Slots(s.conf().Plugins, at, pluginMountBase, plugin.SlotDetailActions, plugin.SlotDetailPanel) {
		if p.Name == name && len(p.Buttons) > 0 && len(p.Panels) > 0 && p.Panels[0].ID == id {
			return &p
		}
	}
	return nil
}

func (s *Library[C]) drawPanel(r *http.Request, v *panelView, p *plugins.Panel) {
	s.Set.RLock()
	defer s.Set.RUnlock()
	v.Refresh = p.Refresh
	var tags []string
	var images []int64
	for _, b := range p.Blocks {
		tags, images = append(tags, b.Tags...), append(images, b.Images...)
	}
	var links map[string]markup.TagRef
	held := map[int64]bool{}
	// The gallery was switched while the plugin answered: its names and ids
	// are another one's.
	if cx := s.Active(); cx != nil && cx.Name == v.Gallery {
		refs := markup.NewRefs()
		for _, t := range tags {
			refs.Tags[t] = true
		}
		links = s.ResolveMarkup(refs).Tags
		held = s.visibleImages(r, images)
	}
	for i, b := range p.Blocks {
		var last *panelGroup
		if n := len(v.Groups); n > 0 {
			last = &v.Groups[n-1]
		}
		g := panelGroup{Block: b, Percent: fmt.Sprintf("%.0f", b.Meter*100)}
		for _, t := range b.Tags {
			ref := links[t]
			g.TagLinks = append(g.TagLinks, panelTag{Name: t, Href: ref.Href, Color: template.CSS(ref.Color), Known: ref.Known})
		}
		switch b.Kind {
		case "images":
			g.Images = nil
			for _, id := range b.Images {
				if held[id] {
					g.Images = append(g.Images, id)
				}
			}
		case "link":
			// Said right after a row, it belongs to it.
			if last != nil && last.Rows != nil && b.Label == "" && last.Rows[len(last.Rows)-1].Link == "" {
				row := &last.Rows[len(last.Rows)-1]
				row.Link, row.Search = b.Text, b.Search
				continue
			}
		case "button":
			btn := panelButton{Label: b.Text, Confirm: b.Confirm}
			if b.Mode == plugin.ModeOpen {
				btn.Href = pluginMountBase(v.Plugin) + plugin.Substitute(b.Path, nil)
			} else {
				btn.Handle = s.Peers.Seal(v.Plugin, v.ID, plugins.Action{Path: b.Path, Label: b.Text})
			}
			if last != nil && last.Buttons != nil {
				last.Buttons = append(last.Buttons, btn)
				continue
			}
			g.Buttons = []panelButton{btn}
		case "form":
			fields, _ := json.Marshal(b.Fields)
			g.Handle = s.Peers.Seal(v.Plugin, v.ID, plugins.Action{Path: b.Path, Label: b.Text, Fields: fields})
			g.Inputs = s.settingFields(fmt.Sprintf("plugin-%s-%s-%d-", v.Plugin, v.ID, i), plugin.Manifest{Settings: b.Fields}, nil)
		}
		if b.Label != "" && slices.Contains([]string{"pair", "meter", "tags", "link"}, b.Kind) {
			row := panelRow{Label: b.Label, Text: b.Text, TagLinks: g.TagLinks}
			switch b.Kind {
			case "meter":
				row.Text, row.Percent = "", g.Percent
			case "link":
				row.Text, row.Link, row.Search = "", b.Text, b.Search
			}
			if last != nil && last.Rows != nil {
				last.Rows = append(last.Rows, row)
				continue
			}
			g = panelGroup{Rows: []panelRow{row}}
		}
		v.Groups = append(v.Groups, g)
	}
}

func (s *Library[C]) visibleImages(r *http.Request, ids []int64) map[int64]bool {
	out := map[int64]bool{}
	in, args := db.InPlaceholders(ids)
	if in == "" {
		return out
	}
	query := `SELECT i.id FROM images i WHERE i.id IN (` + in + `)`
	if where, wargs := s.ResolveCeiling(r, s.Active()).WhereOne("i.id"); where != "" {
		query += ` AND ` + where
		args = append(args, wargs...)
	}
	found, err := db.QueryIDs(s.Db().Read, query, args...)
	if err != nil {
		logx.Warnf("plugin box: %v", err)
	}
	for _, id := range found {
		out[id] = true
	}
	return out
}
