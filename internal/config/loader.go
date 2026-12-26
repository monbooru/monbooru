package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/BurntSushi/toml"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/fsx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

type Server struct {
	BindAddress string `toml:"bind_address"`
	BaseURL     string `toml:"base_url"`
	// Allowing "*" relies on the API's bearer auth being cookie-free.
	CORSOrigins []string `toml:"cors_origins,omitempty"`
	Name        string   `toml:"name"`
	Theme       string   `toml:"theme,omitempty"`
}

type Auth struct {
	EnablePassword      bool          `toml:"enable_password"`
	PasswordHash        string        `toml:"password_hash"`
	SessionLifetimeDays int           `toml:"session_lifetime_days"`
	Tokens              apitoken.List `toml:"tokens,omitempty"`
}

type Log struct {
	Level string `toml:"level"`
}

// Desktop holds only the tray switch: start-at-login and the menu entry
// live where the platform reads them.
type Desktop struct {
	Tray bool `toml:"tray"`
}

const defaultSessionLifetimeDays = 7

func DefaultAuth() Auth { return Auth{SessionLifetimeDays: defaultSessionLifetimeDays} }

func DefaultLog() Log { return Log{Level: "warn"} }

func DefaultDesktop() Desktop { return Desktop{Tray: true} }

// Loaded is what a load learned that the file does not hold.
type Loaded struct {
	base string
	pins map[string]string
}

// Pinned names the environment variable that set key (a dotted TOML key)
// at load, or "" when the file's value stands.
func (l Loaded) Pinned(key string) string { return l.pins[key] }

// Base is the folder a portable install's relative paths start from, or "".
func (l Loaded) Base() string { return l.base }

// Shared points into an app's settings at the parts every app has.
type Shared struct {
	SetupDone *bool
	Server    *Server
	Auth      *Auth
	Log       *Log
	Desktop   *Desktop
	Loaded    *Loaded
}

// Section is a part of an app's settings: the variables that may set its
// keys, the checks a load runs, and the paths a portable install keeps
// relative.
type Section[C any] struct {
	Env   func(e *Env[C])
	Check func(c *C) error
	Paths func(c *C, f func(string) string)
}

// Loader reads and writes an app's settings file. App names the variables,
// APP_SECTION_KEY, and the program in messages.
type Loader[C any] struct {
	App      string
	Defaults func(portable bool) *C
	Shared   func(c *C) Shared
	Clone    func(c *C) *C
	// Prepare runs before a file is decoded over the defaults: a list the
	// file holds must replace the default one, not add to it.
	Prepare func(c *C)
	Decoded func(c *C, md toml.MetaData)
	// Upgrade brings an old file's values up to date at load.
	Upgrade  func(c *C, path string)
	Sections []Section[C]
}

// Load applies seed only to a file it creates, so a container's volume
// layout is never rewritten. A non-empty base keeps paths relative to it,
// so a portable install can move.
func (l *Loader[C]) Load(path, base string, seed func(*C)) (*C, error) {
	c := l.Defaults(base != "")
	sh := l.Shared(c)
	sh.Loaded.base = base
	fresh, err := absent(path, base != "")
	if err != nil {
		return nil, err
	}
	if fresh {
		if seed != nil {
			seed(c)
		}
		if err := l.Save(c, path); err != nil {
			return nil, fmt.Errorf("creating default config: %w", err)
		}
	} else if err := l.decode(c, path, true); err != nil {
		return nil, err
	}
	if base != "" {
		l.paths(c, func(p string) string { return fsx.AbsIn(p, base) })
	}
	if !fresh && l.Upgrade != nil {
		l.Upgrade(c, path)
	}
	e := &Env[C]{prefix: strings.ToUpper(l.App) + "_", c: c, loaded: sh.Loaded}
	l.sharedEnv(e)
	for _, s := range l.Sections {
		if s.Env != nil {
			s.Env(e)
		}
	}
	if err := l.check(c); err != nil {
		return nil, err
	}
	return c, nil
}

// Read is the file layer a save writes to: what the file holds, without the
// environment, so a key edited by hand while the app runs is kept.
func (l *Loader[C]) Read(path string, loaded Loaded) (*C, error) {
	c := l.Defaults(loaded.base != "")
	*l.Shared(c).Loaded = loaded
	if _, err := os.Stat(path); err == nil {
		if err := l.decode(c, path, false); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("checking config file: %w", err)
	}
	base := loaded.base
	if base == "" {
		base, _ = os.Getwd()
	}
	l.paths(c, func(p string) string { return fsx.AbsIn(p, base) })
	return c, nil
}

func (l *Loader[C]) decode(c *C, path string, warn bool) error {
	if l.Prepare != nil {
		l.Prepare(c)
	}
	*l.Shared(c).SetupDone = true
	md, err := toml.DecodeFile(path, c)
	if err != nil {
		return fmt.Errorf("parsing config file %q: %w", path, err)
	}
	if keys := md.Undecoded(); warn && len(keys) > 0 {
		logx.Warnf("config: ignoring unknown %s in %s: %v", webui.Plural(len(keys), "key", "keys"), path, keys)
	}
	if l.Decoded != nil {
		l.Decoded(c, md)
	}
	return nil
}

func (l *Loader[C]) paths(c *C, f func(string) string) {
	for _, s := range l.Sections {
		if s.Paths != nil {
			s.Paths(c, f)
		}
	}
}

// Save writes relative paths for a portable install.
func (l *Loader[C]) Save(c *C, path string) error {
	out := c
	if base := l.Shared(c).Loaded.base; base != "" {
		out = l.Clone(c)
		l.paths(out, func(p string) string { return fsx.RelIn(p, base) })
	}
	return fsx.WriteDurable(path, func(f *os.File) error {
		if err := toml.NewEncoder(f).Encode(out); err != nil {
			return fmt.Errorf("encoding config: %w", err)
		}
		return nil
	})
}

// An empty file counts only for a portable install, whose archives ship one
// as their marker; elsewhere it stays an error rather than being overwritten
// with defaults.
func absent(path string, portable bool) (bool, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading config file: %w", err)
	}
	return portable && len(strings.TrimSpace(string(b))) == 0, nil
}

func (l *Loader[C]) sharedEnv(e *Env[C]) {
	sh := func(c *C) Shared { return l.Shared(c) }
	Var(e, "server.bind_address", func(c *C) *string { return &sh(c).Server.BindAddress }, String)
	Var(e, "server.base_url", func(c *C) *string { return &sh(c).Server.BaseURL }, String)
	Var(e, "auth.enable_password", func(c *C) *bool { return &sh(c).Auth.EnablePassword }, strconv.ParseBool)
	Var(e, "auth.password_hash", func(c *C) *string { return &sh(c).Auth.PasswordHash }, String)
	Var(e, "auth.session_lifetime_days", func(c *C) *int { return &sh(c).Auth.SessionLifetimeDays }, strconv.Atoi)
	Var(e, "log.level", func(c *C) *string { return &sh(c).Log.Level }, String)
}

func (l *Loader[C]) check(c *C) error {
	sh := l.Shared(c)
	if sh.Server.BindAddress == "" {
		return fmt.Errorf("server.bind_address must not be empty")
	}
	if !strings.Contains(sh.Server.BindAddress, ":") {
		return fmt.Errorf("server.bind_address %q is not a valid host:port", sh.Server.BindAddress)
	}
	if sh.Auth.EnablePassword {
		hint := fmt.Sprintf("run `%s -hash-password 'your-password'` and paste the result into %s.toml", l.App, l.App)
		h := strings.TrimSpace(sh.Auth.PasswordHash)
		// An empty hash would let the password-update handler skip its
		// current-password check.
		if h == "" {
			return fmt.Errorf("auth.enable_password is true but auth.password_hash is empty - %s", hint)
		}
		if !strings.HasPrefix(h, "$2a$") && !strings.HasPrefix(h, "$2b$") && !strings.HasPrefix(h, "$2y$") {
			return fmt.Errorf("auth.password_hash does not look like a bcrypt hash - %s", hint)
		}
	}
	// Zero would reach net/http as MaxAge 0, which means a session cookie.
	if sh.Auth.SessionLifetimeDays <= 0 {
		sh.Auth.SessionLifetimeDays = defaultSessionLifetimeDays
	}
	for _, s := range l.Sections {
		if s.Check == nil {
			continue
		}
		if err := s.Check(c); err != nil {
			return err
		}
	}
	return nil
}

// Env sets keys from the environment at load.
type Env[C any] struct {
	prefix string
	c      *C
	loaded *Loaded
}

// Variable is the name of the variable that sets key.
func (e *Env[C]) Variable(key string) string {
	return e.prefix + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

// Var sets the key field holds from its variable, when it is set and parses.
func Var[C, T any](e *Env[C], key string, field func(*C) *T, parse func(string) (T, error)) {
	variable := e.Variable(key)
	raw := os.Getenv(variable)
	if raw == "" {
		return
	}
	v, err := parse(raw)
	if err != nil {
		logx.Warnf("config: ignoring %s=%q: %v", variable, raw, err)
		return
	}
	Pin(e, key, variable, field, v)
}

// Pin sets key to v on behalf of variable.
func Pin[C, T any](e *Env[C], key, variable string, field func(*C) *T, v T) {
	*field(e.c) = v
	if e.loaded.pins == nil {
		e.loaded.pins = map[string]string{}
	}
	e.loaded.pins[key] = variable
}

func String(v string) (string, error) { return v, nil }

func List(v string) ([]string, error) { return strings.Split(v, ","), nil }

// Provider holds the running settings. Snapshots are shared and never
// mutated: a change stores an edited Clone, so readers need no lock.
type Provider[C any] struct {
	p atomic.Pointer[C]

	l      *Loader[C]
	mu     sync.Mutex
	path   string
	onSave func(prev, next *C)
}

// Provider starts the running settings at cfg, as loaded by l.
func (l *Loader[C]) Provider(cfg *C) *Provider[C] {
	pr := Provider[C]{l: l}
	pr.p.Store(cfg)
	return &pr
}

func (pr *Provider[C]) Current() *C { return pr.p.Load() }

func (pr *Provider[C]) Store(cfg *C) { pr.p.Store(cfg) }

// Left unset, a change stays in memory.
func (pr *Provider[C]) Persist(path string) {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	pr.path = path
}

// OnSave runs after every change, with the change's lock held.
func (pr *Provider[C]) OnSave(fn func(prev, next *C)) {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	pr.onSave = fn
}

// SaveError is a change the file could not take.
type SaveError struct{ Err error }

func (e *SaveError) Error() string { return e.Err.Error() }

func (e *SaveError) Unwrap() error { return e.Err }

// Update runs fn twice, on the file layer and then on a copy of the running
// settings, so fn must give the same result on both and draw nothing new;
// what it captures comes from the running copy.
func (pr *Provider[C]) Update(fn func(*C) error) error { return pr.update(fn, false) }

// Keep is Update for a change that must hold even when the file cannot take
// it, such as a credential that has to stop working now.
func (pr *Provider[C]) Keep(fn func(*C) error) error { return pr.update(fn, true) }

func (pr *Provider[C]) update(fn func(*C) error, keep bool) error {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	prev := pr.Current()
	var file *C
	var saveErr error
	if pr.path != "" {
		var err error
		if file, err = pr.l.Read(pr.path, *pr.l.Shared(prev).Loaded); err != nil {
			saveErr = &SaveError{err}
			if !keep {
				return saveErr
			}
		} else if err := fn(file); err != nil {
			return err
		}
	}
	next := pr.l.Clone(prev)
	if err := fn(next); err != nil {
		return err
	}
	if file != nil {
		if err := pr.l.Save(file, pr.path); err != nil {
			saveErr = &SaveError{err}
			if !keep {
				return saveErr
			}
		}
	}
	pr.Store(next)
	if pr.onSave != nil {
		pr.onSave(prev, next)
	}
	return saveErr
}
