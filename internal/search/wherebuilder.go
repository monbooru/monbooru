package search

import (
	"slices"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/lookup"
	"github.com/monbooru/monbooru/internal/metadata"
	"github.com/monbooru/monbooru/internal/upgrade"
)

// Uncorrelated: an EXISTS would probe the metadata tables once per
// visible image, where this scans the much smaller metadata tables once.
func dualMetadataLike(b *search.WhereBuilder, sdCol, comfyCol, val string) string {
	if val == "" {
		return "1=0"
	}
	pat := "%" + db.EscapeLike(val) + "%"
	b.Args = append(b.Args, pat, pat)
	return `(i.id IN (SELECT image_id FROM sd_metadata WHERE ` + sdCol + ` LIKE ? ESCAPE '\')` +
		` OR i.id IN (SELECT image_id FROM comfyui_metadata WHERE ` + comfyCol + ` LIKE ? ESCAPE '\'))`
}

func dual(sdCol, comfyCol string) func(*search.WhereBuilder, search.FilterExpr) string {
	return func(b *search.WhereBuilder, e search.FilterExpr) string {
		return dualMetadataLike(b, sdCol, comfyCol, e.Val)
	}
}

func aiParts(val string) []string {
	var parts []string
	for _, p := range strings.Split(strings.ToLower(val), ",") {
		p = strings.TrimSpace(p)
		if p == "sd" {
			p = "a1111"
		}
		if p != "" && !slices.Contains(parts, p) {
			parts = append(parts, p)
		}
	}
	return parts
}

func buildAIFilter(b *search.WhereBuilder, e search.FilterExpr) string {
	parts := aiParts(e.Val)
	switch len(parts) {
	case 0:
		return "1=0"
	case 1:
		return aiClause(b, parts[0])
	}
	clauses := make([]string, len(parts))
	for i, p := range parts {
		clauses[i] = aiClause(b, p)
	}
	return "(" + strings.Join(clauses, " OR ") + ")"
}

// none never shares source_type with a tool, so it takes the equality that
// can seek idx_images_source_type_visible; the four LIKEs can't use an index.
// val is lowercased so ai:NONE takes the branch the index hint assumes.
func aiClause(b *search.WhereBuilder, val string) string {
	if val == "any" {
		// Literals so the seek keeps the index. A new models.SourceType*
		// must be added here, in aiValueMatches and in searchkw's ai entry
		// by hand.
		return "(i.source_type = 'a1111' OR i.source_type = 'comfyui' OR i.source_type = 'a1111,comfyui')"
	}
	if val == "none" {
		return "i.source_type = 'none'"
	}
	esc := db.EscapeLike(val)
	b.Args = append(b.Args, val, "%,"+esc, esc+",%", "%,"+esc+",%")
	return `(i.source_type = ? OR i.source_type LIKE ? ESCAPE '\' OR i.source_type LIKE ? ESCAPE '\' OR i.source_type LIKE ? ESCAPE '\')`
}

// aiValueMatches must accept exactly what aiClause's SQL does.
func aiValueMatches(sourceType, val string) bool {
	switch val {
	case "any":
		return sourceType == "a1111" || sourceType == "comfyui" || sourceType == "a1111,comfyui"
	case "none":
		return sourceType == "none"
	}
	return sourceType == val ||
		strings.HasPrefix(sourceType, val+",") ||
		strings.HasSuffix(sourceType, ","+val) ||
		strings.Contains(sourceType, ","+val+",")
}

// Uncorrelated on purpose: an EXISTS would probe image_sources once per
// visible image however few origins exist; the IN seeks
// idx_image_sources_site once.
func buildSourceFilter(b *search.WhereBuilder, e search.FilterExpr) string {
	switch strings.ToLower(e.Val) {
	case "", "none":
		return "i.id NOT IN (SELECT image_id FROM image_sources)"
	case "any":
		return "i.id IN (SELECT image_id FROM image_sources)"
	}
	b.Args = append(b.Args, e.Val)
	return "i.id IN (SELECT image_id FROM image_sources WHERE site = ? COLLATE NOCASE)"
}

// sourceurl: without a * is a prefix; with one it is a glob over the
// whole key, still seeking the literal start before the first *.
func buildSourceURLFilter(b *search.WhereBuilder, e search.FilterExpr) string {
	key := sourceURLKey(strings.TrimSpace(e.Val))
	if strings.Trim(key, "*") == "" {
		return "1=0"
	}
	stem, _, glob := strings.Cut(key, "*")
	var preds []string
	if stem != "" {
		b.Args = append(b.Args, stem, stem+search.PrefixCeil)
		preds = append(preds, "key >= ? AND key < ?")
	}
	if glob {
		b.Args = append(b.Args, search.GlobPattern(key))
		preds = append(preds, `key LIKE ? ESCAPE '\'`)
	}
	return "i.id IN (SELECT image_id FROM image_source_urls WHERE " + strings.Join(preds, " AND ") + ")"
}

// sourceURLKey is the key image_source_urls stores for a URL: past its
// scheme and a leading www.
func sourceURLKey(s string) string {
	for _, scheme := range []string{"https://", "http://"} {
		if len(s) >= len(scheme) && strings.EqualFold(s[:len(scheme)], scheme) {
			s = s[len(scheme):]
			break
		}
	}
	if len(s) >= 4 && strings.EqualFold(s[:4], "www.") {
		s = s[4:]
	}
	return s
}

// IN, not EXISTS: the IN seeks the seed indexes, where an EXISTS walks
// images and probes each metadata table by image_id.
func buildSeedFilter(b *search.WhereBuilder, e search.FilterExpr) string {
	seed, ok := metadata.ParseSeed(strings.TrimSpace(e.Val))
	if !ok {
		return "1=0"
	}
	b.Args = append(b.Args, seed, seed)
	return "(i.id IN (SELECT image_id FROM sd_metadata WHERE seed = ?) OR i.id IN (SELECT image_id FROM comfyui_metadata WHERE seed = ?))"
}

func buildLookupFilter(b *search.WhereBuilder, e search.FilterExpr) string {
	switch strings.ToLower(e.Val) {
	case "never":
		return `NOT EXISTS (SELECT 1 FROM image_lookups l WHERE l.image_id = i.id)`
	case "due":
		// The opt-in is per backend, so each half carries its own
		// candidate clause.
		var halves []string
		for _, backend := range appExt(b).LookupBackends {
			due, args := lookup.DueClause(backend, time.Now())
			b.Args = append(b.Args, args...)
			halves = append(halves, "("+lookup.CandidateClause(backend)+" AND ("+due+"))")
		}
		if len(halves) == 0 {
			return "1=0"
		}
		return "(" + strings.Join(halves, " OR ") + ")"
	case "missed":
		return `EXISTS (SELECT 1 FROM image_lookups l WHERE l.image_id = i.id
		          AND l.last_result = 'miss' AND l.next_due_at IS NOT NULL)`
	case "exhausted":
		return `EXISTS (SELECT 1 FROM image_lookups l WHERE l.image_id = i.id
		          AND l.backend = 'booru' AND l.last_result = 'miss' AND l.next_due_at IS NULL)`
	case "off":
		// Either backend: half an opt-out still counts.
		return "(i.scheduled_lookup = 0 OR i.scheduled_lookup_ptr = 0)"
	}
	return "1=0"
}

// Uncorrelated so idx_image_sources_upgradable is sought once rather than
// probed per visible image.
func buildUpgradeFilter(b *search.WhereBuilder, e search.FilterExpr) string {
	candidates := "SELECT s.image_id FROM image_sources s WHERE " + upgrade.CandidateWhere("s")
	switch strings.ToLower(e.Val) {
	case "", "any":
		return "i.id IN (" + candidates + ")"
	case "none":
		return "i.id NOT IN (" + candidates + ")"
	case "unknown":
		// A candidate without an md5 claim is already an offer, not a
		// question a refresh would answer.
		return `(i.id IN (SELECT s.image_id FROM image_sources s WHERE s.url <> '' AND s.md5 = '')
		         AND i.id NOT IN (SELECT s.image_id FROM image_sources s WHERE s.url <> '' AND s.md5 <> '')
		         AND i.id NOT IN (` + candidates + `))`
	case "kept":
		return "i.id IN (SELECT s.image_id FROM image_sources s WHERE s.upgrade_kept = 1)"
	case "sample":
		return sampleSuspects(b, candidates)
	case "bigger":
		return `i.id IN (SELECT s.image_id FROM image_sources s JOIN images im ON im.id = s.image_id
		                 WHERE ` + upgrade.CandidateWhere("s") + `
		                   AND ((s.post_width > 0 AND s.post_height > 0 AND im.width > 0 AND im.height > 0
		                         AND s.post_width * s.post_height > im.width * im.height)
		                     OR ((s.post_width = 0 OR s.post_height = 0) AND s.post_size > im.file_size)))`
	}
	b.Args = append(b.Args, e.Val)
	return "i.id IN (" + candidates + " AND s.site = ? COLLATE NOCASE)"
}

// The booru sample prefix, pixiv's resized master, and the suffixes
// scaled or small variants are served under.
var samplePatterns = []string{`sample\_%`, `%\_master1200%`, `%-scaled%`, `%:small%`, `%:medium%`, `%preview%`}

// A suspicion, never a verdict, so it must not feed upgrade:any. 850 and
// 1200 are the edges previews are cut to.
func sampleSuspects(b *search.WhereBuilder, candidates string) string {
	names := make([]string, 0, len(samplePatterns))
	for _, p := range samplePatterns {
		b.Args = append(b.Args, p)
		names = append(names, `i.basename_lower LIKE ? ESCAPE '\'`)
	}
	return `(i.id IN (SELECT s.image_id FROM image_sources s WHERE s.url <> '')
	         AND i.id NOT IN (SELECT s.image_id FROM image_sources s WHERE s.md5_match = 'match')
	         AND i.id NOT IN (` + candidates + `)
	         AND ((` + strings.Join(names, " OR ") + `)
	              OR i.width = 850 OR i.width = 1200 OR i.height = 1200))`
}

func buildGeneratedFilter(b *search.WhereBuilder, e search.FilterExpr) string {
	b.Args = append(b.Args, e.Val, e.Val)
	sm := b.ImageIDExists("sd_metadata sm", "sm", "sm.generation_hash = ?", false)
	cm := b.ImageIDExists("comfyui_metadata cm", "cm", "cm.generation_hash = ?", false)
	return "(" + sm + " OR " + cm + ")"
}
