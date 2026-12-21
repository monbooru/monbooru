// Package plugins launches the plugin binaries an operator put on disk;
// it never downloads or installs anything.
package plugins

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/shared/desktop"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

type Launch struct {
	Name    string
	Command string
	Args    []string
	Dir     string
	// Env joins Base and MONBOORU_URL in the process's environment. A nil
	// Base is monbooru's own, whole.
	Base, Env []string
	// Secrets are kept out of the log when the process prints them.
	Secrets []string
	// Label names the process in the log; "" is "plugin <name>".
	Label string
	// Manifest and Warnings are what discovery read in the folder.
	Manifest plugin.Manifest
	Warnings []string
}

type Supervisor struct {
	CallbackURL func() string
	Done        <-chan struct{}
	// Secrets are further words to keep out of a process's log lines, read
	// at each line: a plugin's change while it runs. Nil is none.
	Secrets func(name string) []string

	mu      sync.Mutex
	managed map[string]*managedPlugin
	closed  bool
}

func New(callbackURL func() string, done <-chan struct{}) *Supervisor {
	return &Supervisor{
		CallbackURL: callbackURL,
		Done:        done,
		managed:     map[string]*managedPlugin{},
	}
}

const (
	// Counted from stdin closing: no signals, so it works the same on Windows.
	managedStopGrace    = 5 * time.Second
	managedHealthyAfter = 30 * time.Second
	BackoffMin          = time.Second
	managedBackoffMax   = time.Minute
	// Above bufio's 64 KiB default, which a traceback with a large repr
	// or JSON dump exceeds.
	LogLineMax = 1 << 20
)

type managedPlugin struct {
	name    string
	label   string
	command string
	args    []string
	dir     string
	base    []string
	env     []string
	secrets []string
	live    func(name string) []string

	mu          sync.Mutex
	proc        *exec.Cmd
	stdin       io.WriteCloser
	running     bool
	supervising bool
	stopped     bool
	restarts    int
	runs        int
	started     time.Time
	tail        []string
	exit        Fault
	stop        chan struct{}
}

// Start reports false once StopAll ran: nothing starts behind a shutdown.
func (s *Supervisor) Start(p Launch) bool {
	env := append([]string{"MONBOORU_URL=" + s.CallbackURL()}, p.Env...)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	m, ok := s.managed[p.Name]
	if !ok {
		m = &managedPlugin{name: p.Name}
		s.managed[p.Name] = m
	}
	// Under both locks, so StopAll finds either no plugin or one it can stop.
	m.mu.Lock()
	s.mu.Unlock()
	m.label = p.Label
	if m.label == "" {
		m.label = "plugin " + p.Name
	}
	m.command, m.args = p.Command, p.Args
	m.dir, m.base, m.env = p.Dir, p.Base, env
	m.secrets, m.live = p.Secrets, s.Secrets
	m.stopped, m.restarts, m.exit = false, 0, Fault{}
	// Fresh even when a supervisor runs: it would read the closed old
	// channel at its next backoff and quit with the plugin enabled, and a
	// later Disable would close it twice.
	m.stop = make(chan struct{})
	if m.supervising {
		m.mu.Unlock()
		return true
	}
	m.supervising = true
	m.mu.Unlock()
	go s.supervise(m)
	return true
}

func (s *Supervisor) Stop(name string) {
	s.mu.Lock()
	m := s.managed[name]
	s.mu.Unlock()
	if m == nil {
		return
	}
	m.mu.Lock()
	if !m.stopped {
		m.stopped = true
		close(m.stop)
	}
	m.mu.Unlock()
	m.terminate()
}

func (s *Supervisor) StopAll() {
	s.mu.Lock()
	s.closed = true
	names := slices.Collect(maps.Keys(s.managed))
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Go(func() { s.Stop(name) })
	}
	wg.Wait()
}

// over ends the supervision of a stopped plugin. Both are one step under the
// lock: a Start between them would count on a supervisor that is leaving.
func (m *managedPlugin) over() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		m.supervising = false
	}
	return m.stopped
}

func (s *Supervisor) supervise(m *managedPlugin) {
	for {
		// The flag, not the channel, is the authority: the backoff select
		// can miss a stop, so it is read again before each run.
		if m.over() {
			return
		}
		m.mu.Lock()
		label := m.label
		m.mu.Unlock()
		started := time.Now()
		err := m.run()
		if err != nil {
			logx.Errorf("%s: %v", label, err)
			m.keep("[" + err.Error() + "]")
		}
		if m.over() {
			return
		}
		m.mu.Lock()
		m.exit = exitFault(err)
		if time.Since(started) >= managedHealthyAfter {
			m.restarts = 0
		}
		m.restarts++
		stop := m.stop
		delay := min(BackoffMin<<min(m.restarts-1, 6), managedBackoffMax)
		m.mu.Unlock()
		logx.Warnf("%s: exited, restarting in %s", label, delay)
		select {
		case <-time.After(delay):
		case <-stop:
			// An Enable may have followed the stop that closed this; the
			// flag decides.
		case <-s.Done:
			m.mu.Lock()
			m.supervising = false
			m.mu.Unlock()
			return
		}
	}
}

func (m *managedPlugin) run() error {
	m.mu.Lock()
	// Checked again under the lock that publishes m.proc: a Stop after
	// the loop's read had no child to terminate.
	if m.stopped {
		m.mu.Unlock()
		return nil
	}
	label, secrets, live := m.label, m.secrets, m.live
	cmd := exec.Command(m.command, m.args...)
	desktop.HideConsole(cmd)
	cmd.Dir = m.dir
	base := m.base
	if base == nil {
		base = os.Environ()
	}
	cmd.Env = append(slices.Clone(base), m.env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		m.mu.Unlock()
		return err
	}
	out, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		m.mu.Unlock()
		return err
	}
	m.proc, m.stdin, m.running = cmd, stdin, true
	m.started = time.Now()
	m.runs++
	m.mu.Unlock()
	logx.Infof("%s: started (pid %d)", label, cmd.Process.Pid)

	lastLine := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(out)
		scanner.Buffer(nil, LogLineMax)
		var last string
		for scanner.Scan() {
			words := secrets
			if live != nil {
				words = slices.Concat(secrets, live(m.name))
			}
			last = hide(scanner.Text(), words)
			m.keep(last)
			logx.Infof("%s: %s", label, last)
		}
		if scanner.Err() != nil {
			// A line past the cap stops the scan; undrained, the child blocks
			// on a full pipe and Wait never returns.
			logx.Warnf("%s: output dropped: %v", label, scanner.Err())
			_, _ = io.Copy(io.Discard, out)
		}
		lastLine <- last
	}()
	err = cmd.Wait()
	_ = pw.Close()
	last := <-lastLine
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}

	m.mu.Lock()
	m.proc, m.stdin, m.running = nil, nil, false
	m.mu.Unlock()
	// Output logs at info, below the default threshold; without the last
	// line a crash reads as a bare exit status.
	if err != nil && last != "" {
		return fmt.Errorf("%w: %s", err, last)
	}
	return err
}

// exitFault is why a process ended, as a failed call says it: the start that
// failed, or the run with its exit status and last line.
func exitFault(err error) Fault {
	var ee *exec.ExitError
	switch {
	case err == nil:
		return Fault{At: time.Now(), Call: "run", Text: "exited"}
	case errors.As(err, &ee):
		return Fault{At: time.Now(), Call: "run", Text: cutLine(err.Error())}
	}
	return Fault{At: time.Now(), Call: "start", Text: cutLine(err.Error())}
}

// Exit is why the process under name ended, while it waits to start again.
func (s *Supervisor) Exit(name string) (Fault, bool) {
	s.mu.Lock()
	m := s.managed[name]
	s.mu.Unlock()
	if m == nil {
		return Fault{}, false
	}
	m.mu.Lock()
	f, waits := m.exit, !m.running && !m.stopped && m.supervising && m.restarts > 0
	m.mu.Unlock()
	if !waits || f.Call == "" {
		return Fault{}, false
	}
	f.Text = s.Mask(name, f.Text)
	return f, true
}

// The row shows the last lines a process printed, each cut to a length a
// page can hold.
const (
	tailLines = 50
	tailWidth = 500
)

func cutLine(line string) string {
	if r := []rune(line); len(r) > tailWidth {
		return string(r[:tailWidth]) + "..."
	}
	return line
}

func (m *managedPlugin) keep(line string) {
	line = cutLine(line)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tail = append(m.tail, line)
	if len(m.tail) > tailLines {
		m.tail = slices.Clone(m.tail[len(m.tail)-tailLines:])
	}
}

// Tail are the last lines name's process printed, the runs before a crash
// included.
func (s *Supervisor) Tail(name string) []string {
	s.mu.Lock()
	m := s.managed[name]
	s.mu.Unlock()
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.tail)
}

// Mask is text without the plugin's secrets.
func (s *Supervisor) Mask(name, text string) string {
	s.mu.Lock()
	m := s.managed[name]
	s.mu.Unlock()
	var secrets []string
	if m != nil {
		m.mu.Lock()
		secrets = slices.Clone(m.secrets)
		m.mu.Unlock()
	}
	if s.Secrets != nil {
		secrets = append(secrets, s.Secrets(name)...)
	}
	return hide(text, secrets)
}

type maskedError struct {
	error
	text string
}

func (e maskedError) Error() string { return e.text }
func (e maskedError) Unwrap() error { return e.error }

// MaskError is err with a text that holds no secret of the plugin's, nor one
// of also, which it may no longer have.
func (s *Supervisor) MaskError(name string, err error, also ...string) error {
	if err == nil {
		return nil
	}
	return maskedError{err, hide(s.Mask(name, err.Error()), also)}
}

// hide takes the longest first: a secret can hold another.
func hide(line string, secrets []string) string {
	var words []string
	for _, secret := range secrets {
		if secret != "" {
			words = append(words, spellings(secret)...)
		}
	}
	slices.SortFunc(words, func(a, b string) int { return len(b) - len(a) })
	for _, word := range words {
		line = strings.ReplaceAll(line, word, "***")
	}
	return line
}

// spellings are a text as it is, and as JSON writers and %q quote it.
func spellings(text string) []string {
	var plain, ascii strings.Builder
	enc := json.NewEncoder(&plain)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(text)
	quoted := strings.TrimSuffix(plain.String(), "\n")
	for _, r := range quoted {
		switch {
		case r < utf8.RuneSelf:
			ascii.WriteRune(r)
		case r > 0xffff:
			high, low := utf16.EncodeRune(r)
			fmt.Fprintf(&ascii, `\u%04x\u%04x`, high, low)
		default:
			fmt.Fprintf(&ascii, `\u%04x`, r)
		}
	}
	html, _ := json.Marshal(text)
	out := []string{text}
	for _, s := range []string{quoted, ascii.String(), string(html), strconv.Quote(text)} {
		out = append(out, s[1:len(s)-1])
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Closing stdin is the exit signal a managed plugin must honour.
func (m *managedPlugin) terminate() {
	m.mu.Lock()
	cmd, stdin, label := m.proc, m.stdin, m.label
	m.mu.Unlock()
	if cmd == nil {
		return
	}
	if stdin != nil {
		_ = stdin.Close()
	}
	deadline := time.Now().Add(managedStopGrace)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		running := m.running
		m.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
		logx.Warnf("%s: killed after %s", label, managedStopGrace)
	}
}

func (s *Supervisor) State(name string) string {
	s.mu.Lock()
	m := s.managed[name]
	s.mu.Unlock()
	if m == nil {
		return "stopped"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.running:
		return "running"
	case m.stopped || !m.supervising:
		return "stopped"
	case m.restarts > 0:
		return "restarting (" + strconv.Itoa(m.restarts) + ")"
	default:
		return "starting"
	}
}

// Runs counts the processes started under name, a crash's respawn included.
func (s *Supervisor) Runs(name string) int {
	s.mu.Lock()
	m := s.managed[name]
	s.mu.Unlock()
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runs
}

// Up is how long the process under name has run, 0 when there is none.
func (s *Supervisor) Up(name string) time.Duration {
	s.mu.Lock()
	m := s.managed[name]
	s.mu.Unlock()
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running {
		return 0
	}
	return time.Since(m.started)
}

func (s *Supervisor) PID(name string) int {
	s.mu.Lock()
	m := s.managed[name]
	s.mu.Unlock()
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.proc == nil || m.proc.Process == nil {
		return 0
	}
	return m.proc.Process.Pid
}
