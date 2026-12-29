package search

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
)

func TestParse(t *testing.T) {
	tag := func(name string) TagExpr { return TagExpr{Tag: name} }
	not := func(e Expr) NotExpr { return NotExpr{Expr: e} }
	filter := func(key, val string) FilterExpr { return FilterExpr{Key: key, Val: val} }
	for _, tc := range []struct {
		name, in string
		want     Expr
	}{
		{"BasicTag", "cute", tag("cute")},
		{"ImplicitAND", "a b", AndExpr{Left: tag("a"), Right: tag("b")}},
		{"OR", "cat OR dog", OrExpr{Left: tag("cat"), Right: tag("dog")}},
		{"NOT", "-blonde_hair", not(tag("blonde_hair"))},
		{"NOT_Keyword", "NOT blonde_hair", not(tag("blonde_hair"))},
		{"ORChain", "a OR b OR c", OrExpr{Left: OrExpr{Left: tag("a"), Right: tag("b")}, Right: tag("c")}},
		{"ORWithNegatedOperand", "1girl OR -solo", OrExpr{Left: tag("1girl"), Right: not(tag("solo"))}},
		{"NegatedOperandBeforeOR/-a OR b", "-a OR b", OrExpr{Left: not(tag("a")), Right: tag("b")}},
		{"NegatedOperandBeforeOR/NOT a OR b", "NOT a OR b", OrExpr{Left: not(tag("a")), Right: tag("b")}},
		{"NegatedOperandBeforeOR/-a OR -b", "-a OR -b", OrExpr{Left: not(tag("a")), Right: not(tag("b"))}},
		{"NegatedOperandBeforeOR/c -a OR b", "c -a OR b", OrExpr{Left: AndExpr{Left: tag("c"), Right: not(tag("a"))}, Right: tag("b")}},
		{"Precedence/AND over OR", "cat OR dog beach", OrExpr{Left: tag("cat"), Right: AndExpr{Left: tag("dog"), Right: tag("beach")}}},
		{"Precedence/AND keyword over OR", "a AND b OR c AND d", OrExpr{Left: AndExpr{Left: tag("a"), Right: tag("b")}, Right: AndExpr{Left: tag("c"), Right: tag("d")}}},
		{"Group/OR then AND", "( cat OR dog ) beach", AndExpr{Left: OrExpr{Left: tag("cat"), Right: tag("dog")}, Right: tag("beach")}},
		{"Group/two ORs", "( cat OR dog ) AND ( beach OR forest )", AndExpr{Left: OrExpr{Left: tag("cat"), Right: tag("dog")}, Right: OrExpr{Left: tag("beach"), Right: tag("forest")}}},
		{"Group/nested", "a OR ( b ( c OR d ) )", OrExpr{Left: tag("a"), Right: AndExpr{Left: tag("b"), Right: OrExpr{Left: tag("c"), Right: tag("d")}}}},
		{"Group/redundant", "( ( a ) )", tag("a")},
		{"Group/filters", "( artist:xyz OR artist:abc ) AND -rating:explicit", AndExpr{Left: OrExpr{Left: filter("artist", "xyz"), Right: filter("artist", "abc")}, Right: not(filter("rating", "explicit"))}},
		{"Group/tabs", "(\ta OR b\t)", OrExpr{Left: tag("a"), Right: tag("b")}},
		{"NegatedGroup/NOT", "NOT ( cat OR dog )", not(OrExpr{Left: tag("cat"), Right: tag("dog")})},
		{"NegatedGroup/-(", "-( cat OR dog )", not(OrExpr{Left: tag("cat"), Right: tag("dog")})},
		{"NegatedGroup/- (", "- ( cat OR dog )", not(OrExpr{Left: tag("cat"), Right: tag("dog")})},
		{"NegatedGroup/binds tighter than AND", "-( a b ) c", AndExpr{Left: not(AndExpr{Left: tag("a"), Right: tag("b")}), Right: tag("c")}},
		{"NegatedGroup/double", "NOT -( a )", not(not(tag("a")))},
		{"ParenInTag/whole", "saber_(fate)", tag("saber_(fate)")},
		{"ParenInTag/inside a group", "( saber_(fate) OR (cosplay) )", OrExpr{Left: tag("saber_(fate)"), Right: tag("(cosplay)")}},
		{"ParenInTag/negated", "-(cosplay)", not(tag("(cosplay)"))},
		{"ParenInTag/quoted", `"(" ")"`, AndExpr{Left: tag("("), Right: tag(")")}},
		{"LoneDashIsATag", "- a", AndExpr{Left: tag("-"), Right: tag("a")}},
		{"NOT_KeywordAtEnd", "a NOT", tag("a")},
		{"Recovery/unclosed", "( a OR b", OrExpr{Left: tag("a"), Right: tag("b")}},
		{"Recovery/unmatched", "a ) b", AndExpr{Left: tag("a"), Right: tag("b")}},
		{"Recovery/unmatched before OR", "a ) OR b", OrExpr{Left: tag("a"), Right: tag("b")}},
		{"Recovery/unmatched inside an OR", "x OR a ) b", OrExpr{Left: tag("x"), Right: AndExpr{Left: tag("a"), Right: tag("b")}}},
		{"Recovery/unmatched after a group", "( a ) ) OR b", OrExpr{Left: tag("a"), Right: tag("b")}},
		{"Recovery/empty group", "a ( ) b", AndExpr{Left: tag("a"), Right: tag("b")}},
		{"Recovery/negated empty group", "a -( )", tag("a")},
		{"Recovery/OR at group edges", "( OR a OR ) b", AndExpr{Left: tag("a"), Right: tag("b")}},
		{"Recovery/doubled OR", "a OR OR b", OrExpr{Left: tag("a"), Right: tag("b")}},
		{"Recovery/AND without a right side", "a AND OR b", OrExpr{Left: tag("a"), Right: tag("b")}},
		{"Recovery/OR without a right side", "a OR AND b", AndExpr{Left: tag("a"), Right: tag("b")}},
		{"Recovery/OR without a right side before a negation", "a OR AND -b", AndExpr{Left: tag("a"), Right: not(tag("b"))}},
		{"Recovery/OR without a right side in a chain", "a OR b OR AND c", OrExpr{Left: tag("a"), Right: AndExpr{Left: tag("b"), Right: tag("c")}}},
		{"Recovery/OR without either side", "OR AND -a", not(tag("a"))},
		{"Recovery/OR without a right side in a group", "( a OR AND b ) -c", AndExpr{Left: AndExpr{Left: tag("a"), Right: tag("b")}, Right: not(tag("c"))}},
		{"Recovery/unmatched after NOT", "NOT ) a", not(tag("a"))},
		{"NegatedOperandBeforeOR/NOT OR b", "NOT OR b", tag("b")},
		{"NegatedOperandBeforeOR/-a OR", "-a OR", not(tag("a"))},
		{"LeadingOR_DropsOperator", "OR 1girl", tag("1girl")},
		{"LeadingORChain_DropsOperators", "OR OR 1girl", tag("1girl")},
		{"AndKeyword_DropsOperator", "a AND b", AndExpr{Left: tag("a"), Right: tag("b")}},
		{"AndKeyword_CaseInsensitive/and", "a and b", AndExpr{Left: tag("a"), Right: tag("b")}},
		{"AndKeyword_CaseInsensitive/And", "a And b", AndExpr{Left: tag("a"), Right: tag("b")}},
		{"AndKeyword_CaseInsensitive/aNd", "a aNd b", AndExpr{Left: tag("a"), Right: tag("b")}},
		{"QuotedTag/underscore", `"long_hair"`, tag("long_hair")},
		{"QuotedTag/space", `"long hair"`, tag("long_hair")},
		{"QuotedTag/cased", `"Red Hair"`, tag("red_hair")},
		{"NegatedQuotedTag/underscore", `-"long_hair"`, not(tag("long_hair"))},
		{"NegatedQuotedTag/space", `-"long hair"`, not(tag("long_hair"))},
		{"QuotedTermWithAColonIsATag/re:zero", `"re:zero"`, tag("re:zero")},
		{"QuotedTermWithAColonIsATag/Re:Zero", `"Re:Zero"`, tag("re:zero")},
		{"QuotedTermWithAColonIsATag/source:code", `"source:code"`, tag("source:code")},
		{"QuotedTermWithAColonIsATag/artist:foo", `"artist:foo"`, tag("artist:foo")},
		{"Filters/plain", "fav:true", filter("fav", "true")},
		{"Filters/path value", "folder:2024/jan", filter("folder", "2024/jan")},
		{"Filters/escaped quote", `folder:"a\"b"`, filter("folder", `a"b`)},
		{"Filters/escaped backslash", `source:"a\\b"`, filter("source", `a\b`)},
		{"Filter_Inbox/true", "inbox:true", filter("inbox", "true")},
		{"Filter_Inbox/false", "inbox:false", filter("inbox", "false")},
		{"Filter_AI", "ai:sd", filter("ai", "sd")},
		{"Filter_Source", "source:my_label", filter("source", "my_label")},
		{"TagNormalized/folded", "Café", tag("café")},
		{"TagNormalized/quoted", `"red hair"`, tag("red_hair")},
		{"Filter_Type/image", "type:image", filter("type", "image")},
		{"Filter_Type/archive", "type:archive", filter("type", "archive")},
		{"Filter_Type/list", "type:image,archive", filter("type", "image,archive")},
		{"Filter_Collection", "collection:naruto", filter("collection", "naruto")},
		{"Filter_Pages/>=100", "pages:>=100", filter("pages", ">=100")},
		{"Filter_Pages/<200", "pages:<200", filter("pages", "<200")},
		{"Filter_Pages/=42", "pages:=42", filter("pages", "=42")},
		{"Filter_Pages/0", "pages:0", filter("pages", "0")},
		{"Wildcard_Prefix", "blue*", TagExpr{Tag: "blue", Wildcard: "prefix"}},
		{"Wildcard_Substring", "*blue*", TagExpr{Tag: "blue", Wildcard: "substring"}},
		{"Wildcard_Suffix", "*eyes", TagExpr{Tag: "eyes", Wildcard: "suffix"}},
		{"Empty", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Parse(tc.in); got != tc.want {
				t.Errorf("Parse(%q) = %#v, want %#v", tc.in, got, tc.want)
			}
		})
	}
}

func TestUnreadable_Grouping(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"( cat OR dog ) beach", nil},
		{"-( a ) NOT ( b )", nil},
		{"saber_(fate) (cosplay)", nil},
		{"( a OR b", []string{"unclosed ("}},
		{"( a OR b)", []string{"unclosed ("}},
		{"a )", []string{"unmatched )"}},
		{"a ) ) b", []string{"unmatched )"}},
		{"a ) OR b", []string{"unmatched )"}},
		{"a ( )", []string{"empty ( )"}},
		{"-(", []string{"unclosed (", "empty ( )"}},
		{"OR a", []string{"nothing before OR"}},
		{"a OR", []string{"nothing after OR"}},
		{"a OR OR b", []string{"nothing after OR"}},
		{"a OR AND b", []string{"nothing after OR"}},
		{"OR AND a", []string{"nothing before OR", "nothing after OR", "nothing before AND"}},
		{"( a OR ) b", []string{"nothing after OR"}},
		{"AND a", []string{"nothing before AND"}},
		{"a AND", []string{"nothing after AND"}},
		{"a NOT", []string{"nothing after NOT"}},
		{"NOT OR a", []string{"nothing after NOT", "nothing before OR"}},
		{`( "a b`, []string{"unterminated quote", "unclosed ("}},
		{"( width:>abc", []string{"unclosed (", "width:>abc"}},
	} {
		if got := Unreadable(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("Unreadable(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParse_ConsumesEveryToken(t *testing.T) {
	atoms := []string{"a", "c:d", "-a", "(", ")", "-(", "OR", "AND", "NOT"}
	var walk func(terms []string)
	walk = func(terms []string) {
		if len(terms) > 0 {
			q := strings.Join(terms, " ")
			p := newParser(tokenize(q))
			p.parseOr()
			if p.pos != len(p.tokens) {
				t.Errorf("%q: parser stopped at token %d of %d", q, p.pos, len(p.tokens))
			}
		}
		if len(terms) == 4 {
			return
		}
		for _, a := range atoms {
			walk(append(terms, a))
		}
	}
	walk(nil)
}

func TestParse_AHugeQueryStopsAtTheTokenCap(t *testing.T) {
	for _, unit := range []string{"-", "a ", "( "} {
		q := strings.Repeat(unit, 10<<20/len(unit))
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, problems := parse(q)
		runtime.ReadMemStats(&after)
		if !slices.Equal(problems, []string{"query too long"}) {
			t.Errorf("10 MiB of %q: problems %q, want query too long", unit, problems)
		}
		if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 {
			t.Errorf("10 MiB of %q: allocated %d KiB", unit, grew>>10)
		}
	}
}

func TestParse_QuoteAfterEqualsKeepsTheValueWhole(t *testing.T) {
	ipa := FilterExpr{Key: "comfyui", Val: "title=My IPA"}
	for _, tc := range []struct {
		in   string
		want Expr
	}{
		{`comfyui:title="My IPA"`, ipa},
		{`comfyui:"title=My IPA"`, ipa},
		{`comfyui:title="My IPA" solo`, AndExpr{Left: ipa, Right: TagExpr{Tag: "solo"}}},
		{`comfyui:title="a \"b\""`, FilterExpr{Key: "comfyui", Val: `title=a "b"`}},
	} {
		if got := Parse(tc.in); got != tc.want {
			t.Errorf("Parse(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
}

func TestQuoteTag_ReadsBackAsTheTag(t *testing.T) {
	for _, name := range []string{
		"@_@", "+_+", "._.", "...", "!", "+++", "+_-", ":+", ":)", ":(", ";)", ">:(", "$", "~_~", "-o-", "(o)_(o)", "or",
	} {
		if got := Parse(QuoteTag(name)); got != (TagExpr{Tag: name}) {
			t.Errorf("Parse(%s) = %#v, want the tag %q", QuoteTag(name), got, name)
		}
		if got := Parse("-" + QuoteTag(name)); got != (NotExpr{Expr: TagExpr{Tag: name}}) {
			t.Errorf("Parse(-%s) = %#v, want the tag %q negated", QuoteTag(name), got, name)
		}
		if got := Parse("general:" + name); got != (FilterExpr{Key: "general", Val: name}) {
			t.Errorf("Parse(general:%s) = %#v, want the general tag %q", name, got, name)
		}
	}
}

func TestQuoteValueRoundTrip(t *testing.T) {
	for _, label := range []string{
		`saga`,
		`Tom & Jerry's "Big" <Adventure>`,
		`back\slash`,
		`日本語コレクション`,
		`a "b" c`,
	} {
		q := `collection:"` + QuoteValue(label) + `"`
		e := Parse(q)
		f, ok := e.(FilterExpr)
		if !ok {
			t.Fatalf("label %q: expected FilterExpr, got %T", label, e)
		}
		if f.Key != "collection" || f.Val != label {
			t.Errorf("label %q round-tripped to {Key:%q Val:%q}", label, f.Key, f.Val)
		}
	}
}

func TestParse_Filter_Stale(t *testing.T) {
	for _, in := range []string{"stale:foo", "stale:any", "stale:none"} {
		e := Parse(in)
		if f, ok := e.(FilterExpr); !ok || f.Key != "stale" {
			t.Errorf("parse %q: got %#v, want FilterExpr{stale}", in, e)
		}
	}
}

func TestParse_BareWildcard_NoMatch(t *testing.T) {
	for _, in := range []string{"*", "**"} {
		e := Parse(in)
		tag, ok := e.(TagExpr)
		if !ok {
			t.Fatalf("expected TagExpr for %q, got %T", in, e)
		}
		if tag.Tag != "" || tag.Wildcard == "prefix" {
			t.Errorf("Parse(%q) = %+v, want empty literal-no-match", in, tag)
		}
	}
}

func TestCeilingWrapsLoneLiteral(t *testing.T) {
	for _, tc := range []struct {
		name string
		expr Expr
		want bool
	}{
		{"a lone tag", ApplyCeiling(TagExpr{Tag: "blue_eyes"}, "general"), true},
		{"a category-qualified tag", ApplyCeiling(FilterExpr{Key: "character", Val: "hatsune_miku"}, "general"), true},
		{"a category-qualified wildcard", ApplyCeiling(FilterExpr{Key: "character", Val: "hatsune*"}, "general"), false},
		{"a keyword", ApplyCeiling(FilterExpr{Key: "type", Val: "image"}, "general"), false},
		{"a wildcard", ApplyCeiling(TagExpr{Tag: "hair", Wildcard: "substring"}, "general"), false},
		{"an AND", ApplyCeiling(AndExpr{Left: TagExpr{Tag: "a"}, Right: TagExpr{Tag: "b"}}, "sensitive"), false},
		{"a filter", ApplyCeiling(FilterExpr{Key: "inbox", Val: "true"}, "general"), false},
		{"the ceiling alone", ApplyCeiling(nil, "general"), false},
		{"no ceiling", TagExpr{Tag: "blue_eyes"}, false},
	} {
		if got := ceilingWrapsLoneLiteral(tc.expr); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFastTotalExact(t *testing.T) {
	for _, tc := range []struct {
		name string
		expr Expr
		want bool
	}{
		{"a lone tag", TagExpr{Tag: "1girl"}, true},
		{"a wildcard sum", TagExpr{Tag: "hair", Wildcard: "substring"}, false},
		{"a negated tag", NotExpr{Expr: TagExpr{Tag: "1girl"}}, true},
		{"an AND's min", AndExpr{Left: TagExpr{Tag: "a"}, Right: TagExpr{Tag: "b"}}, false},
		{"an OR's sum", OrExpr{Left: TagExpr{Tag: "a"}, Right: TagExpr{Tag: "b"}}, false},
		{"the ceiling alone", ApplyCeiling(nil, "general"), true},
		{"a wildcard under a ceiling", ApplyCeiling(TagExpr{Tag: "hair", Wildcard: "substring"}, "general"), false},
		{"a category-qualified tag", FilterExpr{Key: "character", Val: "hatsune_miku"}, true},
		{"a category sum", FilterExpr{Key: "cat", Val: "character"}, false},
		{"the top rating", FilterExpr{Key: "rating", Val: "Explicit"}, true},
		{"a lower rating", FilterExpr{Key: "rating", Val: "general"}, false},
		{"a folder COUNT", FilterExpr{Key: "folder", Val: "a"}, true},
		{"visible minus untagged", FilterExpr{Key: "tagged", Val: "true"}, true},
		{"the inbox COUNT", FilterExpr{Key: "inbox", Val: "true"}, true},
	} {
		if got := fastTotalExact(tc.expr); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestExtractCeilingShape(t *testing.T) {
	notRating := func(level string) Expr { return NotExpr{Expr: FilterExpr{Key: "rating", Val: level}} }
	tests := []struct {
		name     string
		expr     Expr
		wantUser Expr
		wantRank int
		wantOK   bool
	}{
		{name: "nil", expr: nil, wantOK: false},
		{name: "single rating not", expr: notRating("explicit"), wantRank: 2, wantOK: true},
		{
			name:     "pure chain",
			expr:     AndExpr{Left: notRating("questionable"), Right: notRating("explicit")},
			wantRank: 1,
			wantOK:   true,
		},
		{
			name:     "wrapped tag",
			expr:     AndExpr{Left: TagExpr{Tag: "blue_eyes"}, Right: notRating("explicit")},
			wantUser: TagExpr{Tag: "blue_eyes"},
			wantRank: 2,
			wantOK:   true,
		},
		{name: "no rating predicates", expr: AndExpr{Left: TagExpr{Tag: "a"}, Right: TagExpr{Tag: "b"}}, wantOK: false},
		{
			name:   "or-wrapped chain stays as user",
			expr:   OrExpr{Left: notRating("explicit"), Right: TagExpr{Tag: "a"}},
			wantOK: false,
		},
		{name: "a lower level alone is no ceiling", expr: notRating("questionable"), wantOK: false},
		{
			name:     "a lower level beside the chain stays as user",
			expr:     AndExpr{Left: notRating("general"), Right: AndExpr{Left: notRating("questionable"), Right: notRating("explicit")}},
			wantUser: notRating("general"),
			wantRank: 1,
			wantOK:   true,
		},
		{
			name:   "a misspelt level is no ceiling",
			expr:   notRating("nsfw"),
			wantOK: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user, rank, ok := extractCeilingShape(tt.expr)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if !exprEqual(user, tt.wantUser) {
				t.Errorf("user = %+v, want %+v", user, tt.wantUser)
			}
			if rank != tt.wantRank {
				t.Errorf("rank = %d, want %d", rank, tt.wantRank)
			}
		})
	}
}

func TestApplyCeiling_RoundTripsThroughTheShape(t *testing.T) {
	top := len(db.RatingLevels()) - 1
	for _, user := range []Expr{nil, TagExpr{Tag: "blue_eyes"}, OrExpr{Left: TagExpr{Tag: "a"}, Right: TagExpr{Tag: "b"}}} {
		for _, level := range db.RatingLevels()[:top] {
			got, rank, ok := extractCeilingShape(ApplyCeiling(user, level))
			if !ok || !exprEqual(got, user) || rank != db.RatingRank(level) {
				t.Errorf("%s over %+v: shape (%+v, %d, %v), want (%+v, %d, true)", level, user, got, rank, ok, user, db.RatingRank(level))
			}
		}
		for _, level := range []string{"", db.RatingLevels()[top], "nsfw"} {
			if got := ApplyCeiling(user, level); !exprEqual(got, user) {
				t.Errorf("%q over %+v = %+v, want it unchanged", level, user, got)
			}
		}
	}
}

func exprEqual(a, b Expr) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a == b
}

func TestIsPureTagExpr(t *testing.T) {
	tests := []struct {
		name string
		expr Expr
		want bool
	}{
		{"literal tag", TagExpr{Tag: "1girl"}, true},
		{"prefix tag", TagExpr{Tag: "blue", Wildcard: "prefix"}, true},
		{"substring tag", TagExpr{Tag: "blue", Wildcard: "substring"}, true},
		{"and of tags", AndExpr{Left: TagExpr{Tag: "a"}, Right: TagExpr{Tag: "b"}}, true},
		{"or of tags", OrExpr{Left: TagExpr{Tag: "a"}, Right: TagExpr{Tag: "b"}}, true},
		{"not tag", NotExpr{Expr: TagExpr{Tag: "a"}}, true},
		{"cat: filter", FilterExpr{Key: "cat", Val: "character"}, true},
		{"tagged: filter", FilterExpr{Key: "tagged", Val: "true"}, true},
		{"autotagged: filter", FilterExpr{Key: "autotagged", Val: "true"}, true},
		{"category-qualified (unknown key)", FilterExpr{Key: "character", Val: "miku"}, true},
		{"colon tag fallback (unknown key)", FilterExpr{Key: "nier", Val: "automata"}, true},
		{"fav filter", FilterExpr{Key: "fav", Val: "true"}, false},
		{"ai filter", FilterExpr{Key: "ai", Val: "any"}, false},
		{"source exact filter", FilterExpr{Key: "source", Val: "Pixiv"}, false},
		{"folder filter", FilterExpr{Key: "folder", Val: "anime"}, false},
		{"file_size filter", FilterExpr{Key: "size", Val: ">=10MB"}, false},
		{"mime filter", FilterExpr{Key: "mime", Val: "png"}, false},
		{"width filter", FilterExpr{Key: "width", Val: ">=1024"}, true},
		{"height filter", FilterExpr{Key: "height", Val: ">=1024"}, true},
		{"date filter", FilterExpr{Key: "date", Val: "2024"}, true},
		{"ratio filter", FilterExpr{Key: "ratio", Val: ">=1.5"}, true},
		{"duration filter", FilterExpr{Key: "duration", Val: ">=30"}, false},
		{"name filter", FilterExpr{Key: "name", Val: "img"}, false},
		{"prompt filter", FilterExpr{Key: "prompt", Val: "masterpiece"}, false},
		{"seed filter", FilterExpr{Key: "seed", Val: "42"}, false},
		{"tagcount filter", FilterExpr{Key: "tagcount", Val: ">=5"}, true},
		{"tag and fav", AndExpr{Left: TagExpr{Tag: "a"}, Right: FilterExpr{Key: "fav", Val: "true"}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPureTagExpr(tt.expr); got != tt.want {
				t.Errorf("isPureTagExpr(%+v) = %v, want %v", tt.expr, got, tt.want)
			}
		})
	}
}

func TestPinnedCollectionName(t *testing.T) {
	for q, want := range map[string]string{
		"collection:Trip":                  "Trip",
		"blue collection:Trip":             "Trip",
		"collection:any":                   "",
		"collection:ANY":                   "",
		"collection:Trip collection:other": "",
		"collection:Trip OR red":           "",
	} {
		if got := PinnedCollectionName(Parse(q)); got != want {
			t.Errorf("%s: %q, want %q", q, got, want)
		}
	}
}

func TestDefaultOrder(t *testing.T) {
	for sort, want := range map[string]string{
		"order": "asc", "newest": "desc", "filesize": "desc", "random": "desc", "": "desc",
	} {
		if got := DefaultOrder(sort); got != want {
			t.Errorf("DefaultOrder(%q) = %q, want %q", sort, got, want)
		}
	}
}

func TestColumnFilterIndexHint_NegativeMembership(t *testing.T) {
	sortIdx := " INDEXED BY idx_images_ingested_visible"
	for _, tc := range []struct {
		key, val string
		want     string
	}{
		{"source", "none", sortIdx},
		{"source", "NONE", sortIdx},
		{"source", "any", ""},
		{"source", "gelbooru", ""},
		{"upgrade", "none", sortIdx},
		{"upgrade", "any", ""},
		{"lookup", "never", sortIdx},
		{"lookup", "off", ""},
		{"lookup", "due", ""},
	} {
		got := columnFilterIndexHint(FilterExpr{Key: tc.key, Val: tc.val}, "newest")
		if got != tc.want {
			t.Errorf("%s:%s hint = %q, want %q", tc.key, tc.val, got, tc.want)
		}
	}
	if got := columnFilterIndexHint(FilterExpr{Key: "source", Val: "none"}, "filesize"); got != " INDEXED BY idx_images_filesize_visible" {
		t.Errorf("source:none under filesize sort = %q", got)
	}
}

func TestColumnFilterIndexHint_NegatedWorkflowTerm(t *testing.T) {
	for _, tc := range []struct {
		expr Expr
		sort string
		want string
	}{
		{NotExpr{Expr: FilterExpr{Key: "comfyui", Val: "KSampler"}}, "newest", " INDEXED BY idx_images_ingested_visible"},
		{NotExpr{Expr: FilterExpr{Key: "comfyui", Val: "KSampler"}}, "filesize", " INDEXED BY idx_images_filesize_visible"},
		{FilterExpr{Key: "comfyui", Val: "KSampler"}, "newest", ""},
		{NotExpr{Expr: FilterExpr{Key: "comfyui", Val: ""}}, "newest", ""},
		{NotExpr{Expr: FilterExpr{Key: "source", Val: "none"}}, "newest", ""},

		{NotExpr{Expr: FilterExpr{Key: "comfyui", Val: "KSampler"}}, "id", ""},
		{FilterExpr{Key: "type", Val: "image"}, "id", ""},
		{FilterExpr{Key: "type", Val: "image"}, "newest", " INDEXED BY idx_images_ingested_visible"},
	} {
		if got := columnFilterIndexHint(tc.expr, tc.sort); got != tc.want {
			t.Errorf("%#v under %s: hint = %q, want %q", tc.expr, tc.sort, got, tc.want)
		}
	}
}

func TestParseCompOp(t *testing.T) {
	for _, tc := range []struct {
		name, in, op, val string
	}{
		{"GTE", ">=1920", ">=", "1920"},
		{"LTE", "<=768", "<=", "768"},
		{"GT", ">100", ">", "100"},
		{"LT", "<200", "<", "200"},
		{"EQ", "=1024", "=", "1024"},
		{"Default", "512", "=", "512"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if op, val := parseCompOp(tc.in); op != tc.op || val != tc.val {
				t.Errorf("op=%q val=%q", op, val)
			}
		})
	}
}
