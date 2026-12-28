package api

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestSearchOmissionsAreDocumented(t *testing.T) {
	env := newTestEnv(t)
	id := env.createTestImage(t, "omitted.png", 10, 10)
	mustExec(t, env.database.Write, `INSERT INTO image_sources (image_id, site, post_id, url) VALUES (?, 'danbooru', '1', 'https://d.example/1'), (?, 'gelbooru', '2', 'https://g.example/2')`, id, id)
	mustExec(t, env.database.Write, `INSERT INTO image_annotations (image_id, x, y, w, h, body) VALUES (?, 1, 1, 2, 2, 'hi')`, id)
	mustExec(t, env.database.Write, `INSERT INTO image_collections (image_id, name) VALUES (?, 'c')`, id)
	get := func(path string, v any) {
		if err := json.Unmarshal(env.do("GET", path).Body.Bytes(), v); err != nil {
			t.Fatal(err)
		}
	}
	var one map[string]any
	var page struct{ Results []map[string]any }
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct{ Description string }
			}
		}
	}
	get(fmt.Sprintf("/api/v1/images/%d", id), &one)
	get("/api/v1/images/search", &page)
	get("/api/v1/openapi.json", &spec)
	for _, f := range []string{"sources", "annotations", "collections"} {
		if one[f] == nil {
			t.Errorf("single GET carries no %s", f)
		}
	}
	if got := page.Results[0]["sources"]; !reflect.DeepEqual(got, one["sources"]) {
		t.Errorf("search sources = %v, want %v", got, one["sources"])
	}
	for f := range one {
		_, listed := page.Results[0][f]
		said := strings.Contains(spec.Components.Schemas["Image"].Properties[f].Description, "Absent from search results")
		if listed == said {
			t.Errorf("%s: in search %v, documented absent %v", f, listed, said)
		}
	}
}
