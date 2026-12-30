package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/web"
)

func TestPageSize_OnlyHonoursOfferedSizes(t *testing.T) {
	srv := newTestServer(t)

	for _, tc := range []struct {
		cookie string
		want   int
	}{
		{"20", 20},
		{"500", 500},
		{"999", srv.Conf.Current().UI.PageSize},
		{"", srv.Conf.Current().UI.PageSize},
		{"not-a-number", srv.Conf.Current().UI.PageSize},
		{"-20", srv.Conf.Current().UI.PageSize},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		if tc.cookie != "" {
			req.AddCookie(&http.Cookie{Name: "monbooru_page_size", Value: tc.cookie})
		}
		if got := srv.PageSize(req); got != tc.want {
			t.Errorf("cookie %q: page size = %d, want %d", tc.cookie, got, tc.want)
		}
	}
}

func TestViewPrefsPost_RefusesAnUnofferedSize(t *testing.T) {
	srv := newTestServer(t)

	w := postForm(t, srv, "/internal/view-prefs", url.Values{"page_size": {"60"}})
	mustCode(t, w, http.StatusNoContent)
	if c := w.Header().Get("Set-Cookie"); !strings.Contains(c, "monbooru_page_size=60") {
		t.Errorf("accepted size: Set-Cookie = %q", c)
	}

	w = postForm(t, srv, "/internal/view-prefs", url.Values{"page_size": {"999"}})
	mustCode(t, w, http.StatusBadRequest)
	if c := w.Header().Get("Set-Cookie"); c != "" {
		t.Errorf("refused size still set a cookie: %q", c)
	}
}

func TestThumbSize_FallsBackToTheMiddleStep(t *testing.T) {
	srv := newTestServer(t)
	for _, tc := range []struct{ cookie, want string }{
		{"s", "s"}, {"l", "l"}, {"m", "m"}, {"", "m"}, {"xl", "m"},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		if tc.cookie != "" {
			req.AddCookie(&http.Cookie{Name: "monbooru_thumb_size", Value: tc.cookie})
		}
		if got := srv.ThumbSize(req); got != tc.want {
			t.Errorf("cookie %q: thumb size = %q, want %q", tc.cookie, got, tc.want)
		}
	}
}

func TestViewPrefsPost_RefusesAnUnknownThumbSize(t *testing.T) {
	srv := newTestServer(t)

	w := postForm(t, srv, "/internal/view-prefs", url.Values{"thumb": {"l"}})
	mustCode(t, w, http.StatusNoContent)
	if c := w.Header().Get("Set-Cookie"); !strings.Contains(c, "monbooru_thumb_size=l") {
		t.Errorf("accepted step: Set-Cookie = %q", c)
	}

	w = postForm(t, srv, "/internal/view-prefs", url.Values{"thumb": {"xl"}})
	mustCode(t, w, http.StatusBadRequest)
}

func TestPageSizeChoices_DefaultSitsAmongTheSizesInOrder(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 24 })

	plain := httptest.NewRequest("GET", "/", nil)
	got := srv.PageSizeChoices(plain)
	if len(got) != len(web.PageSizeOptions)+1 {
		t.Fatalf("choices = %v, want the offered set plus a default row", got)
	}
	if got[1].Value != "default" || got[1].Label != "24" || got[1].Title != "Default, set in Settings" || !got[1].Selected {
		t.Errorf("second button = %+v, want the configured default, selected, between 20 and 40", got[1])
	}

	override := httptest.NewRequest("GET", "/", nil)
	override.AddCookie(&http.Cookie{Name: "monbooru_page_size", Value: "100"})
	got = srv.PageSizeChoices(override)
	if got[1].Selected {
		t.Error("default row still selected under an override")
	}
	if !slices.ContainsFunc(got, func(c web.PageSizeChoice) bool { return c.Value == "100" && c.Selected }) {
		t.Errorf("choices = %v, want 100 selected", got)
	}
}

func TestPageSizeChoices_DefaultStandsInForAnEqualSize(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.UI.PageSize = 40 })

	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: "monbooru_page_size", Value: "40"})
	got := srv.PageSizeChoices(r)
	if len(got) != len(web.PageSizeOptions) {
		t.Fatalf("choices = %v, want 40 offered once", got)
	}
	if got[1].Value != "default" || got[1].Label != "40" || !got[1].Selected {
		t.Errorf("second button = %+v, want the default in 40's place, selected by the equal override", got[1])
	}
}

func TestViewPrefsPost_DefaultClearsTheOverride(t *testing.T) {
	srv := newTestServer(t)

	w := postForm(t, srv, "/internal/view-prefs", url.Values{"page_size": {"default"}})
	mustCode(t, w, http.StatusNoContent)
	c := w.Header().Get("Set-Cookie")
	if !strings.Contains(c, "monbooru_page_size=;") || !strings.Contains(c, "Max-Age=0") {
		t.Errorf("Set-Cookie = %q, want the override expired", c)
	}
}

func TestPrefCookieDeletesStayHttpOnlyAndLax(t *testing.T) {
	srv := newTestServer(t)
	for name, write := range map[string]func(http.ResponseWriter, *http.Request){
		"monbooru_rating_ceiling": func(w http.ResponseWriter, r *http.Request) { srv.WriteRatingCookie(w, r, "") },
		"monbooru_tag_mode":       func(w http.ResponseWriter, r *http.Request) { srv.Pref(web.TagModePref).Write(w, r, "") },
		"monbooru_implied_mode":   func(w http.ResponseWriter, r *http.Request) { srv.Pref(web.ImpliedModePref).Write(w, r, "") },
		"monbooru_tag_sort":       func(w http.ResponseWriter, r *http.Request) { srv.Pref(web.TagSortPref).Write(w, r, "") },
	} {
		w := httptest.NewRecorder()
		write(w, httptest.NewRequest("POST", "/", nil))
		c := w.Header().Get("Set-Cookie")
		for _, want := range []string{name + "=;", "Max-Age=0", "HttpOnly", "SameSite=Lax"} {
			if !strings.Contains(c, want) {
				t.Errorf("Set-Cookie = %q, want %q", c, want)
			}
		}
		wantNotIn(t, c, "Secure")

		w = httptest.NewRecorder()
		write(w, httptest.NewRequest("POST", "https://monbooru.example/", nil))
		wantIn(t, w.Header().Get("Set-Cookie"), "Secure")
	}
}

func TestTagSidebarPrefs_QueryOverridesAndStoresTheCookie(t *testing.T) {
	srv := newTestServer(t)
	svc := srv.TagSvc()
	imageID := seedImage(t, srv, "prefs.png", 10, 10)
	parent := mustTag(t, svc, "pref_parent", srv.Active().GeneralCategoryID)
	implied := mustTag(t, svc, "pref_implied", srv.Active().GeneralCategoryID)
	mustAddImply(t, svc, parent.ID, implied.ID)
	mustAddTag(t, svc, imageID, parent.ID, false, nil)
	id := strconv.FormatInt(imageID, 10)

	for _, tc := range []struct {
		name, cookie, value, query, current, setCookie string
	}{
		{"tag mode default", "", "", "", "[category]", ""},
		{"tag mode cookie", "monbooru_tag_mode", "source", "", "[source]", ""},
		{"tag mode unknown cookie", "monbooru_tag_mode", "bogus", "", "[category]", ""},
		{"tag mode query", "", "", "tagmode=source", "[source]", "monbooru_tag_mode=source"},
		{"tag mode query back to default", "monbooru_tag_mode", "source", "tagmode=category", "[category]", "monbooru_tag_mode=;"},
		{"tag mode unknown query", "monbooru_tag_mode", "source", "tagmode=bogus", "[category]", "monbooru_tag_mode=;"},
		{"implied default", "", "", "", "[nested]", ""},
		{"implied cookie", "monbooru_implied_mode", "own", "", "[own category]", ""},
		{"implied unknown cookie", "monbooru_implied_mode", "bogus", "", "[nested]", ""},
		{"implied query", "", "", "implied=own", "[own category]", "monbooru_implied_mode=own"},
		{"implied query back to default", "monbooru_implied_mode", "own", "implied=nested", "[nested]", "monbooru_implied_mode=;"},
		{"implied unknown query", "monbooru_implied_mode", "own", "implied=bogus", "[nested]", "monbooru_implied_mode=;"},
		{"tag sort default", "", "", "", "[name]", ""},
		{"tag sort cookie", "monbooru_tag_sort", "confidence", "", "[confidence]", ""},
		{"tag sort unknown cookie", "monbooru_tag_sort", "bogus", "", "[name]", ""},
		{"tag sort query", "", "", "tagsort=confidence", "[confidence]", "monbooru_tag_sort=confidence"},
		{"tag sort query back to default", "monbooru_tag_sort", "confidence", "tagsort=name", "[name]", "monbooru_tag_sort=;"},
		{"tag sort unknown query", "monbooru_tag_sort", "confidence", "tagsort=bogus", "[name]", "monbooru_tag_sort=;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/images/"+id+"/tags?"+tc.query, nil)
			req.Header.Set("HX-Request", "true")
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: tc.cookie, Value: tc.value})
			}
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			mustCode(t, w, http.StatusOK)
			wantIn(t, w.Body.String(), `<span class="tag-mode-current">`+tc.current+`</span>`)
			cookies := strings.Join(w.Header().Values("Set-Cookie"), "\n")
			if tc.setCookie == "" {
				wantNotIn(t, cookies, "monbooru_tag_mode")
				wantNotIn(t, cookies, "monbooru_implied_mode")
				wantNotIn(t, cookies, "monbooru_tag_sort")
			} else {
				wantIn(t, cookies, tc.setCookie)
			}
		})
	}

	for _, tc := range []struct{ cookie, value, current string }{
		{"monbooru_tag_mode", "source", "[source]"},
		{"monbooru_implied_mode", "own", "[own category]"},
		{"monbooru_tag_sort", "confidence", "[confidence]"},
	} {
		req := httptest.NewRequest("GET", "/images/"+id, nil)
		req.AddCookie(&http.Cookie{Name: tc.cookie, Value: tc.value})
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		mustCode(t, w, http.StatusOK)
		wantIn(t, w.Body.String(), `<span class="tag-mode-current">`+tc.current+`</span>`)
	}
}

func TestTagSortSwitchOffersTheOtherChoice(t *testing.T) {
	srv := newTestServer(t)
	svc := srv.TagSvc()
	imageID := seedImage(t, srv, "tag-sort-switch.png", 10, 10)
	tag := mustTag(t, svc, "switch_tag", srv.Active().GeneralCategoryID)
	mustAddTag(t, svc, imageID, tag.ID, false, nil)
	id := strconv.FormatInt(imageID, 10)

	for _, tc := range []struct {
		name, cookie, value, current, href string
	}{
		{"name", "", "", "[name]", `hx-get="/images/` + id + `/tags?tagsort=confidence"`},
		{"confidence", "monbooru_tag_sort", "confidence", "[confidence]", `hx-get="/images/` + id + `/tags?tagsort=name"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/images/"+id, nil)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: tc.cookie, Value: tc.value})
			}
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			mustCode(t, w, http.StatusOK)
			body := w.Body.String()
			wantIn(t, body, `<span class="tag-mode-current">`+tc.current+`</span>`)
			wantIn(t, body, tc.href)
		})
	}
}

func TestViewPrefCookieReads(t *testing.T) {
	srv := newTestServer(t)
	read := func(name, value string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		if name != "" {
			r.AddCookie(&http.Cookie{Name: name, Value: value})
		}
		return r
	}
	for _, tc := range []struct {
		name, cookie, value string
		got                 func(*http.Request) any
		want                any
	}{
		{"ceiling absent", "", "", func(r *http.Request) any { return srv.ReadRatingCookie(r) }, ""},
		{"ceiling set", "monbooru_rating_ceiling", "sensitive", func(r *http.Request) any { return srv.ReadRatingCookie(r) }, "sensitive"},
		{"ceiling unknown", "monbooru_rating_ceiling", "bogus", func(r *http.Request) any { return srv.ReadRatingCookie(r) }, ""},
		{"sidebar absent", "", "", func(r *http.Request) any { return srv.SidebarCollapsed(r) }, false},
		{"sidebar collapsed", "monbooru_sidebar", "collapsed", func(r *http.Request) any { return srv.SidebarCollapsed(r) }, true},
		{"sidebar other", "monbooru_sidebar", "open", func(r *http.Request) any { return srv.SidebarCollapsed(r) }, false},
		{"thumbs absent", "", "", func(r *http.Request) any { return srv.ThumbSize(r) }, "m"},
		{"thumbs large", "monbooru_thumb_size", "l", func(r *http.Request) any { return srv.ThumbSize(r) }, "l"},
		{"thumbs unknown", "monbooru_thumb_size", "xl", func(r *http.Request) any { return srv.ThumbSize(r) }, "m"},
		{"page size absent", "", "", func(r *http.Request) any { return srv.PageSizeOverride(r) }, 0},
		{"page size offered", "monbooru_page_size", "100", func(r *http.Request) any { return srv.PageSizeOverride(r) }, 100},
		{"page size not offered", "monbooru_page_size", "7", func(r *http.Request) any { return srv.PageSizeOverride(r) }, 0},
		{"page size empty", "monbooru_page_size", "", func(r *http.Request) any { return srv.PageSizeOverride(r) }, 0},
	} {
		if got := tc.got(read(tc.cookie, tc.value)); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPagesNameTheGalleryHeaderTheyStampRequestsWith(t *testing.T) {
	srv := newTestServer(t)
	w := do(srv, "GET", "/")
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), `data-gallery-header="X-Monbooru-Gallery"`)
	wantIn(t, w.Body.String(), `<html lang="en" data-app="monbooru">`)
}
