package web

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
)

// Deeper chains render at this level: the column is too narrow for more.
const maxTagDepth = 3

type TagSidebarRow struct {
	tags.ImageTag
	Depth      int
	Marker     string
	MarkerKind string
	MarkerHint string
	NameHint   string
	Source     string
	Orphaned   bool
	RemoveURL  string
	// The parents on the image that imply the row, when it is listed in
	// its own category rather than under them.
	ImpliedBy string
}

// An implied row goes with its parent, so it gets a button only once orphaned.
func (r TagSidebarRow) Removable() bool { return !r.IsImplied || r.Orphaned }

type tagSidebarSection struct {
	Name         string
	Color        string
	Rows         []TagSidebarRow
	DeleteURL    string
	DeleteCount  int
	DeleteShared int
}

const (
	TagModeCategory = "category"
	TagModeSource   = "source"
)

const tagModeKey = "tag_mode"

const (
	ImpliedNested = "nested"
	ImpliedOwn    = "own"
)

const impliedModeKey = "implied_mode"

const (
	TagSortName       = "name"
	TagSortConfidence = "confidence"
)

const tagSortKey = "tag_sort"

type TagSidebar struct {
	ImageID    int64
	Sections   []tagSidebarSection
	StaleCount int
	Mode       string
	Implied    string
	Sort       string
	HasImplied bool
}

type viewPref struct{ cookie, def, alt string }

var (
	TagModePref     = viewPref{cookie: tagModeKey, def: TagModeCategory, alt: TagModeSource}
	ImpliedModePref = viewPref{cookie: impliedModeKey, def: ImpliedNested, alt: ImpliedOwn}
	TagSortPref     = viewPref{cookie: tagSortKey, def: TagSortName, alt: TagSortConfidence}
)

// Pref is p with its cookie under the app's name.
func (s *Library[C]) Pref(p viewPref) viewPref {
	p.cookie = s.cookie(p.cookie)
	return p
}

func (p viewPref) normalize(v string) string {
	if v == p.alt {
		return p.alt
	}
	return p.def
}

func (p viewPref) Read(r *http.Request) string { return p.normalize(session.FromCookie(r, p.cookie)) }

func (p viewPref) Write(w http.ResponseWriter, r *http.Request, mode string) {
	if mode == p.alt {
		setPrefCookie(w, r, p.cookie, p.alt)
		return
	}
	setPrefCookie(w, r, p.cookie, "")
}

func (p viewPref) resolve(w http.ResponseWriter, r *http.Request, param string) string {
	requested := r.URL.Query().Get(param)
	if requested == "" {
		return p.Read(r)
	}
	mode := p.normalize(requested)
	p.Write(w, r, mode)
	return mode
}

func (s *Library[C]) BuildTagSidebar(imageID int64, mode, impliedMode, sortMode string, imageTags []tags.ImageTag) TagSidebar {
	sortMode = TagSortPref.normalize(sortMode)
	sb := TagSidebar{ImageID: imageID, Mode: mode, Implied: impliedMode, Sort: sortMode}
	if len(imageTags) == 0 {
		return sb
	}
	ledger, err := s.TagSvc().TagSourcesForImage(imageID)
	if err != nil {
		logx.Warnf("TagSourcesForImage(%d): %v", imageID, err)
	}
	taggerNames := DistinctTaggerNames(imageTags, true)
	aliases := s.aliasNames(imageTags)

	rows := make(map[int64]TagSidebarRow, len(imageTags))
	for _, t := range imageTags {
		r := TagSidebarRow{
			ImageTag:  t,
			NameHint:  nameHint(t.TagName, aliases[t.TagID]),
			Source:    rowSource(t),
			RemoveURL: fmt.Sprintf("/images/%d/tags/%d", imageID, t.TagID),
		}
		annotateTagRow(&r, ledger[t.TagID], taggerNames)
		if t.Stale {
			sb.StaleCount++
		}
		sb.HasImplied = sb.HasImplied || t.IsImplied
		rows[t.TagID] = r
	}
	implied := s.impliedUnder(imageTags)
	if mode == TagModeSource {
		sb.Sections = groupTagRowsBySource(imageID, imageTags, rows, implied, ledger, taggerNames, sortMode)
	} else {
		sb.Sections = groupTagRowsByCategory(imageID, imageTags, rows, implied, impliedMode == ImpliedOwn, sortMode)
	}
	return sb
}

// A tag several sources vouch for lists under each, so its xN marker goes.
func groupTagRowsBySource(imageID int64, imageTags []tags.ImageTag,
	rows map[int64]TagSidebarRow, implied map[int64][]int64,
	ledger map[int64][]tags.TagSource, taggerNames []string, sortMode string) []tagSidebarSection {

	byLabel := map[string][]tags.ImageTag{}
	shared := map[string]int{}
	for _, t := range imageTags {
		if t.IsImplied {
			continue
		}
		labels := ledger[t.TagID]
		if len(labels) == 0 {
			// The ledger backfill's rule, which the withdrawal SQL shares.
			fallback := cmp.Or(t.TaggerName, "user")
			byLabel[fallback] = append(byLabel[fallback], t)
			continue
		}
		for _, src := range labels {
			byLabel[src.Source] = append(byLabel[src.Source], t)
			if len(labels) > 1 {
				shared[src.Source]++
			}
		}
	}

	names := slices.SortedFunc(maps.Keys(byLabel), func(a, b string) int {
		if ra, rb := rankSource(a, taggerNames), rankSource(b, taggerNames); ra != rb {
			return cmp.Compare(ra, rb)
		}
		return strings.Compare(a, b)
	})

	out := make([]tagSidebarSection, 0, len(names))
	for _, name := range names {
		group := byLabel[name]
		sortTagList(group, sortMode)
		section := tagSidebarSection{
			Name:         name,
			DeleteCount:  len(group),
			DeleteShared: shared[name],
		}
		for _, t := range group {
			row := rows[t.TagID]
			if row.MarkerKind == "sources" {
				row.Marker, row.MarkerKind = "", ""
			}
			row.RemoveURL = fmt.Sprintf("/images/%d/source-contribution?source=%s&tag=%d",
				imageID, url.QueryEscape(name), t.TagID)
			section.Rows = append(section.Rows, row)
			section.Rows = append(section.Rows, nestImplied(nil, t.TagID, 1, rows, implied, map[int64]bool{})...)
		}
		if section.DeleteCount > 0 {
			section.DeleteURL = fmt.Sprintf("/images/%d/source-contribution?source=%s", imageID, url.QueryEscape(name))
		}
		out = append(out, section)
	}
	if orphans := orphanedImplied(imageTags, implied); len(orphans) > 0 {
		sortTagList(orphans, sortMode)
		section := tagSidebarSection{Name: "implied"}
		for _, t := range orphans {
			row := rows[t.TagID]
			row.Orphaned = true
			section.Rows = append(section.Rows, row)
		}
		out = append(out, section)
	}
	return out
}

func rankSource(name string, taggerNames []string) int {
	switch {
	case name == "user":
		return 0
	case slices.Contains(taggerNames, name):
		return 2
	default:
		return 1
	}
}

func nameHint(name, aliases string) string {
	if aliases == "" {
		return name
	}
	return name + "\naliases: " + aliases
}

func rowSource(t tags.ImageTag) string {
	switch {
	case t.IsImplied:
		return "implied"
	case t.IsAuto:
		return "auto"
	case t.TaggerName != "":
		return t.TaggerName
	default:
		return "user"
	}
}

func annotateTagRow(r *TagSidebarRow, sources []tags.TagSource, taggerNames []string) {
	r.MarkerHint = sourceHint(sources, r.TaggerName, r.Confidence)
	switch {
	case r.Stale:
		r.Marker, r.MarkerKind = "stale", "stale"
	case autoOnly(r.ImageTag, sources, taggerNames) && r.Confidence != nil:
		r.Marker, r.MarkerKind = strconv.Itoa(int(*r.Confidence*100))+"%", "conf"
	case len(sources) > 1:
		r.Marker, r.MarkerKind = "x"+strconv.Itoa(len(sources)), "sources"
	}
}

func autoOnly(t tags.ImageTag, sources []tags.TagSource, taggerNames []string) bool {
	return t.IsAuto && !slices.ContainsFunc(sources, func(src tags.TagSource) bool { return !slices.Contains(taggerNames, src.Source) })
}

func sourceHint(sources []tags.TagSource, taggerName string, confidence *float64) string {
	lines := make([]string, 0, len(sources))
	for _, src := range sources {
		line := src.Source
		// Ledger dates are ISO, backfilled ones space-separated; keep the date.
		if i := strings.IndexAny(src.CreatedAt, "T "); i > 0 {
			line += "  " + src.CreatedAt[:i]
		}
		if confidence != nil && src.Source == taggerName {
			line += fmt.Sprintf("  %d%%", int(*confidence*100))
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// own lists each implied row in its own category, naming the parents that
// imply it, instead of nesting it under them.
func groupTagRowsByCategory(imageID int64, imageTags []tags.ImageTag,
	rows map[int64]TagSidebarRow, implied map[int64][]int64, own bool, sortMode string) []tagSidebarSection {

	tops := make([]tags.ImageTag, 0, len(imageTags))
	for _, t := range imageTags {
		if !t.IsImplied {
			tops = append(tops, t)
		}
	}
	// Each parent lists its whole implied set, so a tag two parents imply
	// shows under both.
	subtrees := make(map[int64][]TagSidebarRow, len(tops))
	if own {
		justified := tags.JustifiedImplied(imageTags, implied)
		parents := impliedParents(rows, implied)
		for _, t := range imageTags {
			if t.IsImplied && justified[t.TagID] {
				r := rows[t.TagID]
				r.ImpliedBy = strings.Join(parents[t.TagID], ", ")
				r.NameHint += "\nimplied by " + r.ImpliedBy
				rows[t.TagID] = r
				tops = append(tops, t)
			}
		}
	} else {
		for _, t := range tops {
			subtrees[t.TagID] = nestImplied(nil, t.TagID, 1, rows, implied, map[int64]bool{})
		}
	}
	orphans := orphanedImplied(imageTags, implied)
	orphaned := make(map[int64]bool, len(orphans))
	for _, t := range orphans {
		orphaned[t.TagID] = true
	}
	tops = append(tops, orphans...)
	sortForDisplay(tops)
	if sortMode == TagSortConfidence {
		// Sections keep their category order; only the rows within each
		// category are ranked by confidence.
		for start := 0; start < len(tops); {
			category := tops[start].Category
			end := start + 1
			for end < len(tops) && tops[end].Category == category {
				end++
			}
			group := tops[start:end]
			sort.SliceStable(group, func(i, j int) bool {
				return tagConfidenceBefore(group[i], group[j])
			})
			start = end
		}
	}

	var out []tagSidebarSection
	for _, t := range tops {
		if len(out) == 0 || out[len(out)-1].Name != t.Category {
			out = append(out, tagSidebarSection{Name: t.Category, Color: t.Color})
		}
		section := &out[len(out)-1]
		row := rows[t.TagID]
		row.Orphaned = orphaned[t.TagID]
		section.Rows = append(section.Rows, row)
		section.Rows = append(section.Rows, subtrees[t.TagID]...)
		if !t.IsImplied {
			section.DeleteCount++
		}
	}
	for i := range out {
		if out[i].DeleteCount > 0 {
			out[i].DeleteURL = fmt.Sprintf("/images/%d/category-tags?cat=%s", imageID, url.QueryEscape(out[i].Name))
		}
	}
	return out
}

// Each grouping must list these, or the tag is on the image but not the page.
func orphanedImplied(imageTags []tags.ImageTag, implied map[int64][]int64) []tags.ImageTag {
	justified := tags.JustifiedImplied(imageTags, implied)
	var out []tags.ImageTag
	for _, t := range imageTags {
		if t.IsImplied && !justified[t.TagID] {
			out = append(out, t)
		}
	}
	return out
}

func impliedParents(rows map[int64]TagSidebarRow, implied map[int64][]int64) map[int64][]string {
	out := map[int64][]string{}
	for parentID, children := range implied {
		for _, childID := range children {
			out[childID] = append(out[childID], rows[parentID].TagName)
		}
	}
	for _, names := range out {
		sort.Slice(names, func(i, j int) bool { return item.NaturalLess(strings.ToLower(names[i]), strings.ToLower(names[j])) })
	}
	return out
}

func nestImplied(out []TagSidebarRow, parentID int64, depth int,
	rows map[int64]TagSidebarRow, implied map[int64][]int64, attached map[int64]bool) []TagSidebarRow {

	for _, childID := range implied[parentID] {
		if attached[childID] {
			continue
		}
		attached[childID] = true
		r := rows[childID]
		r.Depth = min(depth, maxTagDepth)
		r.NameHint += "\nimplied by " + rows[parentID].TagName
		out = append(out, r)
		out = nestImplied(out, childID, depth+1, rows, implied, attached)
	}
	return out
}

func sortForDisplay(list []tags.ImageTag) {
	sort.SliceStable(list, func(i, j int) bool {
		if pi, pj := list[i].CategoryPosition, list[j].CategoryPosition; pi != pj {
			return pi < pj
		}
		if list[i].Category != list[j].Category {
			return list[i].Category < list[j].Category
		}
		return item.NaturalLess(strings.ToLower(list[i].TagName), strings.ToLower(list[j].TagName))
	})
}

// sortTagList orders the rows inside one existing group. Confidence is
// highest first; a row without one follows every scored row, and equal
// keys fall back to the natural tag name.
func sortTagList(list []tags.ImageTag, sortMode string) {
	if sortMode != TagSortConfidence {
		sortForDisplay(list)
		return
	}
	sort.SliceStable(list, func(i, j int) bool {
		return tagConfidenceBefore(list[i], list[j])
	})
}

func tagConfidenceBefore(a, b tags.ImageTag) bool {
	switch {
	case a.Confidence != nil && b.Confidence == nil:
		return true
	case a.Confidence == nil && b.Confidence != nil:
		return false
	case a.Confidence != nil && *a.Confidence != *b.Confidence:
		return *a.Confidence > *b.Confidence
	}
	return item.NaturalLess(strings.ToLower(a.TagName), strings.ToLower(b.TagName))
}

func (s *Library[C]) aliasNames(imageTags []tags.ImageTag) map[int64]string {
	ids := make([]int64, 0, len(imageTags))
	for _, t := range imageTags {
		if !t.IsImplied {
			ids = append(ids, t.TagID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	byCanonical, err := s.TagSvc().AliasesForTagIDs(ids)
	if err != nil {
		logx.Warnf("AliasesForTagIDs: %v", err)
		return nil
	}
	out := make(map[int64]string, len(byCanonical))
	for id, list := range byCanonical {
		names := make([]string, len(list))
		for i, a := range list {
			names[i] = a.Name
		}
		sort.Strings(names)
		out[id] = strings.Join(names, ", ")
	}
	return out
}

func (s *Library[C]) impliedUnder(imageTags []tags.ImageTag) map[int64][]int64 {
	onImage := make(map[int64]bool, len(imageTags))
	ids := make([]int64, 0, len(imageTags))
	for _, t := range imageTags {
		onImage[t.TagID] = t.IsImplied
		ids = append(ids, t.TagID)
	}
	edges, err := s.TagSvc().ImplicationsForParents(ids)
	if err != nil {
		logx.Warnf("ImplicationsForParents: %v", err)
		return nil
	}
	out := make(map[int64][]int64, len(edges))
	for parent, list := range edges {
		for _, im := range list {
			if isImplied, ok := onImage[im.ImpliedID]; ok && isImplied {
				out[parent] = append(out[parent], im.ImpliedID)
			}
		}
	}
	return out
}
