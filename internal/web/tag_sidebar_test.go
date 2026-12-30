package web

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/monbooru/internal/core/web"
)

func seedOrphanedImplied(t *testing.T, srv *Server) (imageID int64, implied string) {
	t.Helper()
	implied = "sky"
	imageID = seedImage(t, srv, "orphan.png", 10, 10)

	svc := srv.TagSvc()
	parentTag := mustTag(t, svc, "cloud", srv.Active().GeneralCategoryID)
	impliedTag := mustTag(t, svc, implied, srv.Active().GeneralCategoryID)
	mustAddImply(t, svc, parentTag.ID, impliedTag.ID)
	mustAddTag(t, svc, imageID, parentTag.ID, false, nil)

	mustExec(t, srv.Db().Write, `DELETE FROM tag_implications`)

	if _, err := svc.RemoveTagFromImage(imageID, parentTag.ID); err != nil {
		t.Fatal(err)
	}
	return imageID, implied
}

func TestTagSidebarListsAnOrphanedImpliedRow(t *testing.T) {
	srv := newTestServer(t)
	imageID, implied := seedOrphanedImplied(t, srv)

	for _, mode := range []string{web.TagModeCategory, web.TagModeSource} {
		sb := sidebarOf(t, srv, imageID, mode, web.ImpliedNested, web.TagSortName)
		var found *web.TagSidebarRow
		for _, section := range sb.Sections {
			for i, row := range section.Rows {
				if row.TagName == implied {
					found = &section.Rows[i]
				}
			}
		}
		if found == nil {
			t.Fatalf("%s view: the orphaned implied row is not listed at all", mode)
		}
		if !found.Removable() {
			t.Errorf("%s view: the orphaned implied row carries no remove button", mode)
		}
	}
}

func TestEveryTagRowLinksToItsTagPage(t *testing.T) {
	srv := newTestServer(t)
	svc := srv.TagSvc()
	imageID := seedImage(t, srv, "wiki.png", 10, 10)
	parent := mustTag(t, svc, "wiki_parent", srv.Active().GeneralCategoryID)
	implied := mustTag(t, svc, "wiki_implied", srv.Active().GeneralCategoryID)
	mustAddImply(t, svc, parent.ID, implied.ID)
	mustAddTag(t, svc, imageID, parent.ID, false, nil)

	id := strconv.FormatInt(imageID, 10)
	for _, page := range []string{"/images/" + id, "/internal/sidebar?ids=" + id} {
		body := do(srv, "GET", page).Body.String()
		for _, tagID := range []int64{parent.ID, implied.ID} {
			wantIn(t, body, `<a href="/tags/`+strconv.FormatInt(tagID, 10)+`" class="tag-wiki"`)
		}
	}
}

func TestDetailPageRendersAnOrphanedImpliedRow(t *testing.T) {
	srv := newTestServer(t)
	imageID, implied := seedOrphanedImplied(t, srv)

	for _, mode := range []string{web.TagModeCategory, web.TagModeSource} {
		req := httptest.NewRequest("GET", "/images/"+strconv.FormatInt(imageID, 10), nil)
		req.AddCookie(&http.Cookie{Name: "monbooru_tag_mode", Value: mode})
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s view: status = %d", mode, w.Code)
		}
		if !strings.Contains(w.Body.String(), `data-name="`+implied+`"`) {
			t.Errorf("%s view: %q is missing from the page", mode, implied)
		}
	}
}

func TestRemoveTagFromImage_NothingRemovedStaysSilent(t *testing.T) {
	srv := newTestServer(t)
	imageID := seedImage(t, srv, "silent.png", 10, 10)
	absent := mustTag(t, srv.TagSvc(), "not_here", srv.Active().GeneralCategoryID)

	id := strconv.FormatInt(imageID, 10)
	for _, path := range []string{
		"/images/" + id + "/tags/" + strconv.FormatInt(absent.ID, 10),
		"/images/" + id + "/tags/987654",
		"/images/" + id + "/user-tags",
	} {
		w := deleteCSRF(t, srv, path)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if got := w.Header().Get("HX-Trigger"); got != "" {
			t.Errorf("%s: HX-Trigger = %q, want none", path, got)
		}
		if strings.Contains(w.Body.String(), "removed") {
			t.Errorf("%s: flashes a removal that took nothing", path)
		}
	}
}

func seedSharedImplied(t *testing.T, srv *Server, androidCat int64) int64 {
	t.Helper()
	svc := srv.TagSvc()
	character := categoryIDByName(t, srv, "character")
	anis := mustTag(t, svc, "anis", character)
	rapi := mustTag(t, svc, "rapi", character)
	android := mustTag(t, svc, "android", androidCat)
	machine := mustTag(t, svc, "machine", srv.Active().GeneralCategoryID)
	mustAddImply(t, svc, anis.ID, android.ID)
	mustAddImply(t, svc, rapi.ID, android.ID)
	mustAddImply(t, svc, android.ID, machine.ID)
	imageID := seedImage(t, srv, "shared.png", 10, 10)
	mustAddTag(t, svc, imageID, anis.ID, false, nil)
	mustAddTag(t, svc, imageID, rapi.ID, false, nil)
	return imageID
}

func sidebarOf(t *testing.T, srv *Server, imageID int64, mode, implied, sortMode string) web.TagSidebar {
	t.Helper()
	_, imageTags, err := srv.TagSvc().GetImageTags(imageID)
	if err != nil {
		t.Fatal(err)
	}
	return srv.BuildTagSidebar(imageID, mode, implied, sortMode, imageTags)
}

func sidebarSectionRows(t *testing.T, sb web.TagSidebar, name string) []string {
	t.Helper()
	for _, section := range sb.Sections {
		if section.Name != name {
			continue
		}
		out := make([]string, 0, len(section.Rows))
		for _, row := range section.Rows {
			out = append(out, row.TagName)
		}
		return out
	}
	t.Fatalf("sidebar section %q was not found", name)
	return nil
}

func TestTagSidebarNestsASharedImpliedTagUnderEveryParent(t *testing.T) {
	srv := newTestServer(t)
	imageID := seedSharedImplied(t, srv, srv.Active().GeneralCategoryID)
	var got []string
	for _, section := range sidebarOf(t, srv, imageID, web.TagModeCategory, web.ImpliedNested, web.TagSortName).Sections {
		if section.Name != "character" {
			continue
		}
		for _, row := range section.Rows {
			got = append(got, strings.Repeat(">", row.Depth)+row.TagName)
		}
	}
	want := "anis >android >>machine rapi >android >>machine"
	if strings.Join(got, " ") != want {
		t.Errorf("character section = %q, want %q", strings.Join(got, " "), want)
	}
}

func TestTagSidebarBySourceNestsASharedImpliedTagUnderEveryParent(t *testing.T) {
	srv := newTestServer(t)
	imageID := seedSharedImplied(t, srv, srv.Active().GeneralCategoryID)
	var got []string
	for _, section := range sidebarOf(t, srv, imageID, web.TagModeSource, web.ImpliedNested, web.TagSortName).Sections {
		if section.Name != "user" {
			continue
		}
		for _, row := range section.Rows {
			got = append(got, strings.Repeat(">", row.Depth)+row.TagName)
		}
	}
	want := "anis >android >>machine rapi >android >>machine"
	if strings.Join(got, " ") != want {
		t.Errorf("user section = %q, want %q", strings.Join(got, " "), want)
	}
}

func TestTagSidebarOwnCategoryListsImpliedTagsWithTheirParents(t *testing.T) {
	srv := newTestServer(t)
	imageID := seedSharedImplied(t, srv, categoryIDByName(t, srv, "species"))
	sb := sidebarOf(t, srv, imageID, web.TagModeCategory, web.ImpliedOwn, web.TagSortName)
	if !sb.HasImplied {
		t.Error("HasImplied = false, want the switch offered")
	}
	got := map[string]string{}
	for _, section := range sb.Sections {
		for _, row := range section.Rows {
			if row.Depth != 0 {
				t.Errorf("%s nests at depth %d in its own category", row.TagName, row.Depth)
			}
			got[section.Name+":"+row.TagName] = row.ImpliedBy
		}
		if section.Name == "species" && section.DeleteURL != "" {
			t.Error("a section of implied rows offers a category remove")
		}
	}
	for key, want := range map[string]string{"character:anis": "", "character:rapi": "", "species:android": "anis, rapi", "general:machine": "android"} {
		if by, ok := got[key]; !ok || by != want {
			t.Errorf("%s implied by %q (listed %v), want %q", key, by, ok, want)
		}
	}

	req := httptest.NewRequest("GET", "/images/"+strconv.FormatInt(imageID, 10)+"/tags?implied=own", nil)
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Header().Get("Set-Cookie"), "monbooru_implied_mode=own")
	wantIn(t, w.Body.String(), `<span class="tag-mode-current">[own category]</span>`)
	wantIn(t, w.Body.String(), `title="implied by anis, rapi">← anis, rapi</span>`)
}

func TestTagSidebarConfidenceSortOrdersRowsWithinEachGroup(t *testing.T) {
	srv := newTestServer(t)
	svc := srv.TagSvc()
	imageID := seedImage(t, srv, "confidence-order.png", 10, 10)
	general := srv.Active().GeneralCategoryID
	byName := map[string]*tags.Tag{}
	for _, name := range []string{"high", "mid", "low", "tie2", "tie10", "other", "manual"} {
		byName[name] = mustTag(t, svc, name, general)
	}
	conf := func(v float64) *float64 { return &v }
	if _, err := svc.AddScoredTags(imageID, []tags.ScoredTag{
		{TagID: byName["high"].ID, Confidence: conf(0.92), IsAuto: true},
		{TagID: byName["mid"].ID, Confidence: conf(0.70), IsAuto: true},
		{TagID: byName["low"].ID, Confidence: conf(0.35), IsAuto: true},
		{TagID: byName["tie2"].ID, Confidence: conf(0.50), IsAuto: true},
		{TagID: byName["tie10"].ID, Confidence: conf(0.50), IsAuto: true},
	}, "wd"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddScoredTags(imageID, []tags.ScoredTag{
		{TagID: byName["other"].ID, Confidence: conf(0.80), IsAuto: true},
	}, "qa"); err != nil {
		t.Fatal(err)
	}
	mustAddTag(t, svc, imageID, byName["manual"].ID, false, nil)

	wantCategory := []string{"high", "other", "mid", "tie2", "tie10", "low", "manual"}
	category := sidebarOf(t, srv, imageID, web.TagModeCategory, web.ImpliedNested, web.TagSortConfidence)
	if got := sidebarSectionRows(t, category, "general"); !slices.Equal(got, wantCategory) {
		t.Errorf("category confidence order = %v, want %v", got, wantCategory)
	}

	source := sidebarOf(t, srv, imageID, web.TagModeSource, web.ImpliedNested, web.TagSortConfidence)
	for name, want := range map[string][]string{
		"wd":   {"high", "mid", "tie2", "tie10", "low"},
		"qa":   {"other"},
		"user": {"manual"},
	} {
		if got := sidebarSectionRows(t, source, name); !slices.Equal(got, want) {
			t.Errorf("%s confidence order = %v, want %v", name, got, want)
		}
	}

	wantName := []string{"high", "low", "manual", "mid", "other", "tie2", "tie10"}
	byNameView := sidebarOf(t, srv, imageID, web.TagModeCategory, web.ImpliedNested, web.TagSortName)
	if got := sidebarSectionRows(t, byNameView, "general"); !slices.Equal(got, wantName) {
		t.Errorf("default name order = %v, want %v", got, wantName)
	}
}

func TestTagSidebarConfidenceSortKeepsImpliedChildrenWithParent(t *testing.T) {
	srv := newTestServer(t)
	svc := srv.TagSvc()
	imageID := seedImage(t, srv, "confidence-implied.png", 10, 10)
	general := srv.Active().GeneralCategoryID
	parent := mustTag(t, svc, "low_parent", general)
	child := mustTag(t, svc, "child", general)
	high := mustTag(t, svc, "high", general)
	lowest := mustTag(t, svc, "lowest", general)
	manual := mustTag(t, svc, "manual", general)
	mustAddImply(t, svc, parent.ID, child.ID)

	conf := func(v float64) *float64 { return &v }
	if _, err := svc.AddScoredTags(imageID, []tags.ScoredTag{
		{TagID: high.ID, Confidence: conf(0.90), IsAuto: true},
		{TagID: parent.ID, Confidence: conf(0.20), IsAuto: true},
		{TagID: lowest.ID, Confidence: conf(0.10), IsAuto: true},
	}, "wd"); err != nil {
		t.Fatal(err)
	}
	mustAddTag(t, svc, imageID, manual.ID, false, nil)

	sb := sidebarOf(t, srv, imageID, web.TagModeCategory, web.ImpliedNested, web.TagSortConfidence)
	want := []string{"high", "low_parent", "child", "lowest", "manual"}
	if got := sidebarSectionRows(t, sb, "general"); !slices.Equal(got, want) {
		t.Errorf("confidence order with an implied child = %v, want %v", got, want)
	}
}
