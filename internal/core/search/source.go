package search

import "github.com/monbooru/monbooru/internal/core/db"

type Source struct {
	DB              *db.DB
	Tallies         *Tallies
	Cache           *AdjacencyCache
	Ext             Ext
	heldTalliesOnly bool
}

// Ext is the app's own part of a search: the keys it registers read it,
// and Key tells apart the cached lists it changes.
type Ext interface{ Key() string }

func (src Source) extKey() string {
	if src.Ext == nil {
		return ""
	}
	return src.Ext.Key()
}
