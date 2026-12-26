// Package search holds monbooru's own filter keys, their lines in the
// cheat sheet, and the phash tree and lookup backends a search carries for
// them.
package search

import (
	"strings"

	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/search/keys"
	"github.com/monbooru/monbooru/internal/relations"
)

// AppExt is monbooru's part of a search: the gallery's phash tree and the
// lookup backends lookup:due binds.
type AppExt struct {
	Tree           *relations.BKTree
	LookupBackends []string
}

func (e AppExt) Key() string { return strings.Join(e.LookupBackends, ",") }

func WithLookups(src search.Source, backends []string) search.Source {
	ext, _ := src.Ext.(AppExt)
	ext.LookupBackends = backends
	src.Ext = ext
	return src
}

func appExt(b *search.WhereBuilder) AppExt {
	ext, _ := b.Ext.(AppExt)
	return ext
}

// Keys are monbooru's own filter keys.
func Keys() []search.Key {
	return []search.Key{
		// none is the schema default, so it matches most rows.
		{Key: keys.Key{Name: "ai", Desc: "AI generation tool; a comma list matches any", List: true,
			Values: []string{"a1111", "comfyui", "none", "any", "sd"},
			ValueDescs: map[string]string{
				"a1111":   "A1111 / Forge",
				"comfyui": "ComfyUI",
				"none":    "no metadata",
				"any":     "any AI tool",
				"sd":      "alias of a1111",
			}},
			FilterKey: search.FilterKey{Build: buildAIFilter, Count: fastCountAI, Broad: search.BroadWhen("none")}},
		// none matches most of a library with few origins, and its
		// anti-join probe is covered. A site label must keep its
		// idx_image_sources_site seek.
		{Key: keys.Key{Name: "source", Desc: "external source label", Range: true,
			Values: []string{"none", "any"},
			ValueDescs: map[string]string{
				"none": "no source at all",
				"any":  "any source",
			}},
			FilterKey: search.FilterKey{Build: buildSourceFilter, Broad: search.BroadWhen("none")}},
		{Key: keys.Key{Name: "sourceurl", Desc: "source or credited URL; a prefix, or * wildcards"},
			FilterKey: search.FilterKey{Build: buildSourceURLFilter}},
		{Key: keys.Key{Name: "width", Desc: "image width", Ordinal: true, Values: []string{">=", "<=", ">", "<", "=", ".."}, ValueDescs: keys.NumericComparisons},
			FilterKey: search.FilterKey{Build: search.Comp("i.width %s ?", search.ParseIntValue), PerRow: true}},
		{Key: keys.Key{Name: "height", Desc: "image height", Ordinal: true, Values: []string{">=", "<=", ">", "<", "=", ".."}, ValueDescs: keys.NumericComparisons},
			FilterKey: search.FilterKey{Build: search.Comp("i.height %s ?", search.ParseIntValue), PerRow: true}},
		{Key: keys.Key{Name: "generated", Desc: "generation recipe"},
			FilterKey: search.FilterKey{Build: buildGeneratedFilter, Count: fastCountGenerated}},
		{Key: keys.Key{Name: "ratio", Desc: "aspect ratio (width / height)", Ordinal: true, Values: []string{">=", "<=", ">", "<", "=", ".."},
			ValueDescs: map[string]string{
				">=": "at least (e.g. 1.5 = 3:2)",
				"<=": "at most",
				">":  "wider than",
				"<":  "narrower than",
				"=":  "exact ratio",
				"..": "range",
			}},
			FilterKey: search.FilterKey{Build: search.Comp("(CAST(i.width AS REAL) / NULLIF(i.height, 0)) %s ?", search.ParseFloatValue), PerRow: true}},
		{Key: keys.Key{Name: "prompt", Desc: "SD / ComfyUI prompt"},
			FilterKey: search.FilterKey{Build: dual("prompt", "prompt")}},
		// A workflow term matches few rows, so its negation matches most.
		{Key: keys.Key{Name: "comfyui", Desc: "ComfyUI workflow node or input"},
			FilterKey: search.FilterKey{Build: buildComfyUIFilter, Broad: func(val string, negated bool) bool { return negated && val != "" }}},
		{Key: keys.Key{Name: "model", Desc: "SD / ComfyUI model"},
			FilterKey: search.FilterKey{Build: dual("model", "model_checkpoint")}},
		{Key: keys.Key{Name: "sampler", Desc: "SD / ComfyUI sampler"},
			FilterKey: search.FilterKey{Build: dual("sampler", "sampler")}},
		{Key: keys.Key{Name: "seed", Desc: "SD / ComfyUI seed"},
			FilterKey: search.FilterKey{Build: buildSeedFilter}},
		{Key: keys.Key{Name: "phash", Desc: "perceptual hash (16-hex; ~d for Hamming distance)"},
			FilterKey: search.FilterKey{Build: buildPhashFilter}},
		// never is the same anti-join. off stays unpinned: its OR reads two
		// columns the sort index lacks, so a pinned walk fetches every row.
		{Key: keys.Key{Name: "lookup", Desc: "scheduled lookup state",
			Values: []string{"never", "due", "missed", "exhausted", "off"},
			ValueDescs: map[string]string{
				"never":     "not tried yet",
				"due":       "queued for next scheduled lookup",
				"missed":    "waiting out a backoff",
				"exhausted": "nothing found",
				"off":       "never look this up",
			}},
			FilterKey: search.FilterKey{Build: buildLookupFilter, Count: fastCountLookup, Broad: search.BroadWhen("never")}},
		{Key: keys.Key{Name: "upgrade", Desc: "source serves a different file", Range: true,
			Values: []string{"any", "bigger", "none", "unknown", "sample", "kept"}},
			FilterKey: search.FilterKey{Build: buildUpgradeFilter, Broad: search.BroadWhen("none")}},
	}
}
