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

func (Consent) SessionNote() string { return "Its pages run inside monbooru with your session." }

var grantWords = map[string]string{
	plugin.GrantRead:   "read the library",
	plugin.GrantWrite:  "edit tags and fields, move and rename files",
	plugin.GrantDelete: "delete images, tags and collections",
	plugin.GrantInfer:  "run models on your workers",
}

var eventWords = map[string]string{
	plugin.EventImageAdded:          "images added",
	plugin.EventImageTags:           "tags changed on an image",
	plugin.EventImageChanged:        "an image's fields changed",
	plugin.EventImageMoved:          "files moved",
	plugin.EventImageReplaced:       "files replaced",
	plugin.EventImageMissing:        "files gone missing",
	plugin.EventImageFound:          "missing files found",
	plugin.EventImageDeleted:        "images deleted",
	plugin.EventCollectionCreated:   "collections created",
	plugin.EventCollectionRenamed:   "collections renamed",
	plugin.EventCollectionMembers:   "collections filled or emptied",
	plugin.EventCollectionDissolved: "collections dissolved",
	plugin.EventTagRenamed:          "tags renamed",
	plugin.EventTagMerged:           "tags merged",
	plugin.EventTagDeleted:          "tags deleted",
	plugin.EventTagAliased:          "aliases changed",
	plugin.EventTagImplied:          "implications changed",
	plugin.EventRelationChanged:     "relations changed",
}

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
	c := Asked(m.Asks())
	for _, s := range m.Slots {
		words := slotWords[s.Slot]
		if s.Label != "" {
			words = fmt.Sprintf("%q, %s", s.Label, words)
		}
		c.Shows = append(c.Shows, words)
		c.Session = c.Session || s.Mode == plugin.ModeOpen || s.Slot == plugin.SlotNav
	}
	return c
}

// Asked is the part of a Consent an update can widen.
func Asked(a plugin.Asks) Consent {
	var c Consent
	for _, g := range plugin.Grants {
		if slices.Contains(a.Grants, g) {
			c.May = append(c.May, grantWords[g])
		}
	}
	c.Runs = a.Models
	for _, e := range plugin.Events {
		if slices.Contains(a.Events, e) {
			c.Hears = append(c.Hears, eventWords[e])
		}
	}
	return c
}

// Names spells what is asked in the manifest's own words.
func Names(a plugin.Asks) string {
	return strings.Join(slices.Concat(a.Grants, a.Models, a.Events), ", ")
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
