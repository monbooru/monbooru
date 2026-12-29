package web

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monwire/loader"
)

var pullSHA = strings.Repeat("a", 64)

func pullPreview(toAdd, pull string) string {
	return `{"provisional":false,"to_add":[` + toAdd + `],"ptr_only":[{"tag":"blond_hair","ptr":"blond hair","petitionable":true}],"pull":` + pull + `}`
}

func pullServer(t *testing.T, stub *stubContribMonloader) (*Server, int64) {
	t.Helper()
	srv := newTestServer(t)
	id := seedContribImage(t, srv, pullSHA, "png")
	pairContribServer(t, srv, stub)
	return srv, id
}

var pullRowRe = regexp.MustCompile(`name="tag" value="([^"]*)" checked`)

func pullRows(t *testing.T, srv *Server) []string {
	t.Helper()
	var out []string
	for _, m := range pullRowRe.FindAllStringSubmatch(mustGetBody(t, srv, "/images/1/ptr-pull-dialog"), -1) {
		out = append(out, m[1])
	}
	return out
}

func sourcesOn(t *testing.T, srv *Server, imageID int64) map[string]string {
	t.Helper()
	rows, err := db.QueryStrings(srv.Db().Read,
		`SELECT t.name || ' ' || COALESCE((SELECT GROUP_CONCAT(s.source) FROM image_tag_sources s
		   WHERE s.image_id = it.image_id AND s.tag_id = it.tag_id), '')
		 FROM image_tags it JOIN tags t ON t.id = it.tag_id WHERE it.image_id = ?`, imageID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, row := range rows {
		name, sources, _ := strings.Cut(row, " ")
		out[name] = sources
	}
	return out
}

func TestPullDialogListsWhatAPullWouldAdd(t *testing.T) {
	stub := newStubContribMonloader(t)
	stub.preview = pullPreview("", `["blonde_hair","samus","character:samus_aran","copyright:metroid","dropped","held_alias","rating:explicit","rating:sensitive","x*y"]`)
	srv, imgID := pullServer(t, stub)
	svc, genID := srv.TagSvc(), srv.Active().GeneralCategoryID
	held := mustTag(t, svc, "held", genID)
	mustAddTag(t, svc, imgID, held.ID, false, nil)
	mustCreateAlias(t, svc, "held_alias", genID, held.ID)
	characterID, _, _ := svc.ParseForm("character:x")
	copyrightID, _, _ := svc.ParseForm("copyright:x")
	samus := mustTag(t, svc, "samus_aran", characterID)
	mustCreateAlias(t, svc, "samus", genID, samus.ID)
	if _, err := svc.AddImplication(samus.ID, mustTag(t, svc, "metroid", copyrightID).ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.RejectTag(mustTag(t, svc, "dropped", genID).ID); err != nil {
		t.Fatal(err)
	}

	want := []string{"blonde_hair", "character:samus_aran", "copyright:metroid", "rating:explicit"}
	if got := pullRows(t, srv); !slices.Equal(got, want) {
		t.Errorf("rows = %v, want %v", got, want)
	}
	body := mustGetBody(t, srv, "/images/1/ptr-pull-dialog")
	wantIn(t, body, "pull 4 tags</button>")
	wantIn(t, body, "implied by character:samus_aran")
	wantIn(t, mustGetBody(t, srv, "/images/1/ptr-contrib-panel"), ">4</span> tags this image does not carry.")

	ratingID, _, _ := svc.ParseForm("rating:x")
	mustAddTag(t, svc, imgID, mustTag(t, svc, "general", ratingID).ID, false, nil)
	if got := pullRows(t, srv); !slices.Equal(got, want[:3]) {
		t.Errorf("rows of a rated image = %v, want %v", got, want[:3])
	}
}

func TestPullTagsButton(t *testing.T) {
	stub := newStubContribMonloader(t)
	srv, _ := pullServer(t, stub)
	for pull, want := range map[string][2]bool{`["hat"]`: {true, false}, `[]`: {false, false}, `null`: {false, true}} {
		stub.preview = pullPreview("", pull)
		body := mustGetBody(t, srv, "/images/1/ptr-contrib-panel")
		got := [2]bool{strings.Contains(body, `hx-get="/images/1/ptr-pull-dialog"`), strings.Contains(body, `hx-post="/images/1/lookup"`)}
		if got != want {
			t.Errorf("pull %s: dialog, direct pull = %v, want %v", pull, got, want)
		}
		wantIn(t, body, ">1</span> tag this image does not carry.")
	}
	stub.preview = pullPreview("", "null")
	mustCode(t, do(srv, "GET", "/images/1/ptr-pull-dialog"), http.StatusConflict)
}

func TestPullTakesTheTickedTags(t *testing.T) {
	stub := newStubContribMonloader(t)
	stub.lookupResp = `{"index":5,"results":{"` + pullSHA + `":["blonde_hair","character:samus_aran","held","new_since","rating:explicit"]}}`
	srv, imgID := pullServer(t, stub)
	mustAddTag(t, srv.TagSvc(), imgID, mustTag(t, srv.TagSvc(), "held", srv.Active().GeneralCategoryID).ID, false, nil)

	w := postForm(t, srv, "/images/1/ptr-pull", url.Values{"sha256": {strings.Repeat("b", 64)}, "tag": {"blonde_hair"}})
	wantIn(t, w.Body.String(), "this image changed")
	if got := sourcesOn(t, srv, imgID); len(got) != 1 {
		t.Fatalf("a pull for another file wrote %v", got)
	}

	w = postHTMXForm(t, srv, "/images/1/ptr-pull", url.Values{"sha256": {pullSHA}, "tag": {"blonde_hair", "gone_since"}})
	mustCode(t, w, http.StatusNoContent)
	got := sourcesOn(t, srv, imgID)
	if len(got) != 2 || got["blonde_hair"] != loader.SourcePTR || !strings.Contains(got["held"], loader.SourcePTR) {
		t.Errorf("tags = %v, want blonde_hair and held, both with the ptr source", got)
	}
	var last string
	if err := srv.Db().Read.QueryRow(`SELECT last_result FROM image_lookups WHERE image_id = ? AND backend = 'ptr' AND next_due_at IS NULL`, imgID).Scan(&last); err != nil || last != "hit" {
		t.Errorf("lookup history = %q, %v, want a hit with no retry", last, err)
	}
}

func TestPullWithNothingTicked(t *testing.T) {
	stub := newStubContribMonloader(t)
	stub.preview = pullPreview(`{"tag":"held","ptr":"held","status":"known"}`, `[]`)
	stub.lookupResp = `{"index":5,"results":{"` + pullSHA + `":["held","hat"]}}`
	srv, imgID := pullServer(t, stub)
	form := url.Values{"sha256": {pullSHA}}
	wantIn(t, postHTMXForm(t, srv, "/images/1/ptr-pull", form).Body.String(), "no longer holds the ticked tags")

	mustAddTag(t, srv.TagSvc(), imgID, mustTag(t, srv.TagSvc(), "held", srv.Active().GeneralCategoryID).ID, false, nil)
	body := mustGetBody(t, srv, "/images/1/ptr-pull-dialog")
	wantIn(t, body, "also records the PTR as a source for 1 tag<")
	wantIn(t, body, "record the source</button>")
	mustCode(t, postHTMXForm(t, srv, "/images/1/ptr-pull", form), http.StatusNoContent)
	if got := sourcesOn(t, srv, imgID); len(got) != 1 || !strings.Contains(got["held"], loader.SourcePTR) {
		t.Errorf("tags = %v, want held alone, with the ptr source", got)
	}
}
