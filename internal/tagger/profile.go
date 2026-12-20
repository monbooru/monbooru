package tagger

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"

	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tags"
)

const profileSchemaVersion = 1

// ProfileExport is the model's resolved profile as a tagger.json
// document, and the fields its folder's own tagger.json sets; ok is false
// for a model no worker describes.
func ProfileExport(name string) (doc []byte, sidecar []string, ok bool) {
	h, found := CurrentPool().heldModel(name)
	if !found || len(h.model.Profile) == 0 {
		return nil, nil, false
	}
	doc, err := json.MarshalIndent(struct {
		Version int             `json:"version"`
		Profile json.RawMessage `json:"profile"`
	}{profileSchemaVersion, h.model.Profile}, "", "  ")
	if err != nil {
		return nil, nil, false
	}
	return doc, h.model.Sidecar, true
}

// EmittedCategories is informational: a mapping can still route a label
// into any category.
func EmittedCategories(name string) (cats []string, reachesAny bool) {
	h, ok := CurrentPool().heldModel(name)
	if !ok {
		return nil, true
	}
	set := map[string]bool{}
	mapped := func(c string) string { return cmp.Or(h.labels.CategoryMap[c], c) }
	switch h.labels.CategoryScheme {
	case worker.SchemeSingleGeneral:
		return []string{"general"}, true
	case worker.SchemeWD14Numeric:
		for _, c := range wd14Category {
			set[mapped(c)] = true
		}
		set["rating"] = true
	}
	for _, l := range toTagLabels(h.labels) {
		if l.placeholder {
			continue
		}
		if tags.IsCanonicalRating(l.name) {
			set["rating"] = true
		} else if l.categoryName != "" {
			set[mapped(l.categoryName)] = true
		}
	}
	return slices.Sorted(maps.Keys(set)), false
}
