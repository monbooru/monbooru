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

func ConsentFor(m plugin.Manifest) Consent {
	c := asked(AsksOf(m))
	for _, s := range m.Slots {
		words := slotWords[s.Slot]
		if s.Label != "" {
			words = fmt.Sprintf("%q, %s", s.Label, words)
		}
		c.Shows = append(c.Shows, words)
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
