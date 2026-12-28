package search

import "strings"

type RelationPresence struct {
	Dup        bool
	Alt        bool
	Version    bool
	Derivative bool
	Series     bool
}

const (
	relDupMemberExists = "EXISTS (SELECT 1 FROM dup_group_members m WHERE m.image_id = i.id)"
	relAltMemberExists = "EXISTS (SELECT 1 FROM alt_group_members m WHERE m.image_id = i.id)"
	relVersionExists   = "EXISTS (SELECT 1 FROM version_edges v WHERE v.child_image_id = i.id OR v.parent_image_id = i.id)"
	relSeriesCarrier   = "i.series IS NOT NULL AND i.series != ''"
)

func (b *WhereBuilder) buildRelationFilter(e FilterExpr) string {
	val := strings.ToLower(strings.TrimSpace(e.Val))
	b.resolveRelationPresence()
	switch val {
	case "duplicate":
		return gated(b.RelPresence.Dup, relDupMemberExists)
	case "original":
		return gated(b.RelPresence.Dup, "EXISTS (SELECT 1 FROM dup_groups g WHERE g.original_image_id = i.id)")
	case "alternate":
		return gated(b.RelPresence.Alt, relAltMemberExists)
	case "version":
		return gated(b.RelPresence.Version, relVersionExists)
	case "derivative":
		return gated(b.RelPresence.Derivative, "EXISTS (SELECT 1 FROM derivative_edges d WHERE d.derivative_image_id = i.id)")
	case "source":
		return gated(b.RelPresence.Derivative, "EXISTS (SELECT 1 FROM derivative_edges d WHERE d.source_image_id = i.id)")
	case "collection":
		return gated(b.RelPresence.Series, relSeriesCarrier)
	case "any":
		return b.relationAnyClauseForPresence()
	case "none":
		return b.relationNoneClauseForPresence()
	}
	return "1=0"
}

func gated(present bool, clause string) string {
	if !present {
		return "1=0"
	}
	return clause
}

// An empty relation source makes its predicate constant, so it is emitted
// as 1=0 or 1=1 instead of a per-row test.
func (b *WhereBuilder) resolveRelationPresence() {
	if b.RelPresenceResolved {
		return
	}
	b.RelPresenceResolved = true
	if b.Db == nil {
		return
	}
	probe := func(query string) bool {
		var has int
		if err := b.Db.Read.QueryRow(query).Scan(&has); err != nil {
			// On error assume rows: the full predicate is slow but correct.
			return true
		}
		return has > 0
	}
	b.RelPresence = RelationPresence{
		Dup:        probe(`SELECT EXISTS (SELECT 1 FROM dup_group_members)`),
		Alt:        probe(`SELECT EXISTS (SELECT 1 FROM alt_group_members)`),
		Version:    probe(`SELECT EXISTS (SELECT 1 FROM version_edges)`),
		Derivative: probe(`SELECT EXISTS (SELECT 1 FROM derivative_edges)`),
		Series:     probe(`SELECT EXISTS (SELECT 1 FROM images WHERE series IS NOT NULL AND series != '' LIMIT 1)`),
	}
}

func (b *WhereBuilder) relationAnyClauseForPresence() string {
	p := &b.RelPresence
	var parts []string
	for _, c := range []struct {
		on     bool
		clause string
	}{
		{p.Dup, relDupMemberExists},
		{p.Alt, relAltMemberExists},
		{p.Version, relVersionExists},
		{p.Derivative, "EXISTS (SELECT 1 FROM derivative_edges d WHERE d.derivative_image_id = i.id OR d.source_image_id = i.id)"},
		{p.Series, "(" + relSeriesCarrier + ")"},
	} {
		if c.on {
			parts = append(parts, c.clause)
		}
	}
	if len(parts) == 0 {
		return "1=0"
	}
	if len(parts) == 1 {
		return parts[0]
	}
	// Parenthesised: the caller ANDs the visible guard on, and AND binds
	// tighter than OR.
	return "(" + strings.Join(parts, " OR ") + ")"
}

func (b *WhereBuilder) relationNoneClauseForPresence() string {
	p := &b.RelPresence
	var unions []string
	for _, c := range []struct {
		on      bool
		selects []string
	}{
		{p.Dup, []string{"SELECT image_id FROM dup_group_members"}},
		{p.Alt, []string{"SELECT image_id FROM alt_group_members"}},
		{p.Version, []string{"SELECT child_image_id FROM version_edges", "SELECT parent_image_id FROM version_edges"}},
		{p.Derivative, []string{"SELECT derivative_image_id FROM derivative_edges", "SELECT source_image_id FROM derivative_edges"}},
	} {
		if c.on {
			unions = append(unions, c.selects...)
		}
	}
	if !p.Series && len(unions) == 0 {
		return "1=1"
	}
	// Inside the NOT IN the carriers come off the partial idx_images_series;
	// tested per row, every visible image's series would be read.
	if p.Series {
		unions = append(unions, "SELECT id FROM images WHERE series IS NOT NULL AND series != ''")
	}
	return "i.id NOT IN (\n\t\t" + strings.Join(unions, "\n\t\tUNION ") + "\n\t)"
}
