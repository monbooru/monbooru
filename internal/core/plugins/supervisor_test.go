package plugins

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
	"time"
)

func TestManagedRunErrorCarriesTheLastOutputLine(t *testing.T) {
	m := &managedPlugin{
		name:    "boom",
		command: "/bin/sh",
		args:    []string{"-c", "echo first; echo the reason it died; exit 1"},
	}
	err := m.run()
	if err == nil {
		t.Fatal("run of a failing command returned no error")
	}
	if !strings.Contains(err.Error(), "the reason it died") {
		t.Errorf("error = %q, want it to carry the plugin's last line", err)
	}
	if !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("error = %q, want it to keep the exit status", err)
	}
}

func TestRunRefusesToLaunchAfterAStop(t *testing.T) {
	m := &managedPlugin{
		name:    "late",
		command: "/bin/sh",
		args:    []string{"-c", "exit 0"},
		stopped: true,
	}
	if err := m.run(); err != nil {
		t.Fatalf("run after a stop = %v, want nil", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.proc != nil || m.running {
		t.Error("run started a process after the plugin had been stopped")
	}
}

func newTestSupervisor(t *testing.T) (*Supervisor, chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-done:
		default:
			close(done)
		}
	})
	return New(func() string { return "http://127.0.0.1:0" }, done), done
}

func waitForState(t *testing.T, s *Supervisor, name, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := s.State(name); got == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("plugin %s state = %q, want %q", name, s.State(name), want)
}

func TestStartRunsThePluginAndStopEndsIt(t *testing.T) {
	s, _ := newTestSupervisor(t)
	s.Start(Launch{Name: "sleeper", Command: "/bin/sh", Args: []string{"-c", "cat"}})
	waitForState(t, s, "sleeper", "running")

	s.Stop("sleeper")
	waitForState(t, s, "sleeper", "stopped")
}

func TestStopKeepsTheSupervisorFromRestarting(t *testing.T) {
	s, _ := newTestSupervisor(t)
	s.Start(Launch{Name: "sleeper", Command: "/bin/sh", Args: []string{"-c", "cat"}})
	waitForState(t, s, "sleeper", "running")
	s.Stop("sleeper")
	waitForState(t, s, "sleeper", "stopped")

	time.Sleep(2 * BackoffMin)
	if got := s.State("sleeper"); got != "stopped" {
		t.Errorf("state after the stop settled = %q, want stopped", got)
	}
}

func TestACrashIsRestartedWithBackoff(t *testing.T) {
	s, _ := newTestSupervisor(t)
	s.Start(Launch{Name: "crasher", Command: "/bin/sh", Args: []string{"-c", "exit 1"}})
	waitForState(t, s, "crasher", "restarting (1)")
	s.Stop("crasher")
}

func TestStartTwiceKeepsOneSupervisor(t *testing.T) {
	s, _ := newTestSupervisor(t)
	launch := Launch{Name: "sleeper", Command: "/bin/sh", Args: []string{"-c", "cat"}}
	s.Start(launch)
	waitForState(t, s, "sleeper", "running")
	s.Start(launch)
	waitForState(t, s, "sleeper", "running")

	s.StopAll()
	waitForState(t, s, "sleeper", "stopped")
}

func TestStopAllEndsEveryPlugin(t *testing.T) {
	s, _ := newTestSupervisor(t)
	for _, name := range []string{"one", "two"} {
		s.Start(Launch{Name: name, Command: "/bin/sh", Args: []string{"-c", "cat"}})
		waitForState(t, s, name, "running")
	}
	s.StopAll()
	for _, name := range []string{"one", "two"} {
		waitForState(t, s, name, "stopped")
	}
}

func TestStopAllWaitsForTheSlowestPluginAlone(t *testing.T) {
	s, _ := newTestSupervisor(t)
	for _, name := range []string{"one", "two", "three"} {
		s.Start(Launch{Name: name, Command: "/bin/sh", Args: []string{"-c", "cat; sleep 1"}})
		waitForState(t, s, name, "running")
	}
	start := time.Now()
	s.StopAll()
	if took := time.Since(start); took < time.Second || took > 2*time.Second {
		t.Errorf("three plugins of a second each took %s", took)
	}
}

func TestStateOfAnUnknownPluginIsStopped(t *testing.T) {
	s, _ := newTestSupervisor(t)
	if got := s.State("never-enabled"); got != "stopped" {
		t.Errorf("state = %q, want stopped", got)
	}
}

func TestStopEndsARunWhoseGrandchildHoldsTheOutput(t *testing.T) {
	s, _ := newTestSupervisor(t)
	s.Start(Launch{Name: "forker", Command: "/bin/sh", Args: []string{"-c", "sleep 30 & echo up; cat"}})
	waitForState(t, s, "forker", "running")

	s.Stop("forker")
	waitForState(t, s, "forker", "stopped")
}

func TestNothingStartsAfterStopAll(t *testing.T) {
	s, _ := newTestSupervisor(t)
	launch := Launch{Name: "late", Command: "/bin/sh", Args: []string{"-c", "cat"}}
	for range 50 {
		go s.Start(launch)
	}
	s.StopAll()
	if s.Start(launch) {
		t.Error("a start after the shutdown was taken")
	}
	waitForState(t, s, "late", "stopped")
	time.Sleep(50 * time.Millisecond)
	if pid := s.PID("late"); pid != 0 {
		t.Errorf("process %d outlives the shutdown", pid)
	}
}

func TestAStartRightAfterAStopIsSupervised(t *testing.T) {
	s, _ := newTestSupervisor(t)
	launch := Launch{Name: "quick", Command: "/bin/sh", Args: []string{"-c", "cat"}}
	for range 30 {
		s.Start(launch)
		waitForRun(t, s, "quick")
		go s.Stop("quick")
		for s.State("quick") == "running" {
			time.Sleep(100 * time.Microsecond)
		}
	}
	s.Start(launch)
	defer s.Stop("quick")
	waitForRun(t, s, "quick")
}

func waitForRun(t *testing.T, s *Supervisor, name string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); s.PID(name) == 0; time.Sleep(100 * time.Microsecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s is %q with no process", name, s.State(name))
		}
	}
}

func TestASecretIsHiddenInTheLog(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	m := &managedPlugin{name: "loud", command: "/bin/sh", args: []string{"-c", "echo token=s3cret; echo died of s3cret; exit 1"}, secrets: []string{"", "s3cret"}}
	err := m.run()
	if err == nil || strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "died of ***") {
		t.Errorf("error = %v", err)
	}
	if strings.Contains(buf.String(), "s3cret") {
		t.Errorf("the log holds the secret:\n%s", buf.String())
	}
}

func TestExitSaysWhyTheProcessEndedWhileItWaitsToStartAgain(t *testing.T) {
	s, _ := newTestSupervisor(t)
	missing := t.TempDir() + "/x"
	s.Start(Launch{Name: "nothing", Command: missing})
	s.Start(Launch{Name: "crasher", Command: "/bin/sh", Args: []string{"-c", "echo panic: deliberate crash; exit 3"}})
	waitForState(t, s, "nothing", "restarting (1)")
	waitForState(t, s, "crasher", "restarting (1)")
	if f, ok := s.Exit("nothing"); !ok || f.Call != "start" || !strings.Contains(f.Text, missing) {
		t.Errorf("exit of a command that is not there = %+v, %v", f, ok)
	}
	if f, ok := s.Exit("crasher"); !ok || f.Call != "run" || f.Text != "exit status 3: panic: deliberate crash" {
		t.Errorf("exit of a crash = %+v, %v", f, ok)
	}
	s.Stop("crasher")
	if f, ok := s.Exit("crasher"); ok {
		t.Errorf("exit once stopped = %+v", f)
	}
	s.Stop("nothing")
}
