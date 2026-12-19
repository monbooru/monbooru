package plugins

import (
	"cmp"
	"context"
	"crypto/rand"
	"maps"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/logx"
)

type Probe struct {
	Conn      string // "" until the first probe, then peer.ConnOK or ConnDown
	Version   string
	CheckedAt time.Time
	// Why is what the probe that found it down met.
	Why string
}

const ProbeTTL = 10 * time.Second

type Peers struct {
	*Supervisor

	mu     sync.Mutex
	probes map[string]Probe
	// read is how far each plugin read each gallery's event log.
	read  map[string]map[string]int64
	holds map[string]*sync.Mutex
	// hellos holds, by plugin, the run that last said hello.
	hellos map[string]int
	faults map[string]Fault
	// sends are held, by plugin, while its settings go out.
	sends map[string]*sync.Mutex
	// secret signs the buttons drawn from panels, for as long as the process
	// lives.
	secret []byte

	statuses map[statusKey]Status
	tasks    taskList
	notices  noticeList
	wants    wants
}

func NewPeers(callbackURL func() string, done <-chan struct{}) *Peers {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	return &Peers{Supervisor: New(callbackURL, done), probes: map[string]Probe{},
		holds: map[string]*sync.Mutex{}, hellos: map[string]int{}, faults: map[string]Fault{}, sends: map[string]*sync.Mutex{},
		secret: secret, statuses: map[statusKey]Status{}}
}

// Hold makes one step of what starts, stops or replaces a plugin: its
// token, its process and its block in the config move together.
func (p *Peers) Hold(name string) (release func()) { return p.hold(p.holds, name) }

// Sending keeps the sends of one plugin's settings in order: the last one
// out is the last one saved.
func (p *Peers) Sending(name string) (release func()) { return p.hold(p.sends, name) }

func (p *Peers) hold(by map[string]*sync.Mutex, name string) (release func()) {
	p.mu.Lock()
	m, ok := by[name]
	if !ok {
		m = &sync.Mutex{}
		by[name] = m
	}
	p.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// SaidHello notes that the plugin's present run gave its address.
func (p *Peers) SaidHello(name string) {
	run := p.Runs(name)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hellos[name] = run
}

func (p *Peers) ForgetHello(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.hellos, name)
}

// Hello reports whether the plugin's present run said hello: after a crash
// the address of the last one is dead.
func (p *Peers) Hello(name string) bool {
	run, up := p.Runs(name), p.PID(name) != 0
	p.mu.Lock()
	defer p.mu.Unlock()
	said, ok := p.hellos[name]
	return up && ok && said == run
}

// Base is where to call a plugin now, "" for one that did not say hello yet.
func (p *Peers) Base(c *config.Config, pc config.PluginConfig) string {
	if t := c.Auth.Tokens.Paired(pc.Name); t != nil && t.Class == apitoken.ClassPlugin && !p.Hello(pc.Name) {
		return ""
	}
	return Base(c, pc)
}

func (p *Peers) ProbeSeed(name string) Probe {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.probes[name]
}

func (p *Peers) ClearProbe(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.probes, name)
}

func (p *Peers) SetProbe(name string, pr Probe) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.probes[name] = pr
}

func (p *Peers) MarkDown(name string) {
	p.SetProbe(name, Probe{Conn: peer.ConnDown, CheckedAt: time.Now()})
}

func (p *Peers) Stale(name string) bool {
	return time.Since(p.ProbeSeed(name).CheckedAt) >= ProbeTTL
}

const (
	ProbeInterval = 30 * time.Second
	ProbeTimeout  = 4 * time.Second
)

// A cold probe cache counts as up so a fresh boot does not blank the buttons.
func (p *Peers) Usable(pc config.PluginConfig) bool {
	if pc.Paused {
		return false
	}
	return p.ProbeSeed(pc.Name).Conn != peer.ConnDown
}

func (p *Peers) Version(pc config.PluginConfig) string {
	return cmp.Or(p.ProbeSeed(pc.Name).Version, pc.Version)
}

func (p *Peers) StartManaged(list []Effective) {
	for _, e := range list {
		if !e.Installed {
			continue
		}
		if !e.Enabled {
			// A cold probe cache reads as up, so without this a disabled
			// plugin's buttons return on every restart.
			p.MarkDown(e.Name)
			continue
		}
		p.Start(e.Launch)
	}
}

func (p *Peers) Refresh(ctx context.Context, c *config.Config) {
	var wg sync.WaitGroup
	for _, pc := range c.Plugins {
		if pc.PeerToken == "" || pc.Paused {
			continue
		}
		if !p.Stale(pc.Name) {
			continue
		}
		wg.Go(func() { p.Check(ctx, c, pc) })
	}
	wg.Wait()
}

// Check asks the plugin for its health now, whatever the last probe's age.
func (p *Peers) Check(ctx context.Context, c *config.Config, pc config.PluginConfig) {
	base := p.Base(c, pc)
	if base == "" {
		p.MarkDown(pc.Name)
		return
	}
	// One of contract 1 was never sent the token here, and is down as long as
	// it is off.
	var token string
	if pc.Contract >= 2 {
		token = pc.PeerToken
	}
	run := p.Runs(pc.Name)
	h, err := peer.HealthOf(ctx, pc.Name, base, token)
	if p.Runs(pc.Name) != run || p.Base(c, pc) != base {
		return
	}
	probe := Probe{Conn: peer.ConnOK, Version: h.Version, CheckedAt: time.Now()}
	if err != nil {
		probe.Conn, probe.Why = peer.ConnDown, p.Mask(pc.Name, faultText(err))
	}
	if pc.Contract >= 2 {
		p.Note(pc.Name, "health", err)
		if err != nil && p.ProbeSeed(pc.Name).Why != probe.Why {
			logx.Warnf("plugin %s: GET /health: %s", pc.Name, probe.Why)
		}
	}
	p.SetProbe(pc.Name, probe)
}

// Start and stop both drop the cached probe so the dot and buttons follow
// the click, not the next probe.
func (p *Peers) Run(e Effective) bool {
	ok := p.Start(e.Launch)
	p.ClearProbe(e.Name)
	return ok
}

func (p *Peers) Halt(name string) {
	p.Stop(name)
	p.MarkDown(name)
}

// A plugin left running would offer to pair again a moment later and
// undo the removal, so its pending offer goes after the stop.
func (p *Peers) Retire(pairs *peer.Store, name string) {
	p.Halt(name)
	pairs.DropPending(name)
}

func (p *Peers) Teardown(name, base, token string) error {
	p.endTasks(func(t *Task) bool { return t.Plugin == name })
	p.ClearProbe(name)
	notifyErr := p.MaskError(name, peer.NotifyTeardown(name, base, token), token)
	if notifyErr != nil {
		logx.Warnf("pairing: could not notify %s of teardown: %v", name, notifyErr)
	}
	return notifyErr
}

// ReadEvents keeps the cursor the plugin was given on a gallery's log.
func (p *Peers) ReadEvents(name, gallery string, next int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.read == nil {
		p.read = map[string]map[string]int64{}
	}
	if p.read[name] == nil {
		p.read[name] = map[string]int64{}
	}
	p.read[name][gallery] = next
}

// EventCursors are the galleries the plugin read since monbooru started.
func (p *Peers) EventCursors(name string) map[string]int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.read[name])
}
