package api

import (
	"net/http/httptest"
	"testing"
)

func TestParsePage(t *testing.T) {
	for _, tc := range []struct {
		name, query         string
		maxLimit            int
		wantOffset, wantLim int
	}{
		{"page and limit", "?page=3&limit=20", 200, 40, 20},
		{"defaults", "", 200, 0, 40},
		{"a default over the cap is held to it", "", 30, 0, 30},
		{"limit capped", "?limit=9999", 100, 0, 100},
		{"page_size alias", "?page=2&page_size=50", 200, 50, 50},
		{"limit wins over page_size", "?limit=20&page_size=50", 200, 0, 20},
		{"invalid values fall back to the defaults", "?page=bad&limit=also_bad", 200, 0, 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offset, limit := ParsePage(httptest.NewRequest("GET", "/"+tc.query, nil), 40, tc.maxLimit)
			if offset != tc.wantOffset {
				t.Errorf("offset = %d, want %d", offset, tc.wantOffset)
			}
			if limit != tc.wantLim {
				t.Errorf("limit = %d, want %d", limit, tc.wantLim)
			}
		})
	}
}
