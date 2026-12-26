package search

import (
	"net/url"
	"time"

	"github.com/monbooru/monbooru/internal/core/item"
)

type SavedSearch struct {
	ID        int64
	Name      string
	Query     string
	Sort      string
	Order     string
	Seed      string
	CreatedAt time.Time
}

// HRef must match the query parameters the gallery handler reads.
func (s SavedSearch) HRef() string {
	out := "/?q=" + url.QueryEscape(s.Query)
	if s.Sort != "" {
		out += "&sort=" + url.QueryEscape(s.Sort)
	}
	if s.Order != "" {
		out += "&order=" + url.QueryEscape(s.Order)
	}
	if s.Seed != "" {
		out += "&seed=" + url.QueryEscape(s.Seed)
	}
	return out
}

type SearchResult struct {
	Page         int
	Limit        int
	Total        int
	TotalUnknown bool
	Results      []item.Image
}
