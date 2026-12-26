package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/tags"
)

func deleteWithCSRF(t *testing.T, srv *Server, target string) *httptest.ResponseRecorder {
	t.Helper()
	return deleteCSRF(t, srv, target, [2]string{"HX-Request", "true"})
}

func deleteCSRF(t *testing.T, srv *Server, target string, extra ...[2]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("DELETE", target, nil)
	req.Header.Set("X-CSRF-Token", srv.Sessions.CSRFToken("anon"))
	for _, h := range extra {
		req.Header.Set(h[0], h[1])
	}
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

func TestRemoveCategoryTagsFromImage_TakesOnlyThatCategory(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "cat_strip.png", 10, 10)
	cats, err := tags.CategoryIDsByName(srv.Db().Read)
	if err != nil {
		t.Fatal(err)
	}
	character := mustTag(t, srv.TagSvc(), "hakurei_reimu", cats["character"])
	artist := mustTag(t, srv.TagSvc(), "zun", cats["artist"])
	general := mustTag(t, srv.TagSvc(), "1girl", srv.Active().GeneralCategoryID)
	for _, tag := range []int64{character.ID, artist.ID, general.ID} {
		mustAddTag(t, srv.TagSvc(), id, tag, false, nil)
	}

	w := deleteWithCSRF(t, srv, fmt.Sprintf("/images/%d/category-tags?cat=character", id))
	mustCode(t, w, http.StatusOK)

	if n := countRows(t, srv.Db(), "image_tags WHERE image_id = ? AND tag_id = ?", id, character.ID); n != 0 {
		t.Error("the character tag stayed on the image")
	}
	for _, tag := range []int64{artist.ID, general.ID} {
		if n := countRows(t, srv.Db(), "image_tags WHERE image_id = ? AND tag_id = ?", id, tag); n != 1 {
			t.Errorf("tag %d left with another category's rows", tag)
		}
	}
}

func TestRemoveTagsDialog_OffersUserTagsOnlyForOwnedRows(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "implied_only.png", 10, 10)
	gen := srv.Active().GeneralCategoryID
	parent := mustTag(t, srv.TagSvc(), "sourced_parent", gen)
	child := mustTag(t, srv.TagSvc(), "implied_child", gen)
	mustAddImply(t, srv.TagSvc(), parent.ID, child.ID)

	if _, err := srv.TagSvc().AddTagsToImageFromTaggerConf(id, []int64{parent.ID}, nil, false, "danbooru"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, srv.Db(), "image_tags WHERE image_id = ? AND tag_id = ? AND is_implied = 1", id, child.ID); n != 1 {
		t.Fatal("test premise broken: the child is not implied")
	}
	page := fmt.Sprintf("/images/%d", id)

	if strings.Contains(do(srv, "GET", page).Body.String(), "All tags you added") {
		t.Error("All tags you added is offered with no tag of the user's on the image")
	}
	mustAddTag(t, srv.TagSvc(), id, mustTag(t, srv.TagSvc(), "typed_by_hand", gen).ID, false, nil)
	wantIn(t, do(srv, "GET", page).Body.String(), "All tags you added")
}

func TestDropSourceContribution_KeepsACoVouchedTag(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "source_strip.png", 10, 10)
	solo := mustTag(t, srv.TagSvc(), "solo_claim", srv.Active().GeneralCategoryID)
	shared := mustTag(t, srv.TagSvc(), "shared_claim", srv.Active().GeneralCategoryID)
	mustAddTag(t, srv.TagSvc(), id, solo.ID, false, nil)
	mustAddTag(t, srv.TagSvc(), id, shared.ID, false, nil)
	for _, row := range [][2]any{{solo.ID, "danbooru"}, {shared.ID, "danbooru"}, {shared.ID, "gelbooru"}} {
		mustExec(t, srv.Db().Write,
			`INSERT OR IGNORE INTO image_tag_sources (image_id, tag_id, source) VALUES (?, ?, ?)`,
			id, row[0], row[1])
	}

	mustExec(t, srv.Db().Write,
		`DELETE FROM image_tag_sources WHERE image_id = ? AND source = 'user'`, id)

	w := deleteWithCSRF(t, srv, fmt.Sprintf("/images/%d/source-contribution?source=danbooru", id))
	mustCode(t, w, http.StatusOK)

	if n := countRows(t, srv.Db(), "image_tags WHERE image_id = ? AND tag_id = ?", id, solo.ID); n != 0 {
		t.Error("the tag whose only source withdrew stayed on the image")
	}
	if n := countRows(t, srv.Db(), "image_tags WHERE image_id = ? AND tag_id = ?", id, shared.ID); n != 1 {
		t.Error("a tag another source still vouches for left the image")
	}
	if n := countRows(t, srv.Db(), "image_tag_sources WHERE image_id = ? AND source = 'danbooru'", id); n != 0 {
		t.Error("the withdrawing source kept its ledger rows")
	}
	if n := countRows(t, srv.Db(), "image_tag_sources WHERE image_id = ? AND source = 'gelbooru'", id); n != 1 {
		t.Error("the withdrawal took another source's ledger row")
	}
}
