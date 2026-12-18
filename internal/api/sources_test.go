package api

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
)

func TestDeleteSource_TakesOffWhatItAloneHeld(t *testing.T) {
	env := newTestEnv(t)
	quality := env.addPeer("quality", apitoken.ClassPlugin)
	id := env.createTestImage(t, "a.png", 12, 10)
	add := func(source string, names ...string) {
		t.Helper()
		var ids []int64
		for _, name := range names {
			tag, err := env.gallery.TagSvc.GetOrCreateTag(name, env.gallery.GeneralCategoryID)
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, tag.ID)
		}
		if _, err := env.gallery.TagSvc.AddTagsToOneImage(id, ids, source); err != nil {
			t.Fatal(err)
		}
	}
	add("plugin:quality", "blurry", "shared")
	add("danbooru", "shared")
	add("", "mine")
	add("plugin:other", "theirs")
	held := func() (out []string) {
		for _, tag := range loadImageTagsJSON(env.gallery, id) {
			if tag.Category == "general" {
				out = append(out, tag.Name)
			}
		}
		slices.Sort(out)
		return out
	}

	for _, source := range []string{"plugin:other", "user", "plugin:", "quality"} {
		mustCode(t, quality("DELETE", "/api/v1/sources/"+source, ""), http.StatusForbidden)
	}
	mustCode(t, env.do("DELETE", "/api/v1/sources/plugin:quality"), http.StatusForbidden)
	mustCode(t, env.addPeer("simple-edit", "")("DELETE", "/api/v1/sources/plugin:simple-edit", ""), http.StatusForbidden)
	if err := env.handler.jobs.Start(models.JobTypeSync); err != nil {
		t.Fatal(err)
	}
	mustCode(t, quality("DELETE", "/api/v1/sources/plugin:quality", ""), http.StatusConflict)
	env.handler.jobs.Complete("")
	if got := held(); len(got) != 4 {
		t.Fatalf("the refusals changed the tags: %v", got)
	}

	mustCode(t, quality("DELETE", fmt.Sprintf("/api/v1/sources/plugin:quality?gallery=%s", env.gallery.Name), ""), http.StatusAccepted)
	if !env.handler.jobs.WaitIdle(5 * time.Second) {
		t.Fatal("the removal never ended")
	}
	if got, want := held(), []string{"mine", "shared", "theirs"}; !slices.Equal(got, want) {
		t.Errorf("tags left = %v, want %v", got, want)
	}
	if n := countRows(t, env.database, "image_tag_sources WHERE source = 'plugin:quality'"); n != 0 {
		t.Errorf("%d claims left", n)
	}
	if st := env.handler.jobs.Get(); st == nil || st.Summary != "Removed 1 tag of plugin:quality." {
		t.Errorf("job = %+v", st)
	}
}
