package tagger

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/monbooru/monwire/booru"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/worker"
)

// SetMapping is a rule set's rule for a tagger's label, as the paired
// monloader serves it.
type SetMapping struct {
	Set string
	worker.Mapping
	// Kept is a rule of monloader's last answer, served while it is away.
	Kept bool
}

var setRuleSource atomic.Pointer[func(tagger string) []SetMapping]

// SetRuleSource gives the tagging the rule sets' rules of a tagger, in the
// sets' order.
func SetRuleSource(f func(tagger string) []SetMapping) { setRuleSource.Store(&f) }

func setMappings(taggerName string) []SetMapping {
	if f := setRuleSource.Load(); f != nil {
		return (*f)(taggerName)
	}
	return nil
}

var offSource atomic.Pointer[func(tagger string) map[string]string]

// SetOffSource gives the tagging the labels whose overlay rule a group
// switched off in monloader, with the group's name.
func SetOffSource(f func(tagger string) map[string]string) { offSource.Store(&f) }

func offLabels(taggerName string) map[string]string {
	if f := offSource.Load(); f != nil {
		return (*f)(taggerName)
	}
	return nil
}

// overlayLayer is the overlay without the rules a group switched off.
func overlayLayer(dataPath, taggerName string) []worker.Mapping {
	off := offLabels(taggerName)
	return slices.DeleteFunc(OverlayDispatchRules(dataPath, taggerName), func(m worker.Mapping) bool {
		_, ok := off[m.Source]
		return ok
	})
}

// setLayer lays the sets' rules out for a map keyed on the label, the
// last entry kept: the first set's rule comes last. A set never touches a
// rating, so a rule on a rating label or into rating is left out.
func setLayer(sets []SetMapping) []worker.Mapping {
	out := make([]worker.Mapping, 0, len(sets))
	for _, m := range slices.Backward(sets) {
		if booru.RatingRank(m.Source) >= 0 || m.Category == "rating" {
			continue
		}
		out = append(out, m.Mapping)
	}
	return out
}

// ShareableRules are a tagger's mappings as a rule set's tagger rules, left
// out what a set may not hold: a rating label, a rule into rating, a
// category that is not built in.
func ShareableRules(taggerName string, mappings []worker.Mapping) []loader.TaggerRule {
	return slices.DeleteFunc(LabelRules(taggerName, mappings), func(r loader.TaggerRule) bool {
		return booru.RatingRank(r.Label) >= 0 || r.Category != "" && (r.Category == "rating" || !slices.Contains(booru.BuiltinCategories, r.Category))
	})
}

func LabelRules(taggerName string, mappings []worker.Mapping) []loader.TaggerRule {
	out := make([]loader.TaggerRule, 0, len(mappings))
	for _, m := range mappings {
		out = append(out, loader.TaggerRule{Tagger: taggerName, Label: m.Source, Category: m.Category, Name: m.Name})
	}
	return out
}

func RuleSetFile(data []byte, taggerName string) (mappings []worker.Mapping, others []string, invalid int, err error) {
	var doc struct {
		Rules []struct {
			Tagger   string `json:"tagger"`
			Label    string `json:"label"`
			Category string `json:"category"`
			Rename   string `json:"rename"`
			Drop     bool   `json:"drop"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, nil, 0, fmt.Errorf("parse failed: %w", err)
	}
	if len(doc.Rules) == 0 {
		return nil, nil, 0, errors.New("no rules in it")
	}
	for _, r := range doc.Rules {
		if r.Tagger != taggerName {
			if r.Tagger != "" && !slices.Contains(others, r.Tagger) {
				others = append(others, r.Tagger)
			}
			continue
		}
		m := worker.Mapping{Source: r.Label, Category: r.Category, Name: r.Rename}
		if r.Label == "" || r.Drop != (r.Category == "") || r.Drop && r.Rename != "" || len(ShareableRules(taggerName, []worker.Mapping{m})) == 0 {
			invalid++
			continue
		}
		mappings = append(mappings, m)
	}
	return mappings, others, invalid, nil
}
