package api

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monwire/loader"
)

func TestListCollections_CountsSortsFiltersAndPages(t *testing.T) {
	env := newTestEnv(t)
	size := 10
	file := func(name, collection string) int64 {
		t.Helper()
		size++
		id := env.createTestImage(t, name, size, size)
		body := fmt.Appendf(nil, `{"collection":%q}`, collection)
		mustCode(t, doJSON(env.mux, "PATCH", fmt.Sprintf("/api/v1/images/%d", id), body), http.StatusOK)
		return id
	}
	file("a1.png", "Beach Trip")
	file("a2.png", "Beach Trip")
	file("a3.png", "Beach Trip")
	file("b1.png", "alps")
	gone := file("c1.png", "Lost Album")
	mustExec(t, env.database.Write, `UPDATE images SET is_missing = 1 WHERE id = ?`, gone)

	type page struct {
		Total   int                      `json:"total"`
		Results []api.CollectionResponse `json:"results"`
	}
	list := func(query string) page {
		t.Helper()
		w := env.do("GET", "/api/v1/collections?"+query)
		mustCode(t, w, http.StatusOK)
		var p page
		mustDecode(t, w, &p)
		for i := range p.Results {
			if p.Results[i].ID == 0 {
				t.Errorf("%s: %s has no id", query, p.Results[i].Name)
			}
			p.Results[i].ID = 0
		}
		return p
	}

	if got := list(""); got.Total != 2 || !slices.Equal(got.Results, []api.CollectionResponse{{Name: "Beach Trip", Count: 3}, {Name: "alps", Count: 1}}) {
		t.Errorf("default = %+v, want both live collections, biggest first", got)
	}
	if got := list("sort=name"); !slices.Equal(got.Results, []api.CollectionResponse{{Name: "alps", Count: 1}, {Name: "Beach Trip", Count: 3}}) {
		t.Errorf("sort=name = %+v, want case-insensitive name order", got)
	}
	if got := list("q=BEACH"); got.Total != 1 || len(got.Results) != 1 || got.Results[0].Name != "Beach Trip" {
		t.Errorf("q=BEACH = %+v, want the one match", got)
	}
	if got := list("limit=1&page=2"); got.Total != 2 || len(got.Results) != 1 || got.Results[0].Name != "alps" {
		t.Errorf("page 2 = %+v, want the second collection", got)
	}
	if got := list("q=nothing_like_it"); got.Total != 0 || got.Results == nil || len(got.Results) != 0 {
		t.Errorf("no match = %+v, want an empty page", got)
	}
}

type collectionEnv struct {
	*testEnv
	ids []int64
	col api.CollectionResponse
}

func newCollectionEnv(t *testing.T) *collectionEnv {
	t.Helper()
	env := &collectionEnv{testEnv: newTestEnv(t)}
	for i := range 3 {
		env.ids = append(env.ids, env.createTestImage(t, fmt.Sprintf("m%d.png", i), 10+i, 10))
	}
	mustCode(t, doJSON(env.mux, "PATCH", fmt.Sprintf("/api/v1/images/%d", env.ids[0]), []byte(`{"collection":"Beach"}`)), http.StatusOK)
	env.col = env.list(t)[0]
	return env
}

func (e *collectionEnv) list(t *testing.T) []api.CollectionResponse {
	t.Helper()
	w := e.do("GET", "/api/v1/collections?sort=name")
	mustCode(t, w, http.StatusOK)
	var p struct {
		Results []api.CollectionResponse `json:"results"`
	}
	mustDecode(t, w, &p)
	return p.Results
}

func (e *collectionEnv) call(t *testing.T, method, path, body string, want int) api.CollectionResponse {
	t.Helper()
	w := doJSON(e.mux, method, fmt.Sprintf("/api/v1/collections/%d%s", e.col.ID, path), []byte(body))
	mustCode(t, w, want)
	var out api.CollectionResponse
	if want == http.StatusOK {
		mustDecode(t, w, &out)
	}
	if want == http.StatusAccepted {
		if !strings.Contains(w.Body.String(), `"job":"collection `) {
			t.Errorf("%s %s = %s, want a job", method, path, w.Body.String())
		}
		if !e.handler.Jobs.WaitIdle(5 * time.Second) {
			t.Fatal("the job never ended")
		}
	}
	return out
}

func TestCollectionByID_RenamesAndDissolvesAsJobs(t *testing.T) {
	env := newCollectionEnv(t)
	if got := env.call(t, "GET", "", "", http.StatusOK); got != env.col || got.Name != "Beach" || got.Count != 1 {
		t.Errorf("GET = %+v, want %+v", got, env.col)
	}
	if got := env.call(t, "PATCH", "", `{"name":"Beach"}`, http.StatusOK); got != env.col {
		t.Errorf("a rename to its own name = %+v", got)
	}
	env.call(t, "PATCH", "", `{"name":" Sea "}`, http.StatusAccepted)
	if got := env.call(t, "GET", "", "", http.StatusOK); got.Name != "Sea" || got.Count != 1 {
		t.Errorf("after the rename = %+v, want Sea under the same id", got)
	}
	env.call(t, "PATCH", "", `{"name":" "}`, http.StatusBadRequest)
	env.call(t, "PATCH", "", `{"name":"`+strings.Repeat("a", loader.MaxCollection+1)+`"}`, http.StatusBadRequest)

	if err := env.handler.Jobs.Start(jobs.JobTypeSync); err != nil {
		t.Fatal(err)
	}
	env.call(t, "PATCH", "", `{"name":"Other"}`, http.StatusConflict)
	env.call(t, "DELETE", "", "", http.StatusConflict)
	env.handler.Jobs.Complete("")

	env.call(t, "DELETE", "", "", http.StatusAccepted)
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		env.call(t, method, "", `{"name":"x"}`, http.StatusNotFound)
	}
}

func TestCollectionByID_AddsRemovesAndOrders(t *testing.T) {
	env := newCollectionEnv(t)
	a, b, c := env.ids[0], env.ids[1], env.ids[2]
	order := func() string {
		t.Helper()
		got, err := db.QueryStrings(env.database.Read,
			`SELECT image_id || ':' || COALESCE(position, '-') FROM image_collections ORDER BY position IS NULL, position, image_id`)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(got, " ")
	}
	if got := env.call(t, "POST", "/images", fmt.Sprintf(`{"ids":[%d,%d,999]}`, a, b), http.StatusOK); got.Count != 2 || got.ID != env.col.ID {
		t.Errorf("add = %+v, want 2 members", got)
	}
	env.call(t, "POST", "/images", fmt.Sprintf(`{"ids":[%d,%d,999],"position":5}`, c, a), http.StatusOK)
	if got, want := order(), fmt.Sprintf("%d:5 %d:6 %d:-", c, a, b); got != want {
		t.Errorf("after an add at 5: %s, want %s", got, want)
	}
	for _, position := range []int{-5, 0, api.MaxPosition + 1, math.MaxInt64} {
		env.call(t, "POST", "/images", fmt.Sprintf(`{"ids":[%d,%d],"position":%d}`, a, b, position), http.StatusBadRequest)
	}
	if got, want := order(), fmt.Sprintf("%d:5 %d:6 %d:-", c, a, b); got != want {
		t.Errorf("after the refused adds: %s, want %s", got, want)
	}
	env.call(t, "PUT", "/order", fmt.Sprintf(`{"ids":[%d,%d]}`, b, c), http.StatusOK)
	if got, want := order(), fmt.Sprintf("%d:1 %d:2 %d:-", b, c, a); got != want {
		t.Errorf("after an order: %s, want %s", got, want)
	}
	tooMany := `{"ids":[` + strings.Repeat("1,", api.MaxBatchIDs) + `1]}`
	for _, body := range []string{`{}`, `{"ids":[]}`, tooMany, `nope`} {
		env.call(t, "POST", "/images", body, http.StatusBadRequest)
		env.call(t, "DELETE", "/images", body, http.StatusBadRequest)
	}
	env.call(t, "PUT", "/order", `{}`, http.StatusBadRequest)
	if got := env.call(t, "DELETE", "/images", fmt.Sprintf(`{"ids":[%d,%d,%d]}`, a, b, c), http.StatusOK); got.Count != 0 {
		t.Errorf("remove = %+v, want none left", got)
	}
	env.call(t, "POST", "/images", fmt.Sprintf(`{"ids":[%d]}`, a), http.StatusNotFound)
	env.call(t, "DELETE", "/images", fmt.Sprintf(`{"ids":[%d]}`, a), http.StatusNotFound)
	env.call(t, "PUT", "/order", fmt.Sprintf(`{"ids":[%d]}`, a), http.StatusNotFound)
}

func TestCollectionByID_AnAddAtAPositionMovesTheOthersDown(t *testing.T) {
	env := newCollectionEnv(t)
	a, b, c := env.ids[0], env.ids[1], env.ids[2]
	d := env.createTestImage(t, "m3.png", 14, 10)
	env.call(t, "POST", "/images", fmt.Sprintf(`{"ids":[%d]}`, b), http.StatusOK)
	env.call(t, "PUT", "/order", fmt.Sprintf(`{"ids":[%d,%d]}`, a, b), http.StatusOK)
	env.call(t, "POST", "/images", fmt.Sprintf(`{"ids":[999,%d,%d,%d],"position":1}`, c, d, c), http.StatusOK)
	got, err := db.QueryStrings(env.database.Read, `SELECT image_id || ':' || position FROM image_collections ORDER BY position`)
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("%d:1 %d:2 %d:3 %d:4", c, d, a, b); strings.Join(got, " ") != want {
		t.Errorf("order = %s, want %s", strings.Join(got, " "), want)
	}
	var home int
	if err := env.database.Read.QueryRow(`SELECT series_order FROM images WHERE id = ?`, a).Scan(&home); err != nil || home != 3 {
		t.Errorf("the home position of the first member = %d, %v, want 3", home, err)
	}
}

func TestCollectionNamesHoldNoControlCharacter(t *testing.T) {
	env := newCollectionEnv(t)
	env.call(t, "PATCH", "", `{"name":"bad\nname"}`, http.StatusBadRequest)
	mustCode(t, doJSON(env.mux, "PATCH", fmt.Sprintf("/api/v1/images/%d", env.ids[1]), []byte(`{"collection":"bad\u0007bell"}`)), http.StatusBadRequest)
	if got := env.call(t, "GET", "", "", http.StatusOK); got.Name != "Beach" || got.Count != 1 {
		t.Errorf("after the refusals = %+v", got)
	}
}
