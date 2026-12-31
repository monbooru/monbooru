package tagger

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/fsx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/worker"
)

// LocalWorker names the worker monbooru runs itself.
const LocalWorker = config.LocalWorkerName

type WorkerDef struct {
	Name  string
	URL   string
	Token string
	// Gateway is the key of a gateway in front of the worker, if any.
	Gateway string
	Local   bool
	Paused  bool
	// OnDemand is a worker left alone until a job that names it starts.
	OnDemand bool
}

// What a worker last said of itself, kept on disk so the taggers list,
// Configure and the mappings open while it is off.
type workerCache struct {
	Info    worker.Info              `json:"info"`
	Models  []worker.Model           `json:"models"`
	Others  []worker.Model           `json:"others,omitempty"`
	Catalog []worker.CatalogEntry    `json:"catalog"`
	Labels  map[string]worker.Labels `json:"labels"`
	Seen    time.Time                `json:"seen"`
}

type poolWorker struct {
	def    WorkerDef
	client worker.Client
	cache  workerCache
	// up is the last health check's answer, or a call's; a worker never
	// checked is tried.
	up        bool
	checked   bool
	downSince time.Time
	inUse     int
	// upscaling counts the upscales monbooru has on the worker, by model;
	// they take none of the slots the tag calls are counted on.
	upscaling map[string]int
	// letIn is when an upscale last went ahead of the tag calls for having
	// waited too long.
	letIn     time.Time
	format    string
	seenSaved time.Time
	// waking is a job starting an on-demand worker.
	waking bool
	// lost is a worker that failed a call since it last answered: an
	// on-demand one stays runnable, but takes no more calls until woken or
	// given another address, token or gateway.
	lost bool
	// refusedAt is the 401 a worker approved a moment ago gives until it
	// has read its pairing; the next one counts.
	refusedAt time.Time
	// failing names, by model, why its last check failed.
	failing map[string]string
}

func (w *poolWorker) slots() int { return max(1, w.cache.Info.Slots) }

// Pool is every worker monbooru knows, the local one first; a call goes to
// one that holds its models and never waits for one that is down.
type Pool struct {
	mu      sync.Mutex
	free    *sync.Cond
	dir     string
	workers []*poolWorker
	// interactive are the calls of a person waiting, which pass the batch
	// ones to a free slot of the workers they may go to.
	interactive []*slotCall
	waiting     int
	httpClient  *http.Client
	far         func(ctx context.Context, rawURL string) bool
	retryWait   time.Duration
	changed     chan struct{}
	job         *jobCalls
	// cacheMu orders a cache file's write after Set and before Forget.
	cacheMu sync.Mutex
}

type slotCall struct {
	models []string
	skip   map[*poolWorker]bool
	only   []string
	again  *poolWorker
}

type jobCalls struct {
	groups [][]string
	only   []string
}

// Running has Load count the workers that may take the job's calls, until
// the func it returns is called.
func (p *Pool) Running(groups [][]string, only []string) func() {
	j := &jobCalls{groups, only}
	p.mu.Lock()
	p.job = j
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		if p.job == j {
			p.job = nil
		}
		p.mu.Unlock()
	}
}

// NewPool keeps each worker's descriptions in dir; "" keeps them in memory.
func NewPool(dir string) *Pool {
	p := &Pool{dir: dir, httpClient: &http.Client{
		Transport: link.Direct,
		Timeout:   10 * time.Minute,
		// A redirect would carry the frames, and the token behind a gateway, to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, changed: make(chan struct{}, 1), far: farAddress, retryWait: 250 * time.Millisecond}
	p.free = sync.NewCond(&p.mu)
	return p
}

const sameWorkerRetries = 3

var (
	poolMu     sync.RWMutex
	activePool = NewPool("")
)

func SetPool(p *Pool) {
	poolMu.Lock()
	activePool = p
	poolMu.Unlock()
}

func CurrentPool() *Pool {
	poolMu.RLock()
	defer poolMu.RUnlock()
	return activePool
}

func (p *Pool) cachePath(name string) string {
	if p.dir == "" {
		return ""
	}
	return filepath.Join(p.dir, name+".json")
}

// Set replaces the worker list; a worker that stays keeps what it said.
func (p *Pool) Set(defs []WorkerDef) {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := make([]*poolWorker, 0, len(defs))
	for _, d := range defs {
		i := slices.IndexFunc(p.workers, func(w *poolWorker) bool { return w.def.Name == d.Name })
		var w *poolWorker
		if i >= 0 {
			w = p.workers[i]
			if w.def.URL != d.URL || w.def.Token != d.Token || w.def.Gateway != d.Gateway {
				w.checked, w.lost, w.refusedAt = false, false, time.Time{}
			}
		} else {
			w = &poolWorker{}
			w.cache = p.loadCache(d.Name)
			w.seenSaved = w.cache.Seen
		}
		w.def = d
		w.client = worker.Client{BaseURL: d.URL, Token: d.Token, Gateway: d.Gateway, Format: w.format, HTTP: p.httpClient}
		next = append(next, w)
	}
	slices.SortStableFunc(next, func(a, b *poolWorker) int {
		switch {
		case a.def.Local == b.def.Local:
			return 0
		case a.def.Local:
			return -1
		}
		return 1
	})
	p.workers = next
	p.free.Broadcast()
	if slices.ContainsFunc(next, func(w *poolWorker) bool { return !w.checked }) {
		select {
		case p.changed <- struct{}{}:
		default:
		}
	}
}

func (p *Pool) loadCache(name string) workerCache {
	var c workerCache
	path := p.cachePath(name)
	if path == "" {
		return c
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	if err := json.Unmarshal(data, &c); err != nil {
		logx.Warnf("tagger: %s: %v", path, err)
		return workerCache{}
	}
	return c
}

func (p *Pool) saveCache(w *poolWorker, name string, c workerCache) {
	path := p.cachePath(name)
	if path == "" {
		return
	}
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	p.mu.Lock()
	listed := slices.Contains(p.workers, w)
	p.mu.Unlock()
	if !listed {
		return
	}
	data, err := json.Marshal(c)
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			err = fsx.WriteFile(path, data)
		}
	}
	if err != nil {
		logx.Warnf("tagger: keep what worker %s said: %v", name, err)
	}
}

// Forget drops a worker's kept descriptions.
func (p *Pool) Forget(name string) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	if path := p.cachePath(name); path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			logx.Warnf("tagger: %s: %v", path, err)
		}
	}
}

// Refresh asks every worker not paused or on demand what it holds; one that
// does not answer is down until the next refresh.
func (p *Pool) Refresh(ctx context.Context) { p.refresh(ctx, false) }

// Glance reads again what the workers that are up and not tagging hold, so a page shows a
// model copied in a moment ago; one that does not answer in time keeps
// its state for the next Refresh to settle.
func (p *Pool) Glance(ctx context.Context) { p.refresh(ctx, true) }

// Peek reads again only the state and loaded models of the workers that are
// up, for a block that polls; one that does not answer keeps its state.
func (p *Pool) Peek(ctx context.Context) {
	p.mu.Lock()
	var ws []*poolWorker
	for _, w := range p.workers {
		if w.up && !w.def.Paused && !w.def.OnDemand && w.def.URL != "" {
			ws = append(ws, w)
		}
	}
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, w := range ws {
		wg.Go(func() {
			p.mu.Lock()
			client := w.client
			p.mu.Unlock()
			info, err := client.Info(ctx)
			if err != nil {
				return
			}
			p.mu.Lock()
			w.cache.Info = info
			p.mu.Unlock()
		})
	}
	wg.Wait()
}

func (p *Pool) refresh(ctx context.Context, glance bool) {
	p.mu.Lock()
	var ws []*poolWorker
	for _, w := range p.workers {
		if w.def.Paused || w.def.OnDemand || w.def.URL == "" || glance && (!w.up || w.inUse > 0) {
			continue
		}
		ws = append(ws, w)
	}
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, w := range ws {
		wg.Go(func() {
			if p.refreshOne(ctx, w, glance, 30*time.Second) == nil && !glance {
				p.answered(w)
			}
		})
	}
	wg.Wait()
}

func (p *Pool) refreshOne(ctx context.Context, w *poolWorker, glance bool, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	p.mu.Lock()
	client, prev, up := w.client, w.cache, w.up
	p.mu.Unlock()
	next, err := describe(ctx, client, prev)
	for try := 0; !glance && up && try < sameWorkerRetries && worker.IsTransport(err); try++ {
		select {
		case <-ctx.Done():
		case <-time.After(p.retryWait << try):
		}
		next, err = describe(ctx, client, prev)
	}
	format := worker.FormatRGB8
	if err == nil && slices.Contains(next.Info.Formats, worker.FormatPNG) && p.far(ctx, client.BaseURL) {
		format = worker.FormatPNG
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil && glance {
		return err
	}
	var se *worker.StatusError
	if errors.As(err, &se) && se.Status == http.StatusUnauthorized && !w.checked && w.cache.Seen.IsZero() && !w.def.OnDemand && w.refusedAt.IsZero() {
		w.refusedAt = time.Now()
		return err
	}
	w.checked = true
	if err != nil {
		if w.up || w.downSince.IsZero() {
			w.downSince = time.Now()
			logx.Infof("tagger: worker %s is down: %v", w.def.Name, err)
		}
		w.up = false
		p.free.Broadcast()
		return err
	}
	if !w.up && !w.downSince.IsZero() {
		logx.Infof("tagger: worker %s is up", w.def.Name)
	}
	w.up, w.downSince, w.lost = true, time.Time{}, false
	w.format, w.client.Format = format, format
	changed := !sameAnswer(w.cache, next)
	w.cache = next
	p.free.Broadcast()
	if changed || next.Seen.Sub(w.seenSaved) >= seenSaveEvery {
		w.seenSaved = next.Seen
		go p.saveCache(w, w.def.Name, next)
	}
	return nil
}

var seenSaveEvery = 10 * time.Minute

var onAnswer atomic.Pointer[func(worker string)]

// SetAnswered has f called each time a worker answers a read of what it
// holds, a refresh's or a start's.
func SetAnswered(f func(worker string)) { onAnswer.Store(&f) }

func (p *Pool) answered(w *poolWorker) {
	if f := onAnswer.Load(); f != nil {
		p.mu.Lock()
		name := w.def.Name
		p.mu.Unlock()
		(*f)(name)
	}
}

// sameAnswer leaves out what moves while a worker only runs.
func sameAnswer(a, b workerCache) bool {
	for _, c := range []*workerCache{&a, &b} {
		c.Seen, c.Info.FreeBytes, c.Info.Busy, c.Info.Loaded = time.Time{}, nil, false, nil
	}
	return reflect.DeepEqual(a, b)
}

// Each try waits out a platform that holds a request while it starts a
// worker; the tries end when the worker answers or the start has taken
// longer than any does.
var (
	wakeTry   = 150 * time.Second
	wakeLimit = 6 * time.Minute
	wakeEvery = 5 * time.Second
)

// Wake starts the on-demand workers among names and reads what they hold,
// calling tick each second with the one it waits on; one that does not answer
// in time or refuses the token is an error.
func (p *Pool) Wake(ctx context.Context, names []string, tick func(name string, waited time.Duration)) error {
	p.mu.Lock()
	var ws []*poolWorker
	var found []string
	for _, w := range p.workers {
		if w.def.OnDemand && !w.def.Paused && slices.Contains(names, w.def.Name) {
			ws = append(ws, w)
			found = append(found, w.def.Name)
		}
	}
	p.mu.Unlock()
	for i, w := range ws {
		if err := p.wake(ctx, w, found[i], tick); err != nil {
			// What a call without an answer says is the worker's address.
			if _, ok := errors.AsType[*url.Error](err); ok && ctx.Err() == nil {
				logx.Warnf("tagger: worker %s did not start: %v", found[i], err)
				err = errors.New("it does not answer")
			}
			return fmt.Errorf("worker %s did not start: %w", found[i], err)
		}
		p.answered(w)
	}
	return nil
}

// A start the job's cancel cut short is no failure: the worker reads as it did
// before it.
func (p *Pool) wake(ctx context.Context, w *poolWorker, name string, tick func(string, time.Duration)) (err error) {
	p.mu.Lock()
	w.waking = true
	checked, up, downSince := w.checked, w.up, w.downSince
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		w.waking = false
		if err != nil && errors.Is(ctx.Err(), context.Canceled) {
			w.checked, w.up, w.downSince = checked, up, downSince
		}
		p.mu.Unlock()
	}()
	started := time.Now()
	done := make(chan error, 1)
	go func() {
		for {
			err := p.refreshOne(ctx, w, false, wakeTry)
			var se *worker.StatusError
			refused := errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden)
			if err == nil || refused || ctx.Err() != nil || time.Since(started) > wakeLimit {
				done <- err
				return
			}
			select {
			case <-ctx.Done():
				done <- ctx.Err()
				return
			case <-time.After(wakeEvery):
			}
		}
	}()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-t.C:
			if tick != nil {
				tick(name, time.Since(started))
			}
		}
	}
}

// OnDemand reports whether name is a worker left alone between jobs.
func (p *Pool) OnDemand(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.workers, func(w *poolWorker) bool { return w.def.OnDemand && w.def.Name == name })
}

// describe reads what a worker holds, fetching only the labels whose etag
// moved.
func describe(ctx context.Context, c worker.Client, prev workerCache) (workerCache, error) {
	next := workerCache{Labels: map[string]worker.Labels{}, Seen: time.Now()}
	var err error
	if next.Info, err = c.Info(ctx); err != nil {
		return prev, err
	}
	models, err := c.Models(ctx)
	if err != nil {
		return prev, err
	}
	next.Models, next.Others = splitKinds(models)
	if next.Catalog, err = c.Catalog(ctx); err != nil {
		return prev, err
	}
	for _, m := range next.Models {
		if m.LabelsETag == "" {
			continue
		}
		old, ok := prev.Labels[m.Name]
		if ok && old.ETag == m.LabelsETag {
			next.Labels[m.Name] = old
			continue
		}
		l, changed, err := c.Labels(ctx, m.Name, old.ETag)
		if err != nil {
			return prev, err
		}
		if !changed {
			l = old
		}
		next.Labels[m.Name] = l
	}
	return next, nil
}

// A worker that names no kind holds taggers alone.
func isTagger(kind worker.Kind) bool { return kind == "" || kind == worker.KindTagger }

func splitKinds(models []worker.Model) (taggers, others []worker.Model) {
	for _, m := range models {
		if isTagger(m.Kind) {
			taggers = append(taggers, m)
		} else {
			others = append(others, m)
		}
	}
	return taggers, others
}

type WorkerView struct {
	Name     string
	URL      string
	Local    bool
	Paused   bool
	OnDemand bool
	Waking   bool
	Up       bool
	Checked  bool
	Standby  bool
	// InUse is a tag call or an upscale on the worker, Upscaling no tag call
	// among them.
	InUse     bool
	Upscaling bool
	DownSince time.Time
	Info      worker.Info
	Models    []worker.Model
	// Others are the models that are no taggers.
	Others  []worker.Model
	Differs map[string]string
	Seen    time.Time
}

func (p *Pool) Workers() []WorkerView {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, held := p.held()
	out := make([]WorkerView, 0, len(p.workers))
	for _, w := range p.workers {
		v := WorkerView{
			Name: w.def.Name, URL: w.def.URL, Local: w.def.Local, Paused: w.def.Paused, OnDemand: w.def.OnDemand, Waking: w.waking,
			Up: w.up, Checked: w.checked, Standby: p.standsBy(w), InUse: w.inUse > 0 || len(w.upscaling) > 0,
			Upscaling: w.inUse == 0 && len(w.upscaling) > 0,
			DownSince: w.downSince, Info: w.cache.Info, Models: slices.Clone(w.cache.Models), Others: slices.Clone(w.cache.Others), Seen: w.cache.Seen,
		}
		for _, m := range w.cache.Models {
			if h := held[m.Name]; m.Digest != "" && m.Digest != h.model.Digest {
				if v.Differs == nil {
					v.Differs = map[string]string{}
				}
				v.Differs[m.Name] = h.from
			}
		}
		out = append(out, v)
	}
	return out
}

// heldModel is a model's first copy with a digest, or its first while none
// has one.
type heldModel struct {
	model  worker.Model
	labels worker.Labels
	// The worker the copy is from.
	from string
	// A worker holding this copy can run it now and its check has not failed.
	usable bool
	// One of those is not on demand.
	standing bool
	// Why a check of a copy that could otherwise run failed.
	failing string
	catalog *worker.CatalogEntry
}

// held lists every model a worker holds, in worker order. Caller holds
// p.mu.
func (p *Pool) held() ([]string, map[string]*heldModel) {
	var order []string
	out := map[string]*heldModel{}
	for _, w := range p.workers {
		for _, m := range w.cache.Models {
			h, ok := out[m.Name]
			switch {
			case !ok:
				h = &heldModel{model: m, labels: w.cache.Labels[m.Name], from: w.def.Name}
				out[m.Name] = h
				order = append(order, m.Name)
			case h.model.Digest == "" && m.Digest != "":
				*h = heldModel{model: m, labels: w.cache.Labels[m.Name], from: w.def.Name}
			case m.Digest != h.model.Digest:
				continue
			}
			switch {
			case !m.Ready || !runnable(w):
			case w.failing[m.Name] != "":
				h.failing = cmp.Or(h.failing, w.failing[m.Name])
			default:
				h.usable = true
				h.standing = h.standing || !w.def.OnDemand
			}
		}
	}
	for _, w := range p.workers {
		for i, e := range w.cache.Catalog {
			if h, ok := out[e.Name]; ok && h.catalog == nil && isTagger(e.Kind) {
				h.catalog = &w.cache.Catalog[i]
			}
		}
	}
	return order, out
}

// runnable is a worker a call may go to now. Caller holds p.mu.
// An on-demand worker is not polled, so its last answer says nothing of
// now: a job that names it finds out.
func runnable(w *poolWorker) bool {
	return !w.def.Paused && w.def.URL != "" && (w.def.OnDemand || w.up || !w.checked)
}

func (p *Pool) heldModel(name string) (heldModel, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, held := p.held()
	h, ok := held[name]
	if !ok {
		return heldModel{}, false
	}
	return *h, true
}

// CallKey is the same for taggers whose models go in one call, those
// that take the same frame; "" for one no worker holds.
func CallKey(name string) string {
	h, ok := CurrentPool().heldModel(name)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d-%d-%d-%d", h.model.Input.Size, h.model.Input.Fill[0], h.model.Input.Fill[1], h.model.Input.Fill[2])
}

// Catalog is the taggers of every worker's catalog, by name in worker order,
// the newest worker's entry for a name several list: an older one describes
// it as its own release did.
func (p *Pool) Catalog() []worker.CatalogEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []worker.CatalogEntry
	var from []string
	for _, w := range p.workers {
		for _, e := range w.cache.Catalog {
			if !isTagger(e.Kind) {
				continue
			}
			switch i := slices.IndexFunc(out, func(o worker.CatalogEntry) bool { return o.Name == e.Name }); {
			case i < 0:
				out, from = append(out, e), append(from, w.cache.Info.Version)
			case newerVersion(w.cache.Info.Version, from[i]):
				out[i], from[i] = e, w.cache.Info.Version
			}
		}
	}
	return out
}

// newerVersion compares two versions a worker reports, vMAJOR.MINOR.PATCH;
// one that reads otherwise, a dev build's, is newer than any release.
func newerVersion(a, b string) bool {
	return slices.Compare(versionKey(a), versionKey(b)) > 0
}

func versionKey(v string) []int {
	parts := strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3)
	if len(parts) != 3 {
		return []int{math.MaxInt}
	}
	parts[2], _, _ = strings.Cut(parts[2], "-")
	key := make([]int, 3)
	for i, s := range parts {
		n, err := strconv.Atoi(s)
		if err != nil {
			return []int{math.MaxInt}
		}
		key[i] = n
	}
	return key
}

// WorkerCatalog is one worker's catalog as it last answered, models of every
// kind, nil when it never did.
func (p *Pool) WorkerCatalog(name string) []worker.CatalogEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	if w := p.find(name); w != nil {
		return slices.Clone(w.cache.Catalog)
	}
	return nil
}

// JobWorker is a worker a job can be given to now, up or started on demand
// and not paused, with the models it can run.
type JobWorker struct {
	Name, Provider string
	Local          bool
	// OnDemand is started by the job that names it.
	OnDemand bool
	Slots    int
	Holds    []string
}

func (p *Pool) JobWorkers() []JobWorker {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, held := p.held()
	var out []JobWorker
	for _, w := range p.workers {
		if !runnable(w) || !w.up && !w.def.OnDemand {
			continue
		}
		jw := JobWorker{Name: w.def.Name, Provider: w.cache.Info.Provider, Local: w.def.Local, OnDemand: w.def.OnDemand, Slots: w.slots()}
		for _, m := range w.cache.Models {
			if holdsCopy(w, m.Name, held) {
				jw.Holds = append(jw.Holds, m.Name)
			}
		}
		out = append(out, jw)
	}
	return out
}

// Probe asks a worker not yet listed what it says of itself. An
// on-demand one is asked until ctx ends, as it may be starting; a refused
// token ends the asking.
func (p *Pool) Probe(ctx context.Context, def WorkerDef) (worker.Info, error) {
	c := worker.Client{BaseURL: def.URL, Token: def.Token, Gateway: def.Gateway, HTTP: p.httpClient}
	for {
		info, err := c.Info(ctx)
		var se *worker.StatusError
		refused := errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden)
		if err == nil || refused || !def.OnDemand {
			return info, err
		}
		select {
		case <-ctx.Done():
			return info, err
		case <-time.After(wakeEvery):
		}
	}
}

// Answers is whether the paired worker named name answers with the token
// monbooru holds, and the address it was called at.
func (p *Pool) Answers(ctx context.Context, name string) (string, bool) {
	p.mu.Lock()
	i := slices.IndexFunc(p.workers, func(w *poolWorker) bool { return w.def.Name == name && !w.def.Local })
	if i < 0 {
		p.mu.Unlock()
		return "", false
	}
	client, at := p.workers[i].client, p.workers[i].def.URL
	p.mu.Unlock()
	_, err := client.Info(ctx)
	return at, err == nil
}

// HasWorker is false while no worker is enabled or paired.
func (p *Pool) HasWorker() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.workers) > 0
}

var errNoWorker = errors.New("no worker")

// eligible lists the runnable workers holding the pool's copy of every model;
// the local one stands by once a remote one qualifies, unless only names the
// workers. Caller holds p.mu.
func (p *Pool) eligible(models []string, skip map[*poolWorker]bool, only []string) []*poolWorker {
	return p.holding(models, skip, only, func(w *poolWorker) bool { return runnable(w) && !w.lost })
}

func stopped(w *poolWorker) bool { return !w.def.Paused && w.def.URL != "" && w.checked && !w.up }

func (p *Pool) holding(models []string, skip map[*poolWorker]bool, only []string, can func(*poolWorker) bool) []*poolWorker {
	_, held := p.held()
	var local, remote []*poolWorker
	for _, w := range p.workers {
		if skip[w] || !can(w) || only != nil && !slices.Contains(only, w.def.Name) || w.def.OnDemand && only == nil {
			continue
		}
		if slices.ContainsFunc(models, func(name string) bool { return !holdsCopy(w, name, held) }) {
			continue
		}
		if w.def.Local {
			local = append(local, w)
		} else {
			remote = append(remote, w)
		}
	}
	if only != nil {
		return append(remote, local...)
	}
	if len(remote) > 0 {
		return remote
	}
	return local
}

func (p *Pool) standsBy(w *poolWorker) bool {
	if !w.def.Local {
		return false
	}
	order, _ := p.held()
	paired := false
	for _, name := range order {
		ws := p.eligible([]string{name}, nil, nil)
		if slices.Contains(ws, w) {
			return false
		}
		paired = paired || len(ws) > 0
	}
	return paired
}

func holdsCopy(w *poolWorker, name string, held map[string]*heldModel) bool {
	h := held[name]
	i := slices.IndexFunc(w.cache.Models, func(m worker.Model) bool { return m.Name == name })
	return h != nil && i >= 0 && w.cache.Models[i].Ready && w.cache.Models[i].Digest == h.model.Digest && w.failing[name] == ""
}

// JobSlots is how many calls, one per group of models, the workers that
// may take a job's calls run at once, a non-nil only keeping the workers it
// names, 0 when none may; and whether a worker other than the local one is
// among them.
func (p *Pool) JobSlots(groups [][]string, only []string) (n int, remote bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, w := range p.takers(groups, only) {
		n += w.slots()
		remote = remote || !w.def.Local
	}
	return n, remote
}

// takers is each worker that may take one of groups' calls, or a part of
// one, once. Caller holds p.mu.
func (p *Pool) takers(groups [][]string, only []string) []*poolWorker {
	var out []*poolWorker
	for _, models := range groups {
		ws := p.eligible(models, nil, only)
		if len(ws) == 0 {
			for _, m := range models {
				ws = append(ws, p.eligible([]string{m}, nil, only)...)
			}
		}
		for _, w := range ws {
			if !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	return out
}

// Tag runs frames through models on the workers that hold them, waiting for
// a free slot, and names the worker that answered; a call lost in transport
// is retried on its worker, then on others, three workers at most. A 5xx
// goes to another worker at once, or is retried on a worker alone in
// holding the models, which stays up. A model a worker is not ready to run
// goes to another worker too, and fails the call on a worker alone.
func (p *Pool) Tag(ctx context.Context, req worker.TagRequest, frames [][]byte, only []string) (worker.TagResponse, string, error) {
	if parts := p.split(req.Models, only); len(parts) > 1 {
		return p.tagParts(ctx, req, frames, only, parts)
	}
	interactive := req.Priority == worker.PriorityInteractive
	skip := map[*poolWorker]bool{}
	fails := map[*poolWorker]int{}
	var lastErr error
	var again *poolWorker
	for len(skip) < 3 {
		w, err := p.acquire(ctx, req.Models, interactive, skip, only, again)
		if err != nil {
			if lastErr != nil && errors.Is(err, errNoWorker) {
				return worker.TagResponse{}, "", lastErr
			}
			return worker.TagResponse{}, "", err
		}
		p.mu.Lock()
		client, name := w.client, w.def.Name
		p.mu.Unlock()
		resp, err := client.Tag(ctx, req, frames)
		p.release(w)
		if err == nil {
			return resp, name, nil
		}
		if ctx.Err() != nil {
			return worker.TagResponse{}, "", ctx.Err()
		}
		silent := errors.Is(err, context.DeadlineExceeded)
		var se *worker.StatusError
		faulted := errors.As(err, &se) && se.Status >= http.StatusInternalServerError
		notReady := se != nil && se.Code == worker.CodeNotReady
		if !worker.IsTransport(err) && !silent && !faulted && !notReady {
			return worker.TagResponse{}, "", fmt.Errorf("worker %s: %w", name, err)
		}
		lastErr = fmt.Errorf("worker %s stopped answering", name)
		again = nil
		fails[w]++
		if faulted || notReady {
			lastErr = fmt.Errorf("worker %s: %w", name, err)
			skip[w] = true
			p.mu.Lock()
			others := len(p.eligible(req.Models, skip, only)) > 0
			p.mu.Unlock()
			if others {
				logx.Infof("tagger: worker %s: %v; trying another", name, err)
				continue
			}
			if notReady {
				return worker.TagResponse{}, "", lastErr
			}
			delete(skip, w)
		}
		if !silent && fails[w] <= sameWorkerRetries {
			logx.Infof("tagger: worker %s: %v; trying it again", name, err)
			select {
			case <-ctx.Done():
				return worker.TagResponse{}, "", ctx.Err()
			case <-time.After(p.retryWait << (fails[w] - 1)):
			}
			again = w
			continue
		}
		if !faulted {
			p.markDown(w, err)
		}
		skip[w] = true
	}
	return worker.TagResponse{}, "", lastErr
}

// split cuts models no worker holds together into parts that each one
// does, the worker holding the most of what is left taking its share
// first; nil when one worker holds them all or a model has no holder.
func (p *Pool) split(models, only []string) [][]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(models) < 2 || len(p.eligible(models, nil, only)) > 0 {
		return nil
	}
	holders := map[string][]*poolWorker{}
	for _, m := range models {
		if holders[m] = p.eligible([]string{m}, nil, only); len(holders[m]) == 0 {
			return nil
		}
	}
	var parts [][]string
	left := slices.Clone(models)
	for len(left) > 0 {
		var best *poolWorker
		var bestPart []string
		for _, w := range p.workers {
			var part []string
			for _, m := range left {
				if slices.Contains(holders[m], w) {
					part = append(part, m)
				}
			}
			if len(part) > len(bestPart) {
				best, bestPart = w, part
			}
		}
		if best == nil {
			return nil
		}
		parts = append(parts, bestPart)
		left = slices.DeleteFunc(left, func(m string) bool { return slices.Contains(bestPart, m) })
	}
	return parts
}

// tagParts runs each part as its own call and answers in req's model
// order, naming the workers that answered a part, "a+b".
func (p *Pool) tagParts(ctx context.Context, req worker.TagRequest, frames [][]byte, only []string, parts [][]string) (worker.TagResponse, string, error) {
	got := map[string]worker.ModelScores{}
	var by []string
	for _, part := range parts {
		sub := req
		sub.Models = part
		resp, name, err := p.Tag(ctx, sub, frames, only)
		if err != nil {
			return worker.TagResponse{}, "", err
		}
		if !slices.Contains(by, name) {
			by = append(by, name)
		}
		for i, m := range part {
			got[m] = resp.Results[i]
		}
	}
	var out worker.TagResponse
	for _, m := range req.Models {
		out.Results = append(out.Results, got[m])
	}
	slices.Sort(by)
	return out, strings.Join(by, "+"), nil
}

func (p *Pool) markDown(w *poolWorker, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if w.up || w.downSince.IsZero() {
		logx.Warnf("tagger: worker %s is down: %v", w.def.Name, err)
		w.downSince = time.Now()
	}
	w.up, w.checked, w.lost = false, true, true
	p.free.Broadcast()
}

// acquire takes a slot on a worker that holds models, on again while it may
// still take the call.
func (p *Pool) acquire(ctx context.Context, models []string, interactive bool, skip map[*poolWorker]bool, only []string, again *poolWorker) (*poolWorker, error) {
	stop := context.AfterFunc(ctx, func() {
		p.mu.Lock()
		p.free.Broadcast()
		p.mu.Unlock()
	})
	defer stop()
	p.mu.Lock()
	defer p.mu.Unlock()
	call := &slotCall{models, skip, only, again}
	if interactive {
		p.interactive = append(p.interactive, call)
		defer func() {
			p.interactive = slices.DeleteFunc(p.interactive, func(c *slotCall) bool { return c == call })
			// A batch call it held back may take what it leaves free.
			p.free.Broadcast()
		}()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ws := p.mayTake(call)
		if len(ws) == 0 {
			if down := p.holding(models, skip, only, stopped); len(down) > 0 {
				return nil, fmt.Errorf("worker %s stopped answering", down[0].def.Name)
			}
			return nil, fmt.Errorf("%w holds %s", errNoWorker, strings.Join(models, ", "))
		}
		// The one with the most free slots, so a worker that also takes the
		// job's other calls leaves this one to the rest.
		var best *poolWorker
		for _, w := range ws {
			if !interactive && p.wanted(w) {
				continue
			}
			if free := w.slots() - w.inUse; free > 0 && (best == nil || free > best.slots()-best.inUse) {
				best = w
			}
		}
		if best != nil {
			best.inUse++
			return best, nil
		}
		p.waiting++
		p.free.Wait()
		p.waiting--
	}
}

// Caller holds p.mu.
func (p *Pool) mayTake(c *slotCall) []*poolWorker {
	ws := p.eligible(c.models, c.skip, c.only)
	if slices.Contains(ws, c.again) {
		return []*poolWorker{c.again}
	}
	return ws
}

// wanted is a worker a person's waiting call may go to. Caller holds p.mu.
func (p *Pool) wanted(w *poolWorker) bool {
	return slices.ContainsFunc(p.interactive, func(c *slotCall) bool { return slices.Contains(p.mayTake(c), w) })
}

// Load is where the calls stand: how many wait for a slot, and the slots
// free on the workers the running job may use.
type Load struct {
	Busy    bool
	Waiting int
	Free    int
}

func (p *Pool) Load() Load {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := Load{Waiting: p.waiting}
	for _, w := range p.workers {
		l.Busy = l.Busy || w.inUse > 0
	}
	if p.job != nil {
		for _, w := range p.takers(p.job.groups, p.job.only) {
			l.Free += max(0, w.slots()-w.inUse)
		}
	}
	l.Busy = l.Busy || l.Waiting > 0
	return l
}

func (p *Pool) release(w *poolWorker) {
	p.mu.Lock()
	w.inUse--
	p.free.Broadcast()
	p.mu.Unlock()
}

// Run refreshes the pool every interval until ctx ends, and again within
// seconds while a worker is still reading a model's weights or went down
// moments ago, as one just started does.
func (p *Pool) Run(ctx context.Context, interval time.Duration) {
	for {
		p.Refresh(ctx)
		wait := interval
		if p.reading() || p.justDown(30*time.Second) || p.justRefused() {
			wait = min(interval, 2*time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-p.changed:
		}
	}
}

func (p *Pool) justDown(within time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.workers, func(w *poolWorker) bool {
		return !w.def.Paused && !w.up && !w.downSince.IsZero() && time.Since(w.downSince) < within
	})
}

func (p *Pool) justRefused() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.workers, func(w *poolWorker) bool { return !w.def.Paused && !w.checked && !w.refusedAt.IsZero() })
}

func (p *Pool) reading() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, w := range p.workers {
		if w.up && slices.ContainsFunc(slices.Concat(w.cache.Models, w.cache.Others), func(m worker.Model) bool { return m.Reason == reasonReading }) {
			return true
		}
	}
	return false
}

// WorkersDescribed is whether every worker the refresh asks has said once
// what it holds, now or in a run before, and whether every worker has: until
// then a tagger one holds reads as missing.
func WorkersDescribed() (asked, all bool) {
	p := CurrentPool()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.workers) == 0 {
		return false, false
	}
	asked, all = true, true
	for _, w := range p.workers {
		if w.cache.Seen.IsZero() {
			all = false
			asked = asked && (w.def.Paused || w.def.OnDemand)
		}
	}
	return asked, all
}

// farAddress is whether rawURL names a host outside this machine and its
// private networks, where raw frames would wait on the link. A name that
// does not resolve counts as near.
func farAddress(ctx context.Context, rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return false
	}
	ips := []net.IP{net.ParseIP(u.Hostname())}
	if ips[0] == nil {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if ips, err = net.DefaultResolver.LookupIP(ctx, "ip", u.Hostname()); err != nil {
			return false
		}
	}
	return slices.ContainsFunc(ips, func(ip net.IP) bool {
		return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified()
	})
}
