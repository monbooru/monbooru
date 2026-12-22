package tagger

import (
	"slices"
	"sync/atomic"

	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/worker"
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

// setLayer lays the sets' rules out for a map keyed on the label, the
// last entry kept: the first set's rule comes last. A set never touches a
// rating, so a rule on a rating label or into rating is left out.
func setLayer(sets []SetMapping) []worker.Mapping {
	out := make([]worker.Mapping, 0, len(sets))
	for _, m := range slices.Backward(sets) {
		if contract.RatingRank(m.Source) >= 0 || m.Category == "rating" {
			continue
		}
		out = append(out, m.Mapping)
	}
	return out
}

// ShareableRules are a tagger's mappings as a rule set's tagger rules, left
// out what a set may not hold: a rating label, a rule into rating, a
// category that is not built in.
func ShareableRules(taggerName string, mappings []worker.Mapping) []contract.TaggerRule {
	out := []contract.TaggerRule{}
	for _, m := range mappings {
		if contract.RatingRank(m.Source) >= 0 || m.Category != "" && (m.Category == "rating" || !slices.Contains(contract.BuiltinCategories, m.Category)) {
			continue
		}
		out = append(out, contract.TaggerRule{Tagger: taggerName, Label: m.Source, Category: m.Category, Name: m.Name})
	}
	return out
}
