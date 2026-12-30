package web

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/monbooru/internal/tagger"
)

func TestScheduleTableShowsOnceThereIsAChoice(t *testing.T) {
	srv := newTestServer(t)
	settings := func() string {
		t.Helper()
		w := do(srv, "GET", "/settings")
		mustCode(t, w, http.StatusOK)
		return w.Body.String()
	}
	if strings.Contains(settings(), `name="scope_action"`) {
		t.Error("a lone gallery with no list drew the table")
	}

	editConfig(srv, func(c *config.Config) { c.Schedule.Galleries = map[string][]string{schedule.ActionSyncGallery: {}} })
	wantIn(t, settings(), `name="every_sync_gallery"`)

	editConfig(srv, func(c *config.Config) { c.Schedule.Galleries = nil })
	addRemovableGallery(t, srv, "photos", filepath.Join(t.TempDir(), "photos"))
	body := settings()
	wantIn(t, body, `aria-label="Sync gallery: photos"`)

	wantIn(t, body, `title="no enabled tagger runs on this gallery"`)
	if strings.Contains(body, `name="every_lookup_ptr"`) {
		t.Error("the lookup columns drew while monloader is unpaired")
	}

	pairStubMonloader(t, srv, (&ptrStubHandler{}).handle)
	wantIn(t, settings(), `name="every_lookup_ptr"`)
}

func TestScheduleSaveReadsTheGalleryTable(t *testing.T) {
	srv := newTestServer(t)
	addRemovableGallery(t, srv, "photos", filepath.Join(t.TempDir(), "photos"))
	editConfig(srv, func(c *config.Config) {
		c.Schedule.Galleries = map[string][]string{config.ActionLookupPTR: {"photos"}, schedule.ActionSyncGallery: {"photos"}}
	})
	saveConfigFile(srv)

	mustCode(t, postForm(t, srv, "/settings/schedule", url.Values{
		"time":                   {"02:00"},
		"sync_gallery":           {"on"},
		"scope_action":           {"sync_gallery", "remove_orphans", "run_auto_taggers", "find_relation_pairs", "vacuum"},
		"every_sync_gallery":     {"on"},
		"on_sync_gallery":        {"photos"},
		"on_remove_orphans":      {"photos", "ghost", "photos"},
		"every_run_auto_taggers": {"on"},
		"on_vacuum":              {"default"},
	}), http.StatusOK)
	want := map[string][]string{
		schedule.ActionRemoveOrphans:     {"photos"},
		schedule.ActionFindRelationPairs: {},
		config.ActionLookupPTR:           {"photos"},
	}
	got := srv.Conf.Current().Schedule
	if !maps.EqualFunc(got.Galleries, want, slices.Equal) {
		t.Errorf("galleries = %#v, want %#v", got.Galleries, want)
	}
	if got.Time != "02:00" || !got.SyncGallery {
		t.Errorf("schedule = %+v, want the switches and time saved beside the table", got)
	}

	saved, err := config.File().Load(srv.ConfigPath, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.EqualFunc(saved.Schedule.Galleries, want, slices.Equal) {
		t.Errorf("saved galleries = %#v, want %#v", saved.Schedule.Galleries, want)
	}

	mustCode(t, postForm(t, srv, "/settings/schedule", url.Values{"time": {"02:00"}}), http.StatusOK)
	if got := srv.Conf.Current().Schedule.Galleries; !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("a save without the table changed the lists to %#v", got)
	}
}

func TestScheduleSaveKeepsTheLookupsItDidNotDraw(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) { c.Schedule.LookupPTR, c.Schedule.LookupBooru = true, true })

	mustCode(t, postForm(t, srv, "/settings/schedule", url.Values{"time": {"03:00"}}), http.StatusOK)
	if got := srv.Conf.Current().Schedule; !got.LookupPTR || !got.LookupBooru {
		t.Errorf("a save without the switches turned them off: %+v", got)
	}

	mustCode(t, postForm(t, srv, "/settings/schedule", url.Values{
		"time": {"03:00"}, "lookup_switches": {"1"}, "lookup_booru": {"on"},
	}), http.StatusOK)
	if got := srv.Conf.Current().Schedule; got.LookupPTR || !got.LookupBooru {
		t.Errorf("a save with the switches drawn: ptr=%v booru=%v, want false true", got.LookupPTR, got.LookupBooru)
	}
}

func TestGeneralSaveKeepsAnEnvPinnedKey(t *testing.T) {
	srv, path := newEnvPinnedServer(t, "MONBOORU_GALLERY_MAX_FILE_SIZE_MB", "300", func(file *config.Config) {
		file.Gallery.MaxFileSizeMB = 100
	})

	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, `value=this.value" disabled>`)
	wantIn(t, page, "Set by MONBOORU_GALLERY_MAX_FILE_SIZE_MB in the environment.")

	w := postForm(t, srv, "/settings/interface", url.Values{"page_size": {"25"}})
	mustCode(t, w, http.StatusOK)
	if got := srv.Conf.Current().Gallery.MaxFileSizeMB; got != 300 {
		t.Errorf("running max_file_size_mb = %d, want the environment's 300", got)
	}
	t.Setenv("MONBOORU_GALLERY_MAX_FILE_SIZE_MB", "")
	saved, err := config.File().Load(path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Gallery.MaxFileSizeMB != 100 || saved.UI.PageSize != 25 {
		t.Errorf("file holds max_file_size_mb=%d page_size=%d, want 100 and 25", saved.Gallery.MaxFileSizeMB, saved.UI.PageSize)
	}
}

func TestLocalWorkerToggleKeepsAnEnvPinnedKey(t *testing.T) {
	srv, _ := newEnvPinnedServer(t, "MONBOORU_TAGGER_LOCAL_WORKER", "true", func(file *config.Config) {
		file.Tagger.LocalWorker = false
	})
	w := postHTMXForm(t, srv, "/settings/workers/local/disable", url.Values{})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "Set by MONBOORU_TAGGER_LOCAL_WORKER.")
	if !srv.Conf.Current().Tagger.LocalWorker || w.Header().Get("HX-Trigger") != "" {
		t.Errorf("local_worker = %v, trigger = %q, want the environment's true kept", srv.Conf.Current().Tagger.LocalWorker, w.Header().Get("HX-Trigger"))
	}
}

func newEnvPinnedServer(t *testing.T, env, value string, edit func(*config.Config)) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "monbooru.toml")
	file := config.Default()
	file.Paths.DataPath = filepath.Join(dir, "data")
	file.Galleries[0].GalleryPath = filepath.Join(dir, "gallery")
	mustMkdirAll(t, file.Galleries[0].GalleryPath, 0o755)
	file.Gallery.WatchEnabled = false
	file.Server.BaseURL = "http://example.com"
	edit(file)
	if err := config.File().Save(file, path); err != nil {
		t.Fatal(err)
	}
	t.Setenv(env, value)
	cfg, err := config.File().Load(path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(persisted(cfg, path), path, jobs.NewManager(), testProfile, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv, path
}

func TestTheScheduleOffersALoneOnDemandWorker(t *testing.T) {
	t.Parallel()
	taggers := []tagger.TaggerStatus{{TaggerInstance: config.TaggerInstance{Name: "wd14", Enabled: true}}}
	view := func(ws ...tagger.WorkerView) scheduleAutotag {
		return scheduleAutotagView(&config.Config{}, taggers, ws)
	}
	if v := view(tagger.WorkerView{Name: "nas"}); v.ShowWorkers || v.OnDemand {
		t.Errorf("one standing worker: %+v, want no choice", v)
	}
	if v := view(tagger.WorkerView{Name: "rented", OnDemand: true}); !v.ShowWorkers || !v.OnDemand {
		t.Errorf("one on-demand worker: %+v, want it offered", v)
	}
	if v := view(tagger.WorkerView{Name: "nas"}, tagger.WorkerView{Name: "laptop"}); !v.ShowWorkers || v.OnDemand {
		t.Errorf("two standing workers: %+v, want a choice without the on-demand note", v)
	}
}

func TestScheduleAutotagFormKeepsWhatWasNotDrawn(t *testing.T) {
	t.Parallel()
	post := func(form url.Values) (*config.Config, string) {
		r := httptest.NewRequest(http.MethodPost, "/settings/schedule", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		cfg := &config.Config{Workers: []config.WorkerConfig{{Name: "gpu-box"}}}
		cfg.Schedule.SetAutotagOptions(config.ScheduleAutotag{Workers: []string{"gpu-box"}, Taggers: []string{"joytag"}})
		apply, refusal := scheduleAutotagForm(r)
		if refusal == "" {
			apply(cfg)
		}
		return cfg, refusal
	}
	for _, tc := range []struct {
		name    string
		form    url.Values
		refusal string
		want    config.ScheduleAutotag
	}{
		{"BlockNotDrawn", url.Values{}, "", config.ScheduleAutotag{Workers: []string{"gpu-box"}, Taggers: []string{"joytag"}}},
		{"OnlyTheLimitDrawn", url.Values{"autotag_opts": {"1"}, "autotag_max_images": {"500"}}, "",
			config.ScheduleAutotag{Workers: []string{"gpu-box"}, Taggers: []string{"joytag"}, MaxImages: 500}},
		{"EveryTaggerAnyWorker", url.Values{"autotag_opts": {"1"}, "autotag_taggers_drawn": {"1"}, "every_autotag_taggers": {"on"},
			"autotag_workers_drawn": {"1"}, "autotag_worker_mode": {"any"}}, "", config.ScheduleAutotag{}},
		{"NamedWorkersDropUnknown", url.Values{"autotag_opts": {"1"}, "autotag_workers_drawn": {"1"}, "autotag_worker_mode": {"named"},
			"autotag_worker": {"local", "gone", "gpu-box"}}, "", config.ScheduleAutotag{Workers: []string{"local", "gpu-box"}, Taggers: []string{"joytag"}}},
		{"NoWorkerTicked", url.Values{"run_auto_taggers": {"on"}, "autotag_opts": {"1"}, "autotag_workers_drawn": {"1"},
			"autotag_worker_mode": {"named"}}, "Tick a worker.", config.ScheduleAutotag{}},
		{"NoWorkerTickedWhileOff", url.Values{"autotag_opts": {"1"}, "autotag_workers_drawn": {"1"}, "autotag_worker_mode": {"named"}}, "",
			config.ScheduleAutotag{Workers: []string{"gpu-box"}, Taggers: []string{"joytag"}}},
		{"NoTaggerTicked", url.Values{"run_auto_taggers": {"on"}, "autotag_opts": {"1"}, "autotag_taggers_drawn": {"1"}}, "Tick a tagger.", config.ScheduleAutotag{}},
		{"BadLimit", url.Values{"autotag_opts": {"1"}, "autotag_max_images": {"0"}}, "The image limit must be a number above 0, or empty.", config.ScheduleAutotag{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, refusal := post(tc.form)
			if refusal != tc.refusal {
				t.Fatalf("refusal = %q, want %q", refusal, tc.refusal)
			}
			if refusal != "" {
				return
			}
			if got := cfg.Schedule.AutotagOptions(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("options = %+v, want %+v", got, tc.want)
			}
		})
	}
}
