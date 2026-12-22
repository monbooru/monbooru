package tagger

import (
	"slices"

	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/worker"
)

type DispatchTable struct {
	rules map[string]DispatchRule
}

// An empty Name keeps the source label as the tag name.
type DispatchRule struct {
	Drop    bool
	CatID   int64
	CatName string
	Name    string
}

// The rule sets' rules sit between the stock rules and the overlay. A rule
// that fails to compile leaves the one under it for its source in place.
func LoadDispatch(stock []worker.Mapping, dataPath, taggerName string, catIDs map[string]int64) *DispatchTable {
	return loadDispatch(stock, setMappings(taggerName), dataPath, taggerName, catIDs)
}

func loadDispatch(stock []worker.Mapping, sets []SetMapping, dataPath, taggerName string, catIDs map[string]int64) *DispatchTable {
	layers := slices.Concat(stock, setLayer(sets), OverlayDispatchRules(dataPath, taggerName))
	return &DispatchTable{rules: compileEntries(layers, catIDs)}
}

func compileDispatchRule(r worker.Mapping, catIDs map[string]int64) (DispatchRule, bool) {
	rule := DispatchRule{}
	if r.Category == "" {
		rule.Drop = true
	} else {
		cid, ok := catIDs[r.Category]
		if !ok {
			logx.Debugf("tagger: dispatch %q drops unknown target category %q", r.Source, r.Category)
			return DispatchRule{}, false
		}
		rule.CatID = cid
		rule.CatName = r.Category
	}
	if r.Name != "" {
		name, ok := sanitizeLabel(r.Name, 0)
		if !ok {
			logx.Debugf("tagger: dispatch %q drops unsupported target name %q", r.Source, r.Name)
			return DispatchRule{}, false
		}
		rule.Name = name
	}
	return rule, true
}

func (d *DispatchTable) Lookup(source string) (DispatchRule, bool) {
	if d == nil {
		return DispatchRule{}, false
	}
	r, ok := d.rules[source]
	return r, ok
}
