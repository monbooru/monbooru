package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/moncore/apitoken"
)

func setConfig(srv *Server, edit func(*config.Config)) {
	srv.cfgMu.Lock()
	edit(srv.cfg)
	srv.cfgMu.Unlock()
	saveConfigFile(srv)
}

func phaseServer(t *testing.T, limit string, work func(task int64)) (*Server, *fakePlugin) {
	t.Helper()
	srv := newTestServer(t)
	f := addFakePlugin(t, srv, "quality", `{"id":"night","slot":"schedule","label":"Rescore","path":"/night","max":"`+limit+`"}`)
	setConfig(srv, func(c *config.Config) {
		c.Schedule = config.ScheduleConfig{Time: "01:00", Mode: schedule.ScheduleOff, Plugins: []string{"quality/night"}}
	})
	f.answer = func(w http.ResponseWriter, _ *http.Request) bool {
		task, err := srv.Peers.AddTask("quality", "Rescoring", 3)
		if err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(w, `{"task":%d}`, task.ID)
		go work(task.ID)
		return true
	}
	return srv, f
}

func lastInfo(srv *Server) string { return srv.Sched.Status().LastInfo }

func TestAPluginsStepRunsAfterTheBuiltInOnesAndHoldsTheLane(t *testing.T) {
	var srv *Server
	var state *jobs.JobState
	var held int
	var bar string
	srv, f := phaseServer(t, "1m", func(task int64) {
		_, _ = srv.Peers.EditTask("quality", task, func(t *plugins.Task) { t.Done, t.Message = 2, "a.png" })

		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if state = srv.Jobs.Get(); state != nil && state.Processed == 2 {
				break
			}
		}
		bar = do(srv, "GET", "/internal/job/status").Body.String()
		r := httptest.NewRequest("POST", "/api/v1/images/move", strings.NewReader(`{"ids":[1],"folder":"x"}`))
		r.Header.Set("Authorization", "Bearer quality")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		held = w.Code
		_, _ = srv.Peers.EditTask("quality", task, func(t *plugins.Task) { t.Done = 3 })
	})
	seedImage(t, srv, "a.png", 8, 8)
	setConfig(srv, func(c *config.Config) { c.Schedule.RemoveOrphans = true })
	if !srv.Sched.RunNow() {
		t.Fatal("the pass did not run")
	}
	call := f.last(t)
	if call.Method != "POST" || call.Path != "/night" || call.Body["gallery"] != "default" || call.Body["phase"] != "night" || call.Body["run"] == "" {
		t.Errorf("the plugin saw %+v", call)
	}
	if state == nil || state.JobType != jobs.JobTypePlugin || state.Message != "[default] Rescore (quality) - a.png" {
		t.Errorf("job during the step = %+v", state)
	}
	if strings.Contains(bar, "plugin-task") || strings.Count(bar, "2/3") != 1 {
		t.Errorf("the status bar shows the step other than once, as the job: %s", bar)
	}
	if held != http.StatusConflict {
		t.Errorf("a route that starts a job answered %d during the step, want 409", held)
	}
	if st := srv.Jobs.Get(); srv.Jobs.IsRunning() || st == nil || !strings.HasPrefix(st.Summary, "[default] Rescore (quality) done") || lastInfo(srv) != "OK" {
		t.Errorf("after the step: %+v, %q", st, lastInfo(srv))
	}
}

func TestAStepRunsOnTheGalleriesItIsTickedFor(t *testing.T) {
	srv, f := phaseServer(t, "1m", nil)
	answerWith(f, http.StatusNoContent, "")
	srv.Sched.RunNow()
	if n := len(f.seen()); n != 1 || lastInfo(srv) != "OK" {
		t.Errorf("%d calls, %q", n, lastInfo(srv))
	}
	setConfig(srv, func(c *config.Config) { c.Schedule.Galleries = map[string][]string{"quality/night": {"other"}} })
	srv.Sched.RunNow()
	setConfig(srv, func(c *config.Config) {
		c.Schedule.Galleries, c.Schedule.Plugins = nil, []string{"quality/night", "gone/night"}
		c.Plugins[0].Paused = true
	})
	srv.Sched.RunNow()
	if n := len(f.seen()); n != 1 || lastInfo(srv) != "quality/night default: quality is paused" {
		t.Errorf("%d calls, %q", n, lastInfo(srv))
	}
}

func TestAStepThatDoesNotEndFreesTheLane(t *testing.T) {
	for name, tc := range map[string]struct {
		limit string
		work  func(*Server)
		info  string
	}{
		"past its max":          {"1s", func(*Server) {}, "quality/night default: timed out after 1s"},
		"the plugin stops":      {"1h", func(s *Server) { s.Peers.MarkDown("quality") }, "quality/night default: quality stopped before it was done"},
		"the pass is stopped":   {"1h", func(s *Server) { s.Jobs.Cancel() }, "cancelled"},
		"it names no task":      {"1h", nil, "quality/night default: quality answered without a task"},
		"it answers an error":   {"1h", nil, "quality/night default: quality returned 500 Internal Server Error"},
		"its task ends at once": {"1h", nil, "OK"},
	} {
		t.Run(name, func(t *testing.T) {
			var srv *Server
			var f *fakePlugin
			started := make(chan int64, 1)
			srv, f = phaseServer(t, tc.limit, func(task int64) { started <- task; tc.work(srv) })
			switch name {
			case "it names no task":
				answerWith(f, http.StatusOK, `{}`)
			case "it answers an error":
				answerWith(f, http.StatusInternalServerError, "")
			case "its task ends at once":
				answerWith(f, http.StatusAccepted, `{"task":41}`)
			}
			at := time.Now()
			srv.Sched.RunNow()
			if took := time.Since(at); took > 4*time.Second {
				t.Errorf("the lane was held %s", took)
			}
			if got := lastInfo(srv); got != tc.info {
				t.Errorf("info = %q, want %q", got, tc.info)
			}
			if srv.Jobs.IsRunning() {
				t.Error("the lane is still held")
			}
			if why, failed := strings.CutPrefix(tc.info, "quality/night default: "); failed && srv.Jobs.Get().Error != "[default] Rescore (quality): "+why {
				t.Errorf("the status bar says %q", srv.Jobs.Get().Error)
			}
			if tc.work == nil || name == "the plugin stops" {
				return
			}
			id := <-started
			asked := func() bool {
				return slices.ContainsFunc(srv.Peers.Tasks(), func(task plugins.Task) bool { return task.ID == id && task.Cancel })
			}
			for deadline := time.Now().Add(2 * time.Second); !asked(); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("the task was not asked to stop: %+v", srv.Peers.Tasks())
				}
			}
		})
	}
}

func TestTheScheduleFormTicksAPluginsStep(t *testing.T) {
	srv, _ := phaseServer(t, "1m", nil)
	setConfig(srv, func(c *config.Config) { c.Schedule.Plugins = []string{"away/night"} })
	body := mustGetBody(t, srv, "/settings")
	wantIn(t, body, `<input type="checkbox" name="quality/night"> Rescore<span class="plugin-by">quality</span>`)

	form := url.Values{"time": {"02:00"}, "mode": {"off"}, "plugin_step": {"quality/night"}, "quality/night": {"on"},
		"scope_action": {"quality/night"}, "on_quality/night": {"default"}}
	wantIn(t, postForm(t, srv, "/settings/schedule", form).Body.String(), "Saved.")
	if got := srv.cfg.Schedule; !slices.Equal(got.Plugins, []string{"away/night", "quality/night"}) || !slices.Equal(got.Galleries["quality/night"], []string{"default"}) {
		t.Errorf("schedule = %+v", got)
	}
	again, err := config.File().Load(srv.ConfigPath, "", func(*config.Config) {})
	if err != nil || !again.Schedule.RunsOn("quality/night", "default") || again.Schedule.RunsOn("quality/night", "other") {
		t.Errorf("read back: %+v, %v", again.Schedule, err)
	}
	form.Del("quality/night")
	postForm(t, srv, "/settings/schedule", form)
	if got := srv.cfg.Schedule.Plugins; !slices.Equal(got, []string{"away/night"}) {
		t.Errorf("after an untick = %v", got)
	}
}

func TestAPassIsOwedForAPluginsStepAlone(t *testing.T) {
	srv, _ := phaseServer(t, "1m", nil)
	setConfig(srv, func(c *config.Config) { c.Schedule.Mode = schedule.ScheduleAtTime })
	if _, ok := srv.Sched.NextFire(time.Now()); !ok {
		t.Error("a ticked step arms no clock")
	}
	setTokens(srv, nil)
	if _, ok := srv.Sched.NextFire(time.Now()); ok {
		t.Error("the step of a plugin that is off arms the clock")
	}
	wantIn(t, srv.Sched.Status().NextRunNote, "every action is off")
}

func TestAStepWaitsForAPluginThatIsStarting(t *testing.T) {
	srv, f := phaseServer(t, "1m", nil)
	answerWith(f, http.StatusNoContent, "")
	class := func(is string) {
		setConfig(srv, func(c *config.Config) { c.Auth.Tokens[len(c.Auth.Tokens)-1].Class = is })
	}
	run := func(then func()) {
		class(apitoken.ClassPlugin)
		over := make(chan struct{})
		go func() { srv.Sched.RunNow(); close(over) }()
		waits := func() bool {
			st := srv.Jobs.Get()
			return st != nil && st.Message == "[default] Rescore (quality) - starting"
		}
		for deadline := time.Now().Add(5 * time.Second); !waits(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the status bar does not say it waits: %+v", srv.Jobs.Get())
			}
		}
		then()
		<-over
	}
	run(func() { class(apitoken.ClassPluginPaired) })
	if n := len(f.seen()); n != 1 || lastInfo(srv) != "OK" {
		t.Errorf("%d calls, %q", n, lastInfo(srv))
	}
	run(srv.Jobs.Cancel)
	if n := len(f.seen()); n != 1 || lastInfo(srv) != "cancelled" {
		t.Errorf("after a cancel: %d calls, %q", n, lastInfo(srv))
	}
}
