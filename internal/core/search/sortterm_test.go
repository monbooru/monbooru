package search

import (
	"slices"
	"testing"
)

func TestResolveSort(t *testing.T) {
	for _, tc := range []struct {
		name, query, sort, order string
		wantSort, wantOrder      string
	}{
		{"no term keeps what is beside it", "cat", "filesize", "asc", "filesize", "asc"},
		{"no term and nothing beside", "cat", "", "", "", ""},
		{"a term takes its own direction", "cat sort:filesize", "newest", "asc", "filesize", "desc"},
		{"collection order reads forwards", "sort:order", "", "", "order", "asc"},
		{"file created", "sort:created", "", "", "created", "desc"},
		{"file modified", "sort:modified", "", "", "modified", "desc"},
		{"resolution", "sort:resolution", "", "", "resolution", "desc"},
		{"width", "sort:width", "", "", "width", "desc"},
		{"height", "sort:height", "", "", "height", "desc"},
		{"color", "sort:color", "", "", "color", "asc"},
		{"filename", "sort:filename", "", "", "filename", "asc"},
		{"tag count", "sort:tagcount", "", "", "tagcount", "desc"},
		{"direction after a colon", "sort:filesize:asc", "", "", "filesize", "asc"},
		{"direction after an underscore", "sort:filesize_asc", "", "", "filesize", "asc"},
		{"case", "Sort:FileSize:ASC", "", "", "filesize", "asc"},
		{"the last one counts", "sort:filesize cat sort:id:asc", "", "", "id", "asc"},
		{"inside a group", "( cat sort:filesize ) OR dog", "", "", "filesize", "desc"},
		{"negated", "-sort:filesize", "newest", "desc", "newest", "desc"},
		{"negated with NOT", "NOT sort:filesize", "newest", "desc", "newest", "desc"},
		{"unknown", "sort:score", "newest", "desc", "newest", "desc"},
		{"quoted is a tag", `"sort:filesize"`, "newest", "desc", "newest", "desc"},
		{"plugin data", "sort:data:Quality.score:asc", "", "", "data:Quality.score", "asc"},
		{"plugin key ending in a direction", "sort:data:quality.rank_asc", "", "", "data:quality.rank_asc", "desc"},
		{"plugin data without a key", "sort:data:quality", "newest", "desc", "newest", "desc"},
		{"the other name", "cat order:filesize_asc", "", "", "filesize", "asc"},
		{"either name, the last one counts", "sort:id order:random", "", "", "random", "desc"},
		{"a tag of a category named order", "order:chaos", "newest", "desc", "newest", "desc"},
		{"a direction alone", "sort:asc", "newest", "desc", "newest", "desc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if s, o := ResolveSort(tc.query, tc.sort, tc.order); s != tc.wantSort || o != tc.wantOrder {
				t.Errorf("ResolveSort(%q, %q, %q) = %q, %q; want %q, %q", tc.query, tc.sort, tc.order, s, o, tc.wantSort, tc.wantOrder)
			}
		})
	}
}

func TestParse_ASortTermLeavesTheExpression(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"sort:filesize", ""},
		{"cat sort:filesize", "cat"},
		{"sort:filesize cat", "cat"},
		{"cat OR dog sort:filesize", "cat OR dog"},
		{"cat OR sort:random dog", "cat OR dog"},
		{"( cat sort:id ) OR dog sort:random", "( cat ) OR dog"},
		{"cat - sort:filesize", "cat -"},
		{"cat order:random", "cat"},
		{"-sort:filesize", ""},
		{"cat -sort:filesize", "cat"},
		{"cat OR NOT sort:filesize:asc", "cat"},
		{`cat sort:"filesize"`, "cat"},
	} {
		if got, want := Parse(tc.in), Parse(tc.want); got != want {
			t.Errorf("Parse(%q) = %#v, want %#v", tc.in, got, want)
		}
	}
}

func TestUnreadable_Sort(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"cat sort:filesize:asc", nil},
		{"cat -sort:filesize", []string{"sort:filesize"}},
		{"cat OR sort:filesize", []string{"nothing after OR"}},
		{"( sort:filesize )", []string{"empty ( )"}},
	} {
		if got := Unreadable(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("Unreadable(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func BenchmarkResolveSort(b *testing.B) {
	for name, q := range map[string]string{"none": "1girl solo -monochrome", "term": "1girl solo sort:filesize:asc"} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				ResolveSort(q, "newest", "desc")
				Parse(q)
			}
		})
	}
}

func TestWithoutSort(t *testing.T) {
	for in, want := range map[string]string{
		`folder:"a b" sort:filesize`:     `folder:"a b"`,
		"sort:filesize":                  "",
		"-cat ( a OR b ) sort:id -( c )": "-cat ( a OR b ) -( c )",
		"  cat   dog ":                   "  cat   dog ",
		"cat -sort:filesize":             "cat -sort:filesize",
		"cat order:id order:chaos":       "cat order:chaos",
	} {
		if got := WithoutSort(in); got != want {
			t.Errorf("WithoutSort(%q) = %q, want %q", in, got, want)
		}
	}
}
