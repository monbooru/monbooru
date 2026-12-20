package plugins

import (
	"fmt"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// Consent is what the operator reads before a contract 2 plugin runs.
type Consent struct {
	May, Runs, Hears, Shows []string
	// Places is Shows by where each slot shows.
	Places []ShownAt
	// Session is a plugin with pages of its own, which run on monbooru's
	// origin whatever its grants say.
	Session bool
}

// Asks is what an operator approves, and what an update can widen.
type Asks struct {
	plugin.Asks
	Pages bool
}

func AsksOf(m plugin.Manifest) Asks {
	return Asks{Asks: m.Asks(), Pages: slices.ContainsFunc(m.Slots, hasPage)}
}

// hasPage counts a panel: an open button can stand in it.
func hasPage(s plugin.Slot) bool {
	return s.Mode == plugin.ModeOpen || s.Slot == plugin.SlotNav || IsPanel(s.Slot)
}

func (a Asks) Beyond(approved Asks) Asks {
	return Asks{Asks: a.Asks.Beyond(approved.Asks), Pages: a.Pages && !approved.Pages}
}

func (a Asks) Empty() bool { return a.Asks.Empty() && !a.Pages }

func (Consent) SessionNote() string { return "Its pages run inside monbooru with your session." }

var slotWords = map[string]string{
	plugin.SlotDetailActions:     "button on the image page",
	plugin.SlotDetailPanel:       "box on the image page",
	plugin.SlotBatchBar:          "button on a selection",
	plugin.SlotSort:              "sort order",
	plugin.SlotViewerVariant:     "copy in the viewer",
	plugin.SlotViewerActions:     "button in the viewer",
	plugin.SlotTagActions:        "button on the tag page",
	plugin.SlotTagPanel:          "box on the tag page",
	plugin.SlotCollectionActions: "button on a collection",
	plugin.SlotRelationsActions:  "button in the relations session",
	plugin.SlotRelationsPanel:    "box in the relations session",
	plugin.SlotNav:               "page in the top menu",
	plugin.SlotSchedule:          "step of the schedule",
	plugin.SlotStatus:            "status in the footer",
}

// Scopes are the grants a plugin's token carries: infer is checked against
// the approved manifest, not the token.
func Scopes(m plugin.Manifest) []string {
	return append([]string{}, apitoken.Filter(m.Grants, config.AllScopes)...)
}

// ShownAt is where a plugin shows, with what it puts there.
type ShownAt struct {
	Name  string
	Items []string
}

type slotPlace struct{ place, noun, kind string }

var slotPlaces = map[string]slotPlace{
	plugin.SlotDetailActions:     {"image page", "button", ""},
	plugin.SlotDetailPanel:       {"image page", "box", " (box)"},
	plugin.SlotBatchBar:          {"selection", "button", ""},
	plugin.SlotViewerVariant:     {"viewer", "copy", " (copy)"},
	plugin.SlotViewerActions:     {"viewer", "button", ""},
	plugin.SlotTagActions:        {"tag page", "button", ""},
	plugin.SlotTagPanel:          {"tag page", "box", " (box)"},
	plugin.SlotCollectionActions: {"collection", "button", ""},
	plugin.SlotRelationsActions:  {"relations session", "button", ""},
	plugin.SlotRelationsPanel:    {"relations session", "box", " (box)"},
	plugin.SlotSort:              {"sort orders", "sort order", ""},
	plugin.SlotNav:               {"top menu", "page", ""},
	plugin.SlotSchedule:          {"schedule", "step", ""},
	plugin.SlotStatus:            {"footer", "status", ""},
}

var placeOrder = []string{"image page", "selection", "viewer", "tag page", "collection", "relations session", "sort orders", "top menu", "schedule", "footer"}

func ConsentFor(m plugin.Manifest) Consent {
	c := asked(AsksOf(m))
	byPlace := map[string][]string{}
	for _, s := range m.Slots {
		words := slotWords[s.Slot]
		if s.Label != "" {
			words = fmt.Sprintf("%q, %s", s.Label, words)
		}
		c.Shows = append(c.Shows, words)
		at := slotPlaces[s.Slot]
		item := at.noun
		if s.Label != "" {
			item = s.Label + at.kind
		}
		byPlace[at.place] = append(byPlace[at.place], item)
	}
	for _, name := range placeOrder {
		if items := byPlace[name]; len(items) > 0 {
			c.Places = append(c.Places, ShownAt{name, items})
		}
	}
	return c
}

const pagesWords = "pages of its own"

// ConsentMore is what an update adds to a Consent.
func ConsentMore(a Asks) Consent {
	c := asked(a)
	if a.Pages {
		c.Shows = []string{pagesWords}
	}
	return c
}

func asked(a Asks) Consent {
	c := Consent{Session: a.Pages}
	for _, g := range plugin.Grants {
		if slices.Contains(a.Grants, g) {
			c.May = append(c.May, plugin.GrantWords[g])
		}
	}
	c.Runs = a.Models
	for _, e := range plugin.Events {
		if slices.Contains(a.Events, e) {
			c.Hears = append(c.Hears, plugin.EventWords[e])
		}
	}
	return c
}

// Names spells what is asked in the manifest's own words.
func Names(a Asks) string {
	names := slices.Concat(a.Grants, a.Models, a.Events)
	if a.Pages {
		names = append(names, pagesWords)
	}
	return strings.Join(names, ", ")
}

type ConsentLine struct {
	Label string
	Items []string
}

func (c Consent) Lines() []ConsentLine {
	var out []ConsentLine
	for _, l := range []ConsentLine{{"may", c.May}, {"runs", c.Runs}, {"hears", c.Hears}, {"shows", c.Shows}} {
		if len(l.Items) > 0 {
			out = append(out, l)
		}
	}
	return out
}

func (l ConsentLine) Text() string { return strings.Join(l.Items, "; ") }
