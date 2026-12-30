package daily

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
)

type fakeHost struct {
	sched     config.ScheduleConfig
	galleries []string
	tagger    config.TaggerConfig
}

func (h *fakeHost) View() (schedule.SchedulePlan, []string) { return h.sched.Plan(), h.galleries }
func (h *fakeHost) MaxFileSizeMB() int                      { return 0 }
func (h *fakeHost) Config() *config.Config {
	return &config.Config{Schedule: h.sched, Tagger: h.tagger}
}
func (h *fakeHost) Naming(string) files.Naming      { return files.Naming{} }
func (h *fakeHost) MemoryMark() func(string)        { return func(string) {} }
func (h *fakeHost) PhaseLabel(action string) string { return action }
func (h *fakeHost) RunPhase(context.Context, string, string, string, func(int, int, string)) error {
	return nil
}

type fakeLookups struct{}

func (fakeLookups) Usable() bool   { return false }
func (fakeLookups) PTRReady() bool { return false }

func (fakeLookups) LookupPTR(context.Context, *gallery.Gallery) ([]string, error) {
	return nil, nil
}

func (fakeLookups) LookupOnline(context.Context, *gallery.Gallery) ([]string, error) {
	return nil, nil
}

func newTestScheduler(t *testing.T, sched config.ScheduleConfig) (*schedule.Scheduler, *fakeHost) {
	t.Helper()
	host := &fakeHost{sched: sched, galleries: []string{"default"}}
	return schedule.New(nil, nil, host, filepath.Join(t.TempDir(), "state.toml"), nil), host
}

func TestAutotagBacklogIsEachTaggersOwn(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := db.Bootstrap(d); err != nil {
		t.Fatal(err)
	}
	insert := func(name string, missing int, readBy ...string) int64 {
		t.Helper()
		res, err := d.Write.Exec(`INSERT INTO images (canonical_path, file_type, file_size, sha256, is_missing, ingested_at)
			VALUES (?, ?, 1, ?, ?, datetime('now'))`, "/g/"+name, item.ExtFileType(name), "sha-"+name, missing)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		for _, tg := range readBy {
			if _, err := d.Write.Exec(`INSERT INTO image_tagger_runs (image_id, tagger_name, tagged_at) VALUES (?, ?, '2026-01-01T00:00:00Z')`, id, tg); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	fresh := insert("fresh.png", 0)
	insert("both.png", 0, "wd", "joy")
	wdOnly := insert("wd-only.png", 0, "wd")
	insert("gone.png", 1)
	video := insert("clip.mp4", 0)
	still := insert("photo.avif", 0, "joy")

	check := func(label string, ffmpeg bool, limit int, want ...autotagGroup) {
		t.Helper()
		got, _, err := autotagBacklog(d, ffmpeg, []string{"wd", "joy"}, limit, 0)
		if err != nil {
			t.Fatal(err)
		}
		same := len(got) == len(want)
		for i := 0; same && i < len(got); i++ {
			same = slices.Equal(got[i].taggers, want[i].taggers) && slices.Equal(got[i].ids, want[i].ids)
		}
		if !same {
			t.Errorf("%s: backlog = %+v, want %+v", label, got, want)
		}
	}
	check("with ffmpeg", true, 0,
		autotagGroup{[]string{"wd", "joy"}, []int64{fresh, video}},
		autotagGroup{[]string{"joy"}, []int64{wdOnly}},
		autotagGroup{[]string{"wd"}, []int64{still}})
	check("without ffmpeg a video or an ffmpeg still would be skipped unread every night", false, 0,
		autotagGroup{[]string{"wd", "joy"}, []int64{fresh}},
		autotagGroup{[]string{"joy"}, []int64{wdOnly}})
	check("the limit counts images, lowest ids first", true, 2,
		autotagGroup{[]string{"wd", "joy"}, []int64{fresh}},
		autotagGroup{[]string{"joy"}, []int64{wdOnly}})
}

func eightImages(t *testing.T, broken int) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := db.Bootstrap(d); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var good bytes.Buffer
	if err := png.Encode(&good, image.NewRGBA(image.Rect(0, 0, 16, 12))); err != nil {
		t.Fatal(err)
	}
	for i := range 8 {
		data := good.Bytes()
		if i < broken {
			data = []byte("truncated download")
		}
		path := filepath.Join(dir, fmt.Sprintf("%d.png", i))
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Write.Exec(`INSERT INTO images (canonical_path, file_type, file_size, sha256, is_missing, ingested_at)
			VALUES (?, 'png', 1, ?, 0, datetime('now'))`, path, fmt.Sprintf("sha-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestACappedAutotagTakesTheBacklogFromWhereTheLastRunStopped(t *testing.T) {
	d := eightImages(t, 3)
	taggertest.Use(t, map[string][]string{"stub": {"landscape"}})
	mgr := jobs.NewManager()
	s, host := newTestScheduler(t, config.ScheduleConfig{Autotag: &config.ScheduleAutotag{MaxImages: 3}})
	ps := AddSteps(s, fakeLookups{}, host.Config)
	s.Jobs = mgr
	host.tagger.Taggers = []config.TaggerInstance{{Name: "stub", Enabled: true, ConfidenceThreshold: 0.35}}
	cx, err := gallery.New(files.Handle{Name: "default", DB: d})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 8, 23, 1, 0, 0, 0, time.UTC)
	s.SaveRun(at)

	for night, want := range []struct {
		stamped []int64
		line    string
	}{
		{nil, "[default] Auto-tag: 0 images, 3 skipped, "},
		{[]int64{4, 5, 6}, "[default] Auto-tag: 3 images (fake 3), "},
		{[]int64{4, 5, 6, 7, 8}, "[default] Auto-tag: 2 images (fake 2), 1 skipped, "},
	} {
		ps.clearLookup()
		r, err := mgr.Reserve()
		if err != nil {
			t.Fatal(err)
		}
		if err := ps.autotag(s, r, cx); err != nil {
			t.Fatalf("night %d: %v", night+1, err)
		}
		r.Release()
		stamped, err := db.QueryIDs(d.Read, `SELECT image_id FROM image_tagger_runs ORDER BY image_id`)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(stamped, want.stamped) {
			t.Errorf("night %d: images read = %v, want %v", night+1, stamped, want.stamped)
		}
		if lines := ps.Status().AutotagInfo; len(lines) != 1 || !strings.HasPrefix(lines[0], want.line) {
			t.Errorf("night %d: status = %q, want %q and the time", night+1, lines, want.line)
		}
	}
	if st := s.ReadState(); !s.LastRun().Equal(at) || autotagAfter(st[autotagAfterKey])["default"] != 1 {
		t.Errorf("state = %+v, want the last run kept and the place after image 1", st)
	}
	host.sched.Autotag = nil
	r, err := mgr.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	if err := ps.autotag(s, r, cx); err != nil {
		t.Fatal(err)
	}
	if st := s.ReadState(); st[autotagAfterKey] != nil {
		t.Errorf("state after a run nothing cut = %+v, want no place kept", st)
	}
}

func TestACancelledCappedAutotagKeepsItsPlace(t *testing.T) {
	d := eightImages(t, 0)
	w := taggertest.Use(t, map[string][]string{"stub": {"landscape"}})
	mgr := jobs.NewManager()
	s, host := newTestScheduler(t, config.ScheduleConfig{Autotag: &config.ScheduleAutotag{MaxImages: 3}})
	ps := AddSteps(s, fakeLookups{}, host.Config)
	s.Jobs = mgr
	host.tagger.Taggers = []config.TaggerInstance{{Name: "stub", Enabled: true, ConfidenceThreshold: 0.35}}
	cx, err := gallery.New(files.Handle{Name: "default", DB: d})
	if err != nil {
		t.Fatal(err)
	}
	s.Keep(autotagAfterKey, func(any) any { return map[string]int64{"default": 2} })
	r, err := mgr.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Release()
	blocked := w.Block()
	go func() {
		<-blocked
		mgr.Cancel()
	}()
	if err := ps.autotag(s, r, cx); err != nil {
		t.Fatal(err)
	}
	if got := autotagAfter(s.Kept(autotagAfterKey))["default"]; got != 2 {
		t.Errorf("place = %d after a cancelled run, want the 2 it had", got)
	}
}

func TestAScheduleNamingNoWorkerLeavesOutATaggerOnlyAnOnDemandWorkerHolds(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := db.Bootstrap(d); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "pic.png")
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 16, 12))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pic.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Write.Exec(`INSERT INTO images (canonical_path, file_type, file_size, sha256, is_missing, ingested_at)
		VALUES (?, 'png', 1, 'sha', 0, datetime('now'))`, path); err != nil {
		t.Fatal(err)
	}

	defs := []tagger.WorkerDef{{Name: "nas"}, {Name: "rented", OnDemand: true}}
	taggertest.UsePool(t, map[string][]string{"wd": {"landscape"}}, defs[:1]...)
	taggertest.UsePool(t, map[string][]string{"px": {"sky"}}, defs[1:]...)
	p := tagger.NewPool("")
	p.Set(defs)
	p.Refresh(context.Background())
	if err := p.Wake(context.Background(), []string{"rented"}, nil); err != nil {
		t.Fatal(err)
	}
	tagger.SetPool(p)

	mgr := jobs.NewManager()
	s, host := newTestScheduler(t, config.ScheduleConfig{})
	ps := AddSteps(s, fakeLookups{}, host.Config)
	s.Jobs = mgr
	host.tagger.Taggers = []config.TaggerInstance{{Name: "wd", Enabled: true, ConfidenceThreshold: 0.35}, {Name: "px", Enabled: true, ConfidenceThreshold: 0.35}}
	cx, err := gallery.New(files.Handle{Name: "default", DB: d})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		workers []string
		want    string
	}{
		{nil, "wd"},
		{nil, "wd"},
		{[]string{"rented"}, "px,wd"},
	} {
		host.sched.Autotag = &config.ScheduleAutotag{Workers: step.workers}
		r, err := mgr.Reserve()
		if err != nil {
			t.Fatal(err)
		}
		if err := ps.autotag(s, r, cx); err != nil {
			t.Fatalf("workers %v: %v", step.workers, err)
		}
		r.Release()
		var got string
		if err := d.Read.QueryRow(`SELECT COALESCE(group_concat(tagger_name), '') FROM (SELECT tagger_name FROM image_tagger_runs ORDER BY 1)`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != step.want {
			t.Errorf("workers %v: read by %q, want %q", step.workers, got, step.want)
		}
		line := "[default] Auto-tag: px left out, only an on-demand worker holds it."
		if lines := ps.Status().AutotagInfo; slices.Contains(lines, line) != (step.workers == nil) {
			t.Errorf("workers %v: status = %q", step.workers, lines)
		}
		ps.clearLookup()
	}
}

func TestAScheduleNamingWorkersLeavesOutATaggerNoneOfThemHolds(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := db.Bootstrap(d); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "pic.png")
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 16, 12))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pic.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Write.Exec(`INSERT INTO images (canonical_path, file_type, file_size, sha256, is_missing, ingested_at)
		VALUES (?, 'png', 1, 'sha', 0, datetime('now'))`, path); err != nil {
		t.Fatal(err)
	}

	defs := []tagger.WorkerDef{{Name: "nas"}, {Name: "gamma"}}
	taggertest.UsePool(t, map[string][]string{"wd": {"landscape"}}, defs[:1]...)
	taggertest.UsePool(t, map[string][]string{"px": {"sky"}}, defs[1:]...)
	p := tagger.NewPool("")
	p.Set(defs)
	p.Refresh(context.Background())
	tagger.SetPool(p)

	mgr := jobs.NewManager()
	s, host := newTestScheduler(t, config.ScheduleConfig{Autotag: &config.ScheduleAutotag{Workers: []string{"gamma"}}})
	ps := AddSteps(s, fakeLookups{}, host.Config)
	s.Jobs = mgr
	host.tagger.Taggers = []config.TaggerInstance{{Name: "wd", Enabled: true, ConfidenceThreshold: 0.35}, {Name: "px", Enabled: true, ConfidenceThreshold: 0.35}}
	cx, err := gallery.New(files.Handle{Name: "default", DB: d})
	if err != nil {
		t.Fatal(err)
	}
	r, err := mgr.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Release()
	if err := ps.autotag(s, r, cx); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := d.Read.QueryRow(`SELECT COALESCE(group_concat(tagger_name), '') FROM image_tagger_runs`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "px" {
		t.Errorf("read by %q, want px only", got)
	}
	if lines := ps.Status().AutotagInfo; !slices.Contains(lines, "[default] Auto-tag: wd left out, no ticked worker holds it.") {
		t.Errorf("status = %q, want wd said left out", lines)
	}
}

func TestWorkersUpKeepsTheNamedWorkersThatCanTakeAJob(t *testing.T) {
	t.Parallel()
	up := []tagger.JobWorker{{Name: "local"}, {Name: "beta"}}
	if got := workersUp([]string{"alpha", "beta"}, up); !slices.Equal(got, []string{"beta"}) {
		t.Errorf("workersUp = %v, want [beta]", got)
	}
	if got := workersUp([]string{"alpha"}, up); got != nil {
		t.Errorf("workersUp = %v, want none", got)
	}
	if got := offline([]string{"alpha"}); got != "alpha is offline" {
		t.Errorf("offline = %q", got)
	}
	if got := offline([]string{"alpha", "gamma"}); got != "none of alpha, gamma is up" {
		t.Errorf("offline = %q", got)
	}
}
