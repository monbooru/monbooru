package schedule

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
)

func TestParseTime_Table(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in          string
		wantHour    int
		wantMinute  int
		wantErr     bool
		description string
	}{
		{"00:00", 0, 0, false, "midnight"},
		{"23:59", 23, 59, false, "last minute of day"},
		{"01:30", 1, 30, false, "mid-morning"},
		{"24:00", 0, 0, true, "hour out of range"},
		{"12:60", 0, 0, true, "minute out of range"},
		{"noon", 0, 0, true, "not a time"},
		{"12", 0, 0, true, "missing colon"},
		{"", 0, 0, true, "empty"},
	}
	for _, tc := range tests {
		t.Run(tc.description, func(t *testing.T) {
			got, err := parseTime(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Errorf("%q: expected error", tc.in)
				}
				return
			}
			if err != nil {
				t.Errorf("%q: unexpected error %v", tc.in, err)
			}
			if got.hour != tc.wantHour || got.minute != tc.wantMinute {
				t.Errorf("%q: got {%d,%d}, want {%d,%d}", tc.in, got.hour, got.minute, tc.wantHour, tc.wantMinute)
			}
		})
	}
}

func TestClockWakeSkipsASlotSleptThrough(t *testing.T) {
	next := time.Date(2026, 8, 24, 1, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		name         string
		now          time.Time
		wait         time.Duration
		fire, missed bool
	}{
		{"hours ahead waits a minute", next.Add(-7 * time.Hour), time.Minute, false, false},
		{"seconds ahead waits the rest", next.Add(-20 * time.Second), 20 * time.Second, false, false},
		{"on time fires", next.Add(5 * time.Second), 0, true, false},
		{"seven hours late was slept through", next.Add(7 * time.Hour), 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wait, fire, missed := clockWake(next, tc.now)
			if wait != tc.wait || fire != tc.fire || missed != tc.missed {
				t.Errorf("clockWake = (%v, %v, %v), want (%v, %v, %v)", wait, fire, missed, tc.wait, tc.fire, tc.missed)
			}
		})
	}
}

type testSchedule struct {
	Time, Mode                 string
	SyncGallery, RemoveOrphans bool
	Plugins                    []string
	Galleries                  map[string][]string
}

func (c testSchedule) Plan() SchedulePlan {
	actions := append([]string{ActionSyncGallery, ActionRemoveOrphans, ActionFindRelationPairs}, c.Plugins...)
	var on []string
	if c.SyncGallery {
		on = append(on, ActionSyncGallery)
	}
	if c.RemoveOrphans {
		on = append(on, ActionRemoveOrphans)
	}
	return SchedulePlan{Time: c.Time, Mode: c.Mode, Actions: actions, On: append(on, c.Plugins...), Plugins: c.Plugins, Galleries: c.Galleries}
}

type fakeHost struct {
	sched     testSchedule
	galleries []string
}

func (h *fakeHost) View() (SchedulePlan, []string) { return h.sched.Plan(), h.galleries }
func (h *fakeHost) MaxFileSizeMB() int             { return 0 }
func (h *fakeHost) Naming(string) files.Naming     { return files.Naming{} }
func (h *fakeHost) MemoryMark() func(string)       { return func(string) {} }
func (h *fakeHost) PhaseLabel(action string) string {
	return action
}
func (h *fakeHost) RunPhase(context.Context, string, string, string, func(int, int, string)) error {
	return nil
}

func newTestScheduler(t *testing.T, sched testSchedule) (*Scheduler, *fakeHost) {
	t.Helper()
	host := &fakeHost{sched: sched, galleries: []string{"default"}}
	return New(nil, nil, host, filepath.Join(t.TempDir(), "state.toml"), nil), host
}

func TestNextFire(t *testing.T) {
	t.Parallel()
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 4, day, hour, minute, 0, 0, time.Local) }
	for _, tc := range []struct {
		name      string
		sched     testSchedule
		now, want time.Time
	}{
		{"TodayStillAhead", testSchedule{Time: "23:59", SyncGallery: true}, at(19, 8, 0), at(19, 23, 59)},
		{"TodayPassedRollsToTomorrow", testSchedule{Time: "01:00", RemoveOrphans: true}, at(19, 10, 0), at(20, 1, 0)},
		{"NothingEnabledReturnsFalse", testSchedule{Time: "01:00"}, at(19, 8, 0), time.Time{}},
		{"InvalidTimeReturnsFalse", testSchedule{Time: "not-a-time", SyncGallery: true}, at(19, 8, 0), time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newTestScheduler(t, tc.sched)
			got, ok := s.NextFire(tc.now)
			if wantOK := !tc.want.IsZero(); ok != wantOK || ok && !got.Equal(tc.want) {
				t.Errorf("NextFire(%s) = %s, %v; want %s", tc.now, got, ok, tc.want)
			}
		})
	}
}

func TestShouldCatchUp(t *testing.T) {
	now := time.Date(2026, 8, 24, 9, 0, 0, 0, time.Local)
	enabled := testSchedule{SyncGallery: true, Time: "01:00"}
	yesterday := now.Add(-25 * time.Hour)
	thisMorning := now.Add(-2 * time.Hour)

	yesterdayJustLater := now.Add(-23*time.Hour - 55*time.Minute)

	cases := []struct {
		name string
		mode string
		last time.Time
		want bool
	}{
		{"at_time never catches up", ScheduleAtTime, time.Time{}, false},
		{"off never catches up", ScheduleOff, time.Time{}, false},
		{"catchup runs a missed day", ScheduleAtTimeCatchup, yesterday, true},
		{"catchup skips a day already run", ScheduleAtTimeCatchup, thisMorning, false},
		{"catchup runs a new day less than 24h after the last", ScheduleAtTimeCatchup, yesterdayJustLater, true},
		{"on_start runs a new day less than 24h after the last", ScheduleOnStart, yesterdayJustLater, true},
		{"catchup runs when nothing was ever recorded", ScheduleAtTimeCatchup, time.Time{}, true},
		{"on_start runs at most once a day", ScheduleOnStart, thisMorning, false},
		{"on_start runs when the day has turned", ScheduleOnStart, yesterday, true},

		{"an unknown mode is at_time", "sometimes", yesterday, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sched := enabled
			sched.Mode = tc.mode
			if got := shouldCatchUp(sched.Plan(), []string{"default"}, tc.last, now); got != tc.want {
				t.Errorf("shouldCatchUp = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("catchup skips an evening slot that ran last night", func(t *testing.T) {
		sched := enabled
		sched.Mode, sched.Time = ScheduleAtTimeCatchup, "22:00"
		lastNight := time.Date(2026, 8, 23, 22, 0, 0, 0, time.Local)
		if shouldCatchUp(sched.Plan(), []string{"default"}, lastNight, now) {
			t.Error("a morning boot owed the evening pass that already ran")
		}
		if !shouldCatchUp(sched.Plan(), []string{"default"}, lastNight.AddDate(0, 0, -1), now) {
			t.Error("the evening pass missed last night was not owed")
		}
	})
}

func TestStatusReadsThePersistedLastRun(t *testing.T) {
	s, _ := newTestScheduler(t, testSchedule{})
	at := time.Date(2026, 9, 20, 3, 17, 0, 0, time.UTC)
	s.SaveRun(at)
	if got := s.Status().LastRun; !got.Equal(at) {
		t.Errorf("last run = %v, want the stored %v", got, at)
	}
}

func TestShouldCatchUpNeedsAnEnabledAction(t *testing.T) {
	sched := testSchedule{Mode: ScheduleAtTimeCatchup}
	if shouldCatchUp(sched.Plan(), []string{"default"}, time.Time{}, time.Now()) {
		t.Error("caught up with every action off")
	}
}

func TestAnActionTickedForNoGalleryArmsNothing(t *testing.T) {
	sched := testSchedule{
		Time: "01:00", Mode: ScheduleAtTimeCatchup, SyncGallery: true,
		Galleries: map[string][]string{ActionSyncGallery: {}},
	}
	s, _ := newTestScheduler(t, sched)

	if shouldCatchUp(sched.Plan(), []string{"default"}, time.Time{}, time.Now()) {
		t.Error("caught up with no gallery ticked")
	}
	st := s.Status()
	if !st.NextRun.IsZero() {
		t.Errorf("next run = %v, want none", st.NextRun)
	}
	if !strings.Contains(st.NextRunNote, "no gallery is ticked for the actions that are on") {
		t.Errorf("note = %q", st.NextRunNote)
	}
}

func TestClockFireSkipsADayTheCatchUpAlreadyRan(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name    string
		mode    string
		last    time.Time
		catchUp time.Time
		want    bool
	}{
		{"never run", ScheduleAtTimeCatchup, time.Time{}, time.Time{}, true},
		{"catch-up covered today", ScheduleAtTimeCatchup, now, now, false},
		{"catch-up was yesterday", ScheduleAtTimeCatchup, now.AddDate(0, 0, -1), now.AddDate(0, 0, -1), true},
		{"manual run only", ScheduleAtTimeCatchup, now, time.Time{}, true},
		{"catch-up fired but recorded nothing", ScheduleAtTimeCatchup, now.AddDate(0, 0, -1), now, true},
		{"no catch-up in this mode", ScheduleAtTime, now, now, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestScheduler(t, testSchedule{Time: "01:00", Mode: tc.mode, SyncGallery: true})
			if !tc.last.IsZero() {
				s.SaveRun(tc.last)
			}
			if !tc.catchUp.IsZero() {
				s.markCatchUpDay(tc.catchUp)
			}
			if got := s.clockFireOwed(now); got != tc.want {
				t.Errorf("clockFireOwed = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNextFireSkipsTheDayTheCatchUpTook(t *testing.T) {
	s, _ := newTestScheduler(t, testSchedule{Time: "23:00", Mode: ScheduleAtTimeCatchup, SyncGallery: true})
	now := time.Date(2026, 8, 30, 9, 0, 0, 0, time.Local)

	s.SaveRun(now)
	fire, ok := s.NextFire(now)
	if !ok || fire.Day() != now.Day() {
		t.Fatalf("after a manual run the next fire is still today: got %v ok=%v", fire, ok)
	}

	s.markCatchUpDay(now)
	fire, ok = s.NextFire(now)
	if !ok || fire.Day() == now.Day() {
		t.Errorf("next fire = %v, want tomorrow once the catch-up took today", fire)
	}
}

func TestModeGatesTheClockTrigger(t *testing.T) {
	s, host := newTestScheduler(t, testSchedule{})
	for mode, wantFire := range map[string]bool{
		ScheduleAtTime:        true,
		ScheduleAtTimeCatchup: true,
		ScheduleOnStart:       false,
		ScheduleOff:           false,
	} {
		host.sched = testSchedule{Time: "01:00", Mode: mode, SyncGallery: true}
		if _, ok := s.NextFire(time.Now()); ok != wantFire {
			t.Errorf("mode %q: fires = %v, want %v", mode, ok, wantFire)
		}
	}
}

func TestStatusNamesWhatStoppedTheClock(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
		sync bool
		want string
	}{
		{"never", ScheduleOff, true, "the schedule is off"},
		{"startup only", ScheduleOnStart, true, "runs at startup only"},
		{"nothing ticked", ScheduleAtTime, false, "every action is off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestScheduler(t, testSchedule{Time: "01:00", Mode: tc.mode, SyncGallery: tc.sync})
			st := s.Status()
			if !st.NextRun.IsZero() {
				t.Fatalf("next run = %v, want none", st.NextRun)
			}
			if !strings.Contains(st.NextRunNote, tc.want) {
				t.Errorf("note = %q, want %q", st.NextRunNote, tc.want)
			}
		})
	}

	s, _ := newTestScheduler(t, testSchedule{Time: "01:00", Mode: ScheduleAtTime, SyncGallery: true})
	if st := s.Status(); st.NextRun.IsZero() || st.NextRunNote != "" {
		t.Errorf("armed schedule reported next=%v note=%q", st.NextRun, st.NextRunNote)
	}
}

func TestStateRoundTrip(t *testing.T) {
	s, _ := newTestScheduler(t, testSchedule{})
	if !s.LastRun().IsZero() {
		t.Error("a missing state file should read as never run")
	}
	at := time.Date(2026, 8, 23, 1, 0, 0, 0, time.UTC)
	s.SaveRun(at)
	if got := s.LastRun(); !got.Equal(at) {
		t.Errorf("last run = %v, want %v", got, at)
	}

	if err := os.WriteFile(s.statePath, []byte("not toml at all ["), 0o644); err != nil {
		t.Fatal(err)
	}
	if !s.LastRun().IsZero() {
		t.Error("an unparseable state file should read as never run")
	}
}

func TestGalleryRotationAdvancesAndWraps(t *testing.T) {
	s, _ := newTestScheduler(t, testSchedule{})
	names := []string{"a", "b", "c"}
	var starts []string
	for range 4 {
		starts = append(starts, rotate(names, s.nextOffset(len(names)))[0])
	}
	if want := []string{"a", "b", "c", "a"}; !slices.Equal(starts, want) {
		t.Errorf("run starts = %v, want %v", starts, want)
	}
	if got := s.nextOffset(1); got != 0 {
		t.Errorf("single-gallery offset = %d, want 0", got)
	}
}

func TestAPluginsStepIsWorkToDo(t *testing.T) {
	sched := testSchedule{Time: "01:00", Plugins: []string{"quality/night"}}
	if !hasWork(sched.Plan(), []string{"default"}) || !firesAtTime(sched.Plan(), []string{"default"}) {
		t.Error("a ticked step is not counted")
	}
	sched.Galleries = map[string][]string{"quality/night": {"other"}}
	if hasWork(sched.Plan(), []string{"default"}) {
		t.Error("a step ticked for another gallery is counted")
	}
}

type emptySetHost struct{}

func (emptySetHost) Layout() gallery.Layout                       { return gallery.Layout{} }
func (emptySetHost) Background(string) gallery.Background         { return gallery.Background{} }
func (emptySetHost) DefaultGallery() string                       { return "" }
func (emptySetHost) Added(gallery.GalleryEntry) error             { return nil }
func (emptySetHost) Removed(string) error                         { return nil }
func (emptySetHost) Repointed(string, string) error               { return nil }
func (emptySetHost) Renamed(string, string, string, string) error { return nil }

func TestACatchUpTheLaneRefusedRunsOnceTheLaneFrees(t *testing.T) {
	jm := jobs.NewManager()
	set, err := gallery.OpenSet(emptySetHost{}, jm, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{sched: testSchedule{Mode: ScheduleOnStart, SyncGallery: true}, galleries: []string{"default"}}
	s := New(set, jm, host, filepath.Join(t.TempDir(), "state.toml"), nil)
	held, err := jm.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		s.catchUpAfter(0, 10*time.Millisecond)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	if !s.LastRun().IsZero() {
		t.Fatal("the catch-up ran while a job held the lane")
	}
	held.Release()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the catch-up never returned after the lane freed")
	}
	if s.LastRun().IsZero() {
		t.Error("the catch-up gave up on the refused pass instead of running it once the lane freed")
	}
}
