package web

import (
	"bytes"
	"fmt"
	"html"
	"image/color"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/web"
)

func TestTagSuggest_TargetParam(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.Active()
	for _, name := range []string{"sword", "shield"} {
		if _, err := cx.TagSvc.GetOrCreateTag(name, 1); err != nil {
			t.Fatalf("create tag %q: %v", name, err)
		}
	}
	w := do(srv, "GET", "/internal/tags/suggest?target=swo")
	body := w.Body.String()
	wantIn(t, body, "sword")
	wantNotIn(t, body, "shield")
}

var tagFieldRe = regexp.MustCompile(`<input([^>]*)>\s*<div id="[^"]*" class="suggest-dropdown tag-suggest-dropdown">`)

func TestTagsFieldsAskTheTagSuggestRoute(t *testing.T) {
	srv := newTestServer(t)
	image := seedImage(t, srv, "fields.png", 10, 10)
	tag := mustTag(t, srv.TagSvc(), "field_tag", srv.Active().GeneralCategoryID)
	seen := map[string]bool{}
	for _, page := range []string{"/", "/tags", "/images/" + strconv.FormatInt(image, 10), fmt.Sprintf("/tags/%d", tag.ID)} {
		w := do(srv, "GET", page)
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d", page, w.Code)
		}
		for _, m := range tagFieldRe.FindAllStringSubmatch(w.Body.String(), -1) {
			id := regexp.MustCompile(`id="([^"]*)"`).FindStringSubmatch(m[1])
			if id == nil {
				t.Fatalf("%s: a tag field with no id: %s", page, m[1])
			}
			seen[id[1]] = true
			if !strings.Contains(m[1], `hx-get="`+web.TagSuggestRoute+`"`) {
				t.Errorf("%s: %s asks elsewhere: %s", page, id[1], m[1])
			}
		}
	}
	for _, id := range []string{"tag-input", "batch-tag-input", "batch-strip-input", "batch-imply-target", "tag-create-name", "tag-reject-name",
		"batch-alias-canon", "alias-create-canon", "detail-alias-canon", "implied-by-add-input", "implication-add-input"} {
		if !seen[id] {
			t.Errorf("no page rendered the tag field %s", id)
		}
	}
}

func TestTagSuggest_AnEmptyWordListsNothing(t *testing.T) {
	srv := newTestServer(t)
	if _, err := srv.Active().TagSvc.GetOrCreateTag("sword", 1); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"tag=", "q=", "target=", ""} {
		w := do(srv, "GET", "/internal/tags/suggest?"+query)
		wantCode(t, w, http.StatusNoContent)
		wantNotIn(t, w.Body.String(), "sword")
	}
}

func TestTagSuggest_TheCreateDialogLeavesOutRatings(t *testing.T) {
	srv := newTestServer(t)
	if _, err := srv.Active().TagSvc.GetOrCreateTag("questline", srv.Active().GeneralCategoryID); err != nil {
		t.Fatal(err)
	}
	body := do(srv, "GET", "/internal/tags/suggest?name=ques").Body.String()
	wantIn(t, body, `data-tag-name="questline"`)
	wantNotIn(t, body, "rating:questionable")
	wantNotIn(t, do(srv, "GET", "/internal/tags/suggest?name=rating:ques").Body.String(), "questionable")
	wantIn(t, do(srv, "GET", "/internal/tags/suggest?tag=ques").Body.String(), "rating:questionable")
}

func TestTagSuggest_CanonicalInputQualifiesAnAmbiguousGeneralName(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.Active()
	speciesID := categoryIDByName(t, srv, "species")
	for _, catID := range []int64{cx.GeneralCategoryID, speciesID} {
		if _, err := cx.TagSvc.GetOrCreateTag("cat", catID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cx.TagSvc.GetOrCreateTag("catfish", cx.GeneralCategoryID); err != nil {
		t.Fatal(err)
	}

	canonical := do(srv, "GET", "/internal/tags/suggest?canonical_id=ca").Body.String()
	wantIn(t, canonical, `data-tag-name="general:cat"`)
	wantIn(t, canonical, `data-tag-name="species:cat"`)
	wantIn(t, canonical, `data-tag-name="catfish"`)

	wantIn(t, do(srv, "GET", "/internal/tags/suggest?tag=ca").Body.String(), `data-tag-name="cat"`)
}

func TestSuggest_AnAliasRowWritesItsTag(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.Active()
	id := insertTestImage(t, srv)
	reimu := mustTag(t, cx.TagSvc, "hakurei_reimu", categoryIDByName(t, srv, "character"))
	mustAddTag(t, cx.TagSvc, id, reimu.ID, false, nil)
	if _, err := cx.TagSvc.CreateAlias("shrine_maiden", cx.GeneralCategoryID, reimu.ID); err != nil {
		t.Fatal(err)
	}

	const pick = `data-tag-name="character:hakurei_reimu"`
	for _, path := range []string{
		"/internal/search/suggest?q=shrine",
		"/internal/search/suggest?q=-shrine",
		"/internal/search/suggest?q=general:shrine",
		"/internal/search/suggest?q=system:general:shrine",
		"/internal/tags/suggest?tag=shrine",
		"/internal/tags/suggest?tag=general:shrine",
		"/internal/tags/suggest?canonical_id=shrine",
	} {
		body := do(srv, "GET", path).Body.String()
		wantIn(t, body, pick)
		wantIn(t, body, "shrine_maiden →")
		if n := strings.Count(body, "data-tag-name="); n != 1 {
			t.Errorf("%s: %d rows, want 1", path, n)
		}
	}
	for _, path := range []string{
		"/internal/search/suggest?q=character:hakurei_reimu+shrine",
		"/internal/tags/suggest?name=shrine",
	} {
		wantNotIn(t, do(srv, "GET", path).Body.String(), "hakurei_reimu")
	}
	wantNotIn(t, do(srv, "GET", "/internal/search/suggest?q=hakurei").Body.String(), "→")
}

func TestSuggest_HideAliases(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.Active()
	id := insertTestImage(t, srv)
	for _, name := range []string{"ocean", "blue", "seagull"} {
		tag := mustTag(t, cx.TagSvc, name, cx.GeneralCategoryID)
		mustAddTag(t, cx.TagSvc, id, tag.ID, false, nil)
		if name == "ocean" {
			if _, err := cx.TagSvc.CreateAlias("sea", cx.GeneralCategoryID, tag.ID); err != nil {
				t.Fatal(err)
			}
		}
	}

	check := func(hidden bool) {
		t.Helper()
		for _, path := range []string{
			"/internal/tags/suggest?tag=sea",
			"/internal/search/suggest?q=sea",
			"/internal/search/suggest?q=blue+sea",
			"/internal/search/suggest?q=system:general:sea",
		} {
			body := mustGetBody(t, srv, path)
			wantIn(t, body, "seagull")
			if hidden {
				wantNotIn(t, body, "ocean")
			} else {
				wantIn(t, body, "ocean")
			}
		}
		wantIn(t, mustGetBody(t, srv, "/internal/tags/suggest?tag=oce"), "ocean")
	}
	check(false)
	mustCode(t, postForm(t, srv, "/settings/general", url.Values{"hide_alias_suggestions": {"on"}}), http.StatusOK)
	check(true)
	mustCode(t, postForm(t, srv, "/settings/general", url.Values{}), http.StatusOK)
	check(false)
}

func TestSearchSuggest_AWordInAnORIsSuggestedByGlobalUsage(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.Active()
	cat := mustTag(t, cx.TagSvc, "zcat", cx.GeneralCategoryID)
	dog := mustTag(t, cx.TagSvc, "zdog", cx.GeneralCategoryID)
	dot := mustTag(t, cx.TagSvc, "zdot", cx.GeneralCategoryID)
	for i := range 4 {
		id := seedImage(t, srv, fmt.Sprintf("zs%d.png", i), 20+i, 20+i)
		if i < 2 {
			mustAddTag(t, cx.TagSvc, id, cat.ID, false, nil)
			mustAddTag(t, cx.TagSvc, id, dot.ID, false, nil)
		} else {
			mustAddTag(t, cx.TagSvc, id, dog.ID, false, nil)
		}
	}
	cx.InvalidateCaches()
	rowRe := regexp.MustCompile(`data-tag-name="([^"]*)"`)
	for _, tc := range []struct{ q, want string }{
		{"zcat zd", "zdot"},
		{"-zcat zd", "zdog"},
		{"( zcat OR zdog ) zd", "zdot"},
		{"zcat OR zd", "zdog zdot"},
		{"( zcat OR zd", "zdog zdot"},
		{"zdot OR zcat zd", "zdog"},
		{"( zdot OR zcat zd", "zdog"},
	} {
		var rows []string
		for _, m := range rowRe.FindAllStringSubmatch(do(srv, "GET", "/internal/search/suggest?q="+url.QueryEscape(tc.q)).Body.String(), -1) {
			rows = append(rows, m[1])
		}
		slices.Sort(rows)
		if got := strings.Join(rows, " "); got != tc.want {
			t.Errorf("%q suggests %q, want %q", tc.q, got, tc.want)
		}
	}
}

func TestSearchSuggest_ANameTheQueryWouldReadOtherwiseIsQuoted(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.Active()
	id := insertTestImage(t, srv)
	for _, tc := range []struct{ name, category string }{
		{"zq_plain", "general"},
		{"source:zq", "general"},
		{"-zq", "general"},
		{`-zq\`, "general"},
		{"or", "general"},
		{"not", "general"},
		{"-zq_char", "character"},
	} {
		mustAddTag(t, cx.TagSvc, id, mustTag(t, cx.TagSvc, tc.name, categoryIDByName(t, srv, tc.category)).ID, false, nil)
	}
	cx.InvalidateCaches()
	rowRe := regexp.MustCompile(`data-tag-name="([^"]*)"`)
	rows := func(path string) []string {
		var out []string
		for _, m := range rowRe.FindAllStringSubmatch(do(srv, "GET", path).Body.String(), -1) {
			out = append(out, html.UnescapeString(m[1]))
		}
		slices.Sort(out)
		return out
	}
	qualified := []string{"general:-zq", `general:-zq\`, "general:source:zq", "general:zq_plain"}
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"zq", []string{`"-zq"`, `"-zq\\"`, `"source:zq"`, "character:-zq_char", "zq_plain"}},
		{"or", []string{`"or"`}},
		{"no", []string{`"not"`}},
		{"general:zq", qualified},
		{"system:general:zq", qualified},
	} {
		got := rows("/internal/search/suggest?q=" + url.QueryEscape(tc.q))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q suggests %q, want %q", tc.q, got, tc.want)
		}
		for _, row := range got {
			switch e := search.Parse(row).(type) {
			case search.TagExpr:
			case search.FilterExpr:
				if e.Key != "general" && e.Key != "character" {
					t.Errorf("%q: row %q reads as the filter %#v", tc.q, row, e)
				}
			default:
				t.Errorf("%q: row %q reads as %#v", tc.q, row, e)
			}
		}
	}
	if got := rows("/internal/tags/suggest?tag=zq"); !slices.Equal(got, []string{"-zq", `-zq\`, "character:-zq_char", "source:zq", "zq_plain"}) {
		t.Errorf("the tag field suggests %q, want the bare names", got)
	}
}

func TestLabelSuggest_CaseBoundary(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.Active()
	sites := []string{"Zoo_lions", "zebra_herd", "Foo_Bar", "fooBaz", "Az_one", "aZ_two", "\u00c9bauches_a", "\u00c9T\u00c9_b"}
	for i, site := range sites {
		p := filepath.Join(cx.GalleryPath, fmt.Sprintf("f%d.png", i))
		mustWriteFile(t, p, tinyPNG(t, 8, 8, color.RGBA{byte(i + 1), 0, 0, 255}), 0o644)
		rec, _ := mustIngest(t, cx.DB, cx.GalleryPath, cx.ThumbnailsPath, p, "")
		mustExec(t, cx.DB.Write, `INSERT INTO image_sources (image_id, site, post_id, url) VALUES (?, ?, '', '')`, rec.ID, site)
	}
	body := func(prefix string) string {
		w := do(srv, "GET", "/internal/source/suggest?prefix="+url.QueryEscape(prefix))
		return w.Body.String()
	}
	for _, tc := range []struct{ prefix, want string }{
		{"zoo", "Zoo_lions"},
		{"ZEBRA", "zebra_herd"},
		{"foo", "Foo_Bar"},
		{"foo", "fooBaz"},
		{"az", "Az_one"},
		{"AZ", "aZ_two"},
		{"Z", "zebra_herd"},
		{"z", "Zoo_lions"},
		{"\u00c9b", "\u00c9bauches_a"},
		{"\u00c9t", "\u00c9T\u00c9_b"},
	} {
		if got := body(tc.prefix); !strings.Contains(got, tc.want) {
			t.Errorf("prefix %q: %q missing from suggestions:\n%s", tc.prefix, tc.want, got)
		}
	}
}

func TestNameSuggestKeepsANonASCIICapital(t *testing.T) {
	srv := newTestServer(t)
	seedImage(t, srv, "\u00c9t\u00e9.png", 8, 8)
	w := do(srv, "GET", "/internal/search/suggest?q="+url.QueryEscape("name:\u00c9t"))
	if !strings.Contains(w.Body.String(), "\u00c9t\u00e9.png") {
		t.Errorf("name:\u00c9t suggests %q, want the stored basename", w.Body.String())
	}
}

func TestSystemSuggestKeepsTheCaseOfFreeTextValues(t *testing.T) {
	srv := newTestServer(t)
	id := insertTestImage(t, srv)
	mustExec(t, srv.Db().Write, `INSERT INTO sd_metadata (image_id, prompt, sampler) VALUES (?, 'a cat', 'DPM++ 2M')`, id)

	for _, q := range []string{"sampler:D", "system:sampler:D", `system:sampler:"D`} {
		w := do(srv, "GET", "/internal/search/suggest?q="+url.QueryEscape(q))
		if !strings.Contains(w.Body.String(), "DPM&#43;&#43; 2M") {
			t.Errorf("%s: %d %q, want the sampler listed", q, w.Code, w.Body.String())
		}
	}
}

func TestTagSuggest_LogsAFailedRead(t *testing.T) {
	srv := newTestServer(t)
	var buf bytes.Buffer
	out := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(out) })
	if err := srv.Db().Close(); err != nil {
		t.Fatal(err)
	}
	do(srv, "GET", web.TagSuggestRoute+"?tag=artist:us")
	if !strings.Contains(buf.String(), "tag suggest:") {
		t.Errorf("the failed read left no line: %q", buf.String())
	}
}
