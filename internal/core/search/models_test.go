package search

import "testing"

func TestSavedSearchHRef(t *testing.T) {
	tests := []struct {
		name string
		in   SavedSearch
		want string
	}{
		{"query only", SavedSearch{Query: "1girl"}, "/?q=1girl"},
		{"empty query", SavedSearch{}, "/?q="},
		{"escapes reserved runes", SavedSearch{Query: `cat:artist "a b"&c`}, "/?q=cat%3Aartist+%22a+b%22%26c"},
		{"full shape", SavedSearch{Query: "1girl", Sort: "random", Order: "asc", Seed: "42"},
			"/?q=1girl&sort=random&order=asc&seed=42"},
		{"sort without order", SavedSearch{Query: "a", Sort: "filesize"}, "/?q=a&sort=filesize"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.HRef(); got != tt.want {
				t.Errorf("HRef() = %q, want %q", got, tt.want)
			}
		})
	}
}
