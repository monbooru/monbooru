package tagger

import (
	"fmt"
	"sort"

	"github.com/monbooru/monwire/worker"
)

// Rule is "" for the model's own routing, "default" for an embedded rule,
// "set" for a rule set's, named in Set, and "custom" for an overlay rule.
type LabelView struct {
	Source  string
	CatName string // effective category; "" when Muted
	TagName string // effective tag name (rename applied)
	Muted   bool
	Rule    string
	Set     string
	// OffGroup is monloader's group that switched the label's overlay rule off.
	OffGroup string
}

// The single_general inferred-category lift needs a job's database, so
// those labels show their static routing.
func BrowseLabels(dataPath, taggerName string, catIDs map[string]int64) ([]LabelView, error) {
	return labelViews(dataPath, taggerName, catIDs, nil)
}

func LabelsNamed(dataPath, taggerName string, catIDs map[string]int64, names map[string]bool) ([]LabelView, error) {
	return labelViews(dataPath, taggerName, catIDs, names)
}

func labelViews(dataPath, taggerName string, catIDs map[string]int64, names map[string]bool) ([]LabelView, error) {
	h, ok := CurrentPool().heldModel(taggerName)
	if !ok {
		return nil, fmt.Errorf("no worker holds tagger %q", taggerName)
	}
	if len(h.labels.Labels) == 0 {
		return nil, fmt.Errorf("its worker has not sent the labels of %q", taggerName)
	}
	labels := toTagLabels(h.labels)
	embedded := compileEntries(h.labels.Mappings, catIDs)
	sets := setMappings(taggerName)
	fromSets := compileEntries(setLayer(sets), catIDs)
	setOf := map[string]string{}
	for _, m := range sets {
		if _, named := setOf[m.Source]; named || len(setLayer([]SetMapping{m})) == 0 {
			continue
		}
		if _, ok := compileDispatchRule(m.Mapping, catIDs); ok {
			setOf[m.Source] = m.Set
		}
	}
	overlay := compileEntries(overlayLayer(dataPath, taggerName), catIDs)
	offGroup := map[string]string{}
	if off := offLabels(taggerName); len(off) > 0 {
		for _, m := range OverlayDispatchRules(dataPath, taggerName) {
			offGroup[m.Source] = off[m.Source]
		}
	}
	empty := &DispatchTable{}

	var out []LabelView
	if names == nil {
		out = make([]LabelView, 0, len(labels))
	}
	for _, l := range labels {
		if l.placeholder {
			continue
		}
		v := LabelView{Source: l.name, TagName: l.name, OffGroup: offGroup[l.name]}
		rule, ok := overlay[l.name]
		if ok {
			v.Rule = "custom"
		} else if rule, ok = fromSets[l.name]; ok {
			v.Rule, v.Set = "set", setOf[l.name]
		} else if rule, ok = embedded[l.name]; ok {
			v.Rule = "default"
		}
		if ok && !rule.Drop && rule.Name != "" {
			v.TagName = rule.Name
		}
		if names != nil && !names[v.TagName] {
			continue
		}
		switch {
		case !ok:
			v.CatName = resolveCategory(h.labels, l, catIDs, empty).catName
		case rule.Drop:
			v.Muted = true
		default:
			v.CatName = rule.CatName
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Source < out[j].Source })
	return out, nil
}

func compileEntries(entries []worker.Mapping, catIDs map[string]int64) map[string]DispatchRule {
	out := map[string]DispatchRule{}
	for _, e := range entries {
		if rule, ok := compileDispatchRule(e, catIDs); ok {
			out[e.Source] = rule
		}
	}
	return out
}
