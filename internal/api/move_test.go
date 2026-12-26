package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/jobs"
)

func TestMoveImage_MovesAndRenames(t *testing.T) {
	env := newTestEnv(t)
	id := env.createTestImage(t, "a.png", 12, 10)
	move := func(body string, want int) string {
		t.Helper()
		w := doJSON(env.mux, "POST", fmt.Sprintf("/api/v1/images/%d/move", id), []byte(body))
		mustCode(t, w, want)
		var out struct {
			Path string `json:"path"`
		}
		mustDecode(t, w, &out)
		return out.Path
	}
	for _, tc := range []struct{ body, want string }{
		{`{"folder":"trips/sea"}`, "trips/sea/a.png"},
		{`{"name":"b"}`, "trips/sea/b.png"},
		{`{"folder":"","name":"c.png"}`, "c.png"},
		{`{"folder":"{ext}","name":"{w}x{h}"}`, "png/12x10.png"},
	} {
		got := move(tc.body, http.StatusOK)
		if want := filepath.Join(env.galleryDir, filepath.FromSlash(tc.want)); got != want {
			t.Errorf("%s: path = %q, want %q", tc.body, got, want)
		}
		if _, stored, _, _, _ := env.imageRow(t, id); stored != got {
			t.Errorf("%s: the row holds %q, the answer says %q", tc.body, stored, got)
		}
		if _, err := os.Stat(got); err != nil {
			t.Error(err)
		}
	}

	for _, body := range []string{`{"folder":"../out"}`, `{"name":"x/y"}`, `{"name":".."}`, `{"folder":"{nope}"}`} {
		move(body, http.StatusUnprocessableEntity)
	}
	move(`{}`, http.StatusBadRequest)
	if err := env.handler.Jobs.Start(jobs.JobTypeSync); err != nil {
		t.Fatal(err)
	}
	move(`{"folder":"x"}`, http.StatusConflict)
	env.handler.Jobs.Complete("")
	mustCode(t, doJSON(env.mux, "POST", "/api/v1/images/999/move", []byte(`{"folder":"x"}`)), http.StatusNotFound)
}

func TestMoveImages_RunsOneJob(t *testing.T) {
	env := newTestEnv(t)
	var ids []string
	for i := range 3 {
		ids = append(ids, fmt.Sprint(env.createTestImage(t, fmt.Sprintf("m%d.png", i), 20+i, 10)))
	}
	post := func(body string, want int) string {
		t.Helper()
		w := doJSON(env.mux, "POST", "/api/v1/images/move", []byte(body))
		mustCode(t, w, want)
		return w.Body.String()
	}
	list := strings.Join(ids, ",")
	if got := post(`{"ids":[`+list+`,999],"folder":"all","template":"set-"}`, http.StatusNotFound); !strings.Contains(got, "image 999 not found") {
		t.Errorf("an unknown id = %s", got)
	}
	if env.handler.Jobs.Get() != nil {
		t.Error("a refused move started a job")
	}
	if got := post(`{"ids":[`+list+`,`+ids[0]+`],"folder":"all","template":"set-"}`, http.StatusAccepted); !strings.Contains(got, `"job":"move started"`) {
		t.Errorf("answer = %s", got)
	}
	if !env.handler.Jobs.WaitIdle(5 * time.Second) {
		t.Fatal("the move never ended")
	}
	if st := env.handler.Jobs.Get(); st == nil || st.Summary != "Moved 3 images." || st.Processed != 3 || st.Total != 3 {
		t.Errorf("job = %+v, want 3 of 3 moved once each", st)
	}
	got, err := db.QueryStrings(env.database.Read, `SELECT canonical_path FROM images ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for i, path := range got {
		if want := filepath.Join(env.galleryDir, "all", fmt.Sprintf("set-%02d.png", i+1)); path != want {
			t.Errorf("image %d is at %q, want %q", i, path, want)
		}
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}

	post(`{"ids":[`+list+`],"folder":"../out"}`, http.StatusUnprocessableEntity)
	post(`{"ids":[`+list+`],"template":"{nope}"}`, http.StatusUnprocessableEntity)
	post(`{"ids":[`+list+`]}`, http.StatusBadRequest)
	post(`{"ids":[],"folder":"x"}`, http.StatusBadRequest)
	post(`{"ids":[`+strings.Repeat("1,", api.MaxBatchIDs)+`1],"folder":"x"}`, http.StatusBadRequest)
	if err := env.handler.Jobs.Start(jobs.JobTypeSync); err != nil {
		t.Fatal(err)
	}
	post(`{"ids":[`+list+`],"folder":"x"}`, http.StatusConflict)
}
