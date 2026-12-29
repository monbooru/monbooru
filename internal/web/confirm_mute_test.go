package web

import (
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	coreweb "github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/web"
)

const muteTags = `data-confirm-mute="removing tags, aliases or implications"`

func TestEveryTagRemovalOffersNotToAsk(t *testing.T) {
	srv := newTestServer(t)
	svc := srv.Active().TagSvc
	tag := mustTag(t, svc, "mute_tag", 1)
	parent := mustTag(t, svc, "mute_parent", 1)
	other := mustTag(t, svc, "mute_other", 1)
	child := mustTag(t, svc, "mute_child", 1)
	for _, name := range []string{"mute_alias_a", "mute_alias_b"} {
		if _, err := svc.CreateAlias(name, 1, tag.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, edge := range [][2]int64{{parent.ID, tag.ID}, {other.ID, tag.ID}, {tag.ID, child.ID}} {
		if _, err := svc.AddImplication(edge[0], edge[1]); err != nil {
			t.Fatal(err)
		}
	}
	id := insertTestImage(t, srv)
	if err := svc.AddTagToImage(id, tag.ID, false, nil); err != nil {
		t.Fatal(err)
	}

	if got := strings.Count(mustGetBody(t, srv, fmt.Sprintf("/tags/%d", tag.ID)), muteTags); got != 7 {
		t.Errorf("the tag page offers it %d times, want 7", got)
	}
	image := mustGetBody(t, srv, fmt.Sprintf("/images/%d", id))
	if got, want := strings.Count(image, muteTags), strings.Count(image, `class="tag-group-delete"`); got == 0 || got != want {
		t.Errorf("the image page offers it on %d of %d tag groups", got, want)
	}
}

func TestTheTagRemovalQuestionIsTurnedOffForEveryPage(t *testing.T) {
	srv := newTestServer(t)
	const (
		muted  = `data-confirm-muted="removing tags, aliases or implications"`
		ticked = `name="skip_confirm_remove_tags" checked`
	)
	wantNotIn(t, mustGetBody(t, srv, "/tags"), muted)

	mustCode(t, postForm(t, srv, "/settings/general/skip-confirm-remove-tags", url.Values{}), http.StatusNoContent)
	wantIn(t, mustGetBody(t, srv, "/tags"), muted)
	page := mustGetBody(t, srv, "/settings")
	wantIn(t, page, muted)
	wantIn(t, page, ticked)
	saved, err := os.ReadFile(srv.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, string(saved), "skip_confirm_remove_tags = true")

	w := postHTMXForm(t, srv, "/settings/general", url.Values{"page_size": {"12"}})
	if got := w.Header().Get("HX-Trigger"); got != `{"confirm-muted":""}` {
		t.Errorf("a save with the box unticked tells the page %q", got)
	}
	page = mustGetBody(t, srv, "/settings")
	wantNotIn(t, page, muted)
	wantNotIn(t, page, ticked)
}

func TestDeletingAnImageOffersNotToAskUnlessCopiesGoToo(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "mute.png", 10, 10)
	const offer = `data-confirm-mute="deleting an image" data-confirm-mute-tab`
	wantIn(t, mustGetBody(t, srv, fmt.Sprintf("/images/%d", id)), offer)

	seedAliasCopy(t, srv, id, "mute_copy.png")
	wantNotIn(t, mustGetBody(t, srv, fmt.Sprintf("/images/%d", id)), offer)
}

func TestTheImageDeleteQuestionIsTurnedOffFromSettings(t *testing.T) {
	srv := newTestServer(t)
	postHTMXForm(t, srv, "/settings/general", url.Values{"skip_confirm_delete_image": {"on"}})
	page := mustGetBody(t, srv, "/settings")
	wantIn(t, page, `data-confirm-muted="deleting an image"`)
	wantIn(t, page, `name="skip_confirm_delete_image" checked`)

	mustCode(t, postForm(t, srv, "/settings/general/skip-confirm-remove-tags", url.Values{}), http.StatusNoContent)
	wantIn(t, mustGetBody(t, srv, "/settings"), `data-confirm-muted="removing tags, aliases or implications|deleting an image"`)
}

func TestTheseQuestionsCanBeTurnedOff(t *testing.T) {
	named := regexp.MustCompile(`(?:data-confirm-mute="|"ConfirmMute" ")([a-z ,]+)"`)
	got := map[string]int{}
	for _, files := range []fs.FS{web.FS, coreweb.FS} {
		err := fs.WalkDir(files, "templates", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			page, err := fs.ReadFile(files, p)
			for _, m := range named.FindAllStringSubmatch(string(page), -1) {
				got[path.Base(p)+": "+m[1]]++
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]int{
		"detail_danger_zone.html: deleting an image":                            1,
		"detail_sidebar.html: removing tags, aliases or implications":           2,
		"implication_group_header.html: removing tags, aliases or implications": 1,
		"implications_dialog.html: removing tags, aliases or implications":      1,
		"settings_page.html: removing tags, aliases or implications":            1,
		"tags_detail.html: removing tags, aliases or implications":              3,
	}
	if !maps.Equal(got, want) {
		t.Errorf("questions that can be turned off:\n%v\nwant:\n%v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
}
