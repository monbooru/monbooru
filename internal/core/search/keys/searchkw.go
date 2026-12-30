// Package keys is the search filter-keyword vocabulary; it imports
// nothing of ours.
package keys

import (
	"fmt"
	"slices"
	"strings"
)

// keywordTable is the core's keys; an app adds its own through Wire.
var keywordTable = []struct{ key, desc string }{
	{"fav", "favorite images"},
	{"inbox", "in inbox"},
	{"cat", "by tag category"},
	{"date", "ingestion date"},
	{"missing", "files gone from disk"},
	{"tagged", "has any tag, or by source"},
	{"autotagged", "has auto-tag, or by tagger"},
	{"stale", "tags a source dropped"},
	{"folder", "folder (recursive)"},
	{"folderonly", "folder (exact)"},
	{"rating", "safety rating"},
	{"type", "kind of file"},
	{"collection", "collection label"},
	{"pages", "page count"},
	{"name", "file name"},
	{"size", "file size"},
	{"mime", "file type"},
	{"tagcount", "number of tags (all, or per category)"},
	{"duration", "duration in seconds"},
	{"hash", "sha256 or md5 digest"},
	{"md5", "md5 digest"},
	{"via", "added via"},
	{"relation", "declared relation"},
	{"similar", "tag similarity to image id (~score 0..1 for a threshold)"},
	{"id", "image id"},
	{"batch", "upload batch id"},
	{"data", "plugin data: a plugin's key, or its value"},
	{"sort", "order of the results"},
}

// A Key is an app's own filter keyword: its line in the system: cheat
// sheet, and the values its dropdown offers with theirs. Ordinal, Range
// and List are read as for the core's keys below.
type Key struct {
	Name, Desc           string
	Values               []string
	ValueDescs           map[string]string
	Ordinal, Range, List bool
}

var wired bool

// Wire adds the app's own keys and sets the app's words for the core's,
// the cheat sheet's order and the MIME major types mime: reads past, once.
func Wire(own, words []Key, order []string, mimePrefixes []string) {
	if wired {
		panic("keys: wired twice")
	}
	register(own...)
	for _, k := range words {
		describe(k)
	}
	setOrder(order...)
	setMIMEPrefixes(mimePrefixes...)
	wired = true
}

func register(keys ...Key) {
	for _, k := range keys {
		keywordTable = append(keywordTable, struct{ key, desc string }{k.Name, k.Desc})
		keywordSet[k.Name] = struct{}{}
		Descriptions[k.Name] = k.Desc
		if k.Values != nil {
			Expansions[k.Name] = k.Values
		}
		if k.ValueDescs != nil {
			ExpansionDescriptions[k.Name] = k.ValueDescs
		}
		if k.Ordinal {
			ordinalKeys[k.Name] = true
		}
		if k.Range {
			rangeKeys[k.Name] = true
		}
		if k.List {
			listKeys[k.Name] = true
		}
	}
}

func describe(k Key) {
	if k.Desc != "" {
		Descriptions[k.Name] = k.Desc
	}
	if k.Values != nil {
		Expansions[k.Name] = k.Values
	}
	if k.ValueDescs != nil {
		ExpansionDescriptions[k.Name] = k.ValueDescs
	}
}

var mimePrefixes []string

func setMIMEPrefixes(prefixes ...string) { mimePrefixes = prefixes }

func TrimMIME(v string) string {
	for _, p := range mimePrefixes {
		v = strings.TrimPrefix(v, p)
	}
	return v
}

var order []string

// setOrder sets the order the system: cheat sheet lists the keys in; a key
// it leaves out follows, in the order it was added.
func setOrder(keys ...string) { order = keys }

func mustBeWired() {
	if !wired {
		panic("keys: not wired: the app calls library.Wire at start")
	}
}

// Keywords is every key, in the cheat sheet's order.
func Keywords() []string {
	mustBeWired()
	out := make([]string, 0, len(keywordTable))
	for _, k := range order {
		if _, ok := Descriptions[k]; ok {
			out = append(out, k)
		}
	}
	for _, k := range keywordTable {
		if !slices.Contains(out, k.key) {
			out = append(out, k.key)
		}
	}
	return out
}

// system is no filter, but a system: query must not be probed as a
// category-qualified tag.
var keywordSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(keywordTable)+1)
	m["system"] = struct{}{}
	for _, k := range keywordTable {
		m[k.key] = struct{}{}
	}
	return m
}()

func IsKeyword(s string) bool {
	mustBeWired()
	_, ok := keywordSet[s]
	return ok
}

// For a key outside ordinalKeys and rangeKeys, its row is also the full
// set of accepted values. cat: has no row because its values come from
// tag_categories.
var Expansions = map[string][]string{
	"fav":        {"true", "false"},
	"inbox":      {"true", "false"},
	"date":       {">", "<", ">=", "<=", "=", ".."},
	"missing":    {"true", "false"},
	"tagged":     {"true", "false", "user"},
	"autotagged": {"true", "false"},
	"stale":      {"any", "none"},
	"pages":      {">=", "<=", ">", "<", "=", ".."},
	"size":       {">=", "<=", ">", "<", "=", ".."},
	"tagcount":   {">=", "<=", ">", "<", "=", ".."},
	"duration":   {">=", "<=", ">", "<", "=", ".."},
	"id":         {">=", "<=", ">", "<", "=", ".."},
	"via":        {"ingest", "upload", "extract", "generate"},
	"relation":   {"duplicate", "original", "alternate", "version", "derivative", "source", "collection", "any", "none"},
	"sort":       {"created", "newest", "modified", "filesize", "resolution", "width", "height", "color", "filename", "tagcount", "order", "random", "similarity", "id"},
}

// ordinalKeys take a comparison or a lo..hi range, so their Expansions
// rows are only operator hints.
var ordinalKeys = map[string]bool{
	"date": true, "size": true, "tagcount": true, "duration": true,
	"pages": true, "id": true,
}

func IsOrdinal(key string) bool {
	mustBeWired()
	return ordinalKeys[key]
}

// rangeKeys have Expansions rows that are only hints: shortcuts beside
// an open tag, site, source or origin label.
var rangeKeys = map[string]bool{
	"stale": true, "tagged": true, "autotagged": true, "via": true,
}

var listKeys = map[string]bool{"type": true, "mime": true}

// Disagreements are where the tables part: a value row of no key, a hint
// key with no row, a value description of a value no row offers.
func Disagreements() []string {
	var out []string
	for key := range Expansions {
		if _, ok := keywordSet[key]; !ok {
			out = append(out, fmt.Sprintf("Expansions row %q is no keyword", key))
		}
	}
	for _, keys := range []map[string]bool{ordinalKeys, rangeKeys} {
		for key := range keys {
			if _, ok := Expansions[key]; !ok {
				out = append(out, fmt.Sprintf("hint key %q has no Expansions row", key))
			}
		}
	}
	for key, descs := range ExpansionDescriptions {
		for val := range descs {
			if !slices.Contains(Expansions[key], val) {
				out = append(out, fmt.Sprintf("ExpansionDescriptions[%q] describes %q, which Expansions does not offer", key, val))
			}
		}
	}
	slices.Sort(out)
	return out
}

var boolSpellings = map[string]bool{
	"true": true, "yes": true, "y": true, "on": true, "1": true,
	"false": false, "no": false, "n": false, "off": false, "0": false,
}

func ParseBool(v string) (val, ok bool) {
	val, ok = boolSpellings[strings.ToLower(strings.TrimSpace(v))]
	return val, ok
}

func ValueKnown(key, val string) bool {
	mustBeWired()
	vals, ok := Expansions[key]
	if !ok || ordinalKeys[key] || rangeKeys[key] {
		return true
	}
	boolRow := slices.Equal(vals, []string{"true", "false"})
	val = strings.ToLower(val)
	parts := []string{val}
	if listKeys[key] {
		parts = strings.Split(val, ",")
	}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if key == "mime" {
			part = TrimMIME(part)
		}
		if part == "" || slices.Contains(vals, part) {
			continue
		}
		if _, isBool := boolSpellings[part]; !boolRow || !isBool {
			return false
		}
	}
	return true
}

var Descriptions = func() map[string]string {
	m := make(map[string]string, len(keywordTable))
	for _, k := range keywordTable {
		m[k.key] = k.desc
	}
	return m
}()

// Shared by several keys, so nothing may write to it.
var NumericComparisons = map[string]string{
	">=": "at least",
	"<=": "at most",
	">":  "more than",
	"<":  "less than",
	"=":  "exactly",
	"..": "range",
}

var ExpansionDescriptions = map[string]map[string]string{
	"date": {
		">":  "after",
		"<":  "before",
		">=": "on or after",
		"<=": "on or before",
		"=":  "exactly",
		"..": "range",
	},
	"pages": NumericComparisons,
	"size": {
		">=": "at least (bytes; suffix KB/MB/GB)",
		"<=": "at most",
		">":  "more than",
		"<":  "less than",
		"=":  "exactly",
		"..": "range",
	},
	"tagcount": NumericComparisons,
	"id":       NumericComparisons,
	"duration": {
		">=": "at least N seconds",
		"<=": "at most N seconds",
		">":  "longer than",
		"<":  "shorter than",
		"=":  "exactly N seconds",
		"..": "range",
	},
	"via": {
		"ingest":   "watcher or sync",
		"upload":   "web upload form",
		"extract":  "page extracted in the reader",
		"generate": "archive built from a collection",
	},
	"tagged": {
		"user": "added by hand",
	},
	"sort": {
		"created":    "file creation time, newest first (:asc for oldest; unknown files last)",
		"newest":     "date added, newest first (:asc for oldest)",
		"modified":   "file modification time, newest first (:asc for oldest; unknown files last)",
		"filesize":   "largest first (:asc for smallest)",
		"resolution": "largest pixel count first (:asc for smallest; unknown sizes last)",
		"width":      "widest first (:asc for narrowest; unknown widths last)",
		"height":     "tallest first (:asc for shortest; unknown heights last)",
		"color":      "dominant thumbnail colour, red to pink (:desc reverses the colours; neutral and unknown last)",
		"filename":   "name A to Z, ignoring case and folders (:desc for Z to A)",
		"tagcount":   "most tags first (:asc for fewest)",
		"order":      "collection order (:desc for last to first)",
		"random":     "shuffled",
		"similarity": "closest first, with similar:",
		"id":         "highest id first (:asc for lowest)",
	},
}
