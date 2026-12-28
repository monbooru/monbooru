package tags

import (
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
)

// AppSource attributes the meta tags the app derives from a file's own
// properties: its name.
func AppSource() string { return db.AppName() }

// MaxDerivedMetaTags bounds the tags an image nobody tagged can carry.
const MaxDerivedMetaTags = 14

type Tag struct {
	ID                     int64
	Name                   string
	CategoryID             int64
	CategoryName           string
	CategoryColor          string
	UsageCount             int
	IsAlias                bool
	CanonicalTagID         *int64
	CanonicalName          string // alias rows only, from the queries that join the canonical
	CanonicalCategoryName  string
	CanonicalCategoryColor string
	ViaAlias               string
	CreatedAt              time.Time
	Origin                 string    // creation provenance label; "" when not recorded
	LastUsedAt             time.Time // zero when never applied to an image
	Stale                  bool      // alias rows: the source's latest refresh no longer listed this spelling
	StaleUsage             int       // count of this tag's image_tags rows a source dropped (stale=1)
	FoldedInto             string    // corrected spelling on the folded-duplicates view; "" otherwise
	Rejected               bool      // a name mapped to nothing: every add path drops it
	RejectedDrops          int       // arrivals dropped since the reject
	Global                 bool
}

type TagCategory struct {
	ID        int64
	Name      string
	Color     string
	IsBuiltin bool
	Position  int
}

type ImageTag struct {
	ImageID          int64
	TagID            int64
	TagName          string
	Category         string
	Color            string
	CategoryPosition int
	UsageCount       int
	IsAuto           bool
	IsImplied        bool // row was fanned out from a parent tag's implication graph
	Confidence       *float64
	TaggerName       string // the auto-tagger or source that applied it; "" for a tag added by hand
	Stale            bool   // the attributed source's latest fetch no longer carried this tag
	CreatedAt        time.Time
}

// Adding ParentID to an image also adds ImpliedID as an implied row.
type Implication struct {
	ParentID             int64
	ImpliedID            int64
	ParentName           string
	ParentCategoryName   string
	ParentCategoryColor  string
	ImpliedName          string
	ImpliedCategoryName  string
	ImpliedCategoryColor string
	CreatedAt            time.Time
	Origin               string // creation provenance label; "" when not recorded
	Stale                bool   // the source's latest refresh no longer carried the edge
}
