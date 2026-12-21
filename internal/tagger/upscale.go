package tagger

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"slices"
	"time"

	"github.com/monbooru/monbooru/internal/shared/worker"
)

type Unavailable struct{ Code, Reason string }

func (u *Unavailable) Error() string { return u.Reason }

const (
	CodeNoModel       = "no_model"
	CodeNotReady      = "not_ready"
	CodeWorkerTooOld  = "worker_too_old"
	CodeWorkerAsleep  = "worker_asleep"
	CodeWorkerPaused  = "worker_paused"
	CodeWorkerOffline = "worker_offline"
)

var (
	// ErrTagging holds an upscale back while a worker that could run it tags
	// or is about to.
	ErrTagging   = errors.New("the workers are tagging")
	ErrUpscaling = errors.New("the workers are upscaling")
)

// MaxHeld is how long tagging holds an upscale back: past it one goes ahead
// on each worker, its tiles taking turns with the tag calls, and the next
// waits as long again.
var MaxHeld = 5 * time.Minute

type UpscaleAsk struct {
	// Interactive is for a person waiting: nothing holds it back.
	Interactive bool
	// Workers keeps it to these, which may be started on demand; none is any
	// worker but one on demand.
	Workers []string
	// Since is when tagging first held it back, zero until then.
	Since time.Time
}

// Upscaling is an upscale's place on a worker, until Release.
type Upscaling struct {
	Worker   string
	Client   worker.Client
	OnDemand bool
	pool     *Pool
	w        *poolWorker
	model    string
}

func (u *Upscaling) Release() {
	u.pool.mu.Lock()
	defer u.pool.mu.Unlock()
	if u.w.upscaling[u.model]--; u.w.upscaling[u.model] == 0 {
		delete(u.w.upscaling, u.model)
	}
}

// Lost marks the worker down after a call that never reached it.
func (u *Upscaling) Lost(err error) { u.pool.markDown(u.w, err) }

func (p *Pool) Upscaler(name string, workers []string) (worker.Model, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, _, _, err := p.upscalers(name, workers)
	return m, err
}

// HoldsUpscaler is false for a model none of workers holds, or no worker
// when workers is empty, once each one said what it holds.
func (p *Pool) HoldsUpscaler(name string, workers []string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, w := range p.workers {
		if len(workers) > 0 && !slices.Contains(workers, w.def.Name) {
			continue
		}
		if _, ok := upscalerOn(w, name); ok || w.cache.Seen.IsZero() {
			return true
		}
	}
	return false
}

// UpscalerHolders names the workers that hold name.
func (p *Pool) UpscalerHolders(name string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, w := range p.workers {
		if _, ok := upscalerOn(w, name); ok {
			out = append(out, w.def.Name)
		}
	}
	return out
}

func upscalerOn(w *poolWorker, name string) (worker.Model, bool) {
	i := slices.IndexFunc(w.cache.Others, func(m worker.Model) bool { return m.Kind == worker.KindUpscaler && m.Name == name })
	if i < 0 {
		return worker.Model{}, false
	}
	return w.cache.Others[i], true
}

// upscalers are the workers that can run name's first copy with a digest, or
// its first while none has one: those that stand, the paired ones first, else
// the ones on demand that workers names, which may be started. Caller holds
// p.mu.
func (p *Pool) upscalers(name string, workers []string) (m worker.Model, paired, rest []*poolWorker, err error) {
	var holders []*poolWorker
	named := false
	for _, w := range p.workers {
		c, ok := upscalerOn(w, name)
		if !ok {
			continue
		}
		if len(workers) > 0 && !slices.Contains(workers, w.def.Name) {
			named = true
			continue
		}
		if len(holders) == 0 || m.Digest == "" && c.Digest != "" {
			m = c
		}
		holders = append(holders, w)
	}
	switch {
	case len(holders) == 0 && named:
		return m, nil, nil, &Unavailable{CodeNoModel, "none of the workers the plugin's row names holds " + name}
	case len(holders) == 0:
		return m, nil, nil, p.noUpscaler(name)
	}
	var why *Unavailable
	var asleep []*poolWorker
	for _, w := range holders {
		c, _ := upscalerOn(w, name)
		switch u := cantUpscale(w, c, len(workers) > 0); {
		case c.Digest != m.Digest:
		case u != nil:
			why = cmp.Or(why, u)
		case w.def.OnDemand:
			asleep = append(asleep, w)
		case w.def.Local:
			rest = append(rest, w)
		default:
			paired = append(paired, w)
		}
	}
	if len(paired)+len(rest) == 0 {
		rest = asleep
	}
	if len(paired)+len(rest) == 0 {
		return m, nil, nil, why
	}
	return m, paired, rest, nil
}

const installFromRegistry = ": install it from monloader's Registry"

func (p *Pool) noUpscaler(name string) *Unavailable {
	old := ""
	for _, w := range p.workers {
		if slices.Contains(w.cache.Info.Tasks, worker.TaskUpscale) {
			return &Unavailable{CodeNoModel, "no worker holds " + name + installFromRegistry}
		}
		if !w.cache.Seen.IsZero() {
			old = cmp.Or(old, w.def.Name)
		}
	}
	switch {
	case len(p.workers) == 0:
		return &Unavailable{CodeNoModel, "there is no worker to run " + name}
	case old == "":
		return &Unavailable{CodeNoModel, "no worker said yet that it holds " + name + installFromRegistry}
	}
	return &Unavailable{CodeWorkerTooOld, fmt.Sprintf("%s needs monworker v1.1.0 to run %s", old, name)}
}

func cantUpscale(w *poolWorker, m worker.Model, named bool) *Unavailable {
	switch name := w.def.Name; {
	case w.def.Paused:
		return &Unavailable{CodeWorkerPaused, name + " is paused"}
	case w.def.OnDemand && !named:
		return &Unavailable{CodeWorkerAsleep, name + " starts on demand, and the plugin's row does not name it"}
	case !runnable(w):
		return &Unavailable{CodeWorkerOffline, name + " does not answer"}
	case w.failing[m.Name] != "":
		return &Unavailable{CodeNotReady, m.Name + " failed its check on " + name + ": " + w.failing[m.Name]}
	case !m.Ready:
		return &Unavailable{CodeNotReady, m.Name + " is not ready on " + name + ": " + m.Reason}
	}
	return nil
}

// TakeUpscaler gives an upscale its worker, or says what holds it back,
// ErrTagging or ErrUpscaling, or an *Unavailable. Only one that nobody waits
// for is held back.
func (p *Pool) TakeUpscaler(name string, ask UpscaleAsk) (*Upscaling, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, paired, rest, err := p.upscalers(name, ask.Workers)
	if err != nil {
		return nil, err
	}
	held := ErrUpscaling
	free := func(w *poolWorker) bool {
		switch {
		case ask.Interactive:
			return true
		case len(w.upscaling) > 0:
			return false
		case p.tagging(w) && !overdue(w, ask.Since):
			held = ErrTagging
			return false
		}
		return true
	}
	var best *poolWorker
	for _, ws := range [][]*poolWorker{paired, rest} {
		for _, w := range ws {
			if free(w) && (best == nil || len(w.upscaling) < len(best.upscaling)) {
				best = w
			}
		}
		if best != nil {
			break
		}
	}
	if best == nil {
		return nil, held
	}
	if !ask.Interactive && p.tagging(best) {
		best.letIn = time.Now()
	}
	return p.startUpscale(best, name), nil
}

func (p *Pool) startUpscale(w *poolWorker, model string) *Upscaling {
	if w.upscaling == nil {
		w.upscaling = map[string]int{}
	}
	w.upscaling[model]++
	return &Upscaling{Worker: w.def.Name, Client: w.client, OnDemand: w.def.OnDemand, pool: p, w: w, model: model}
}

// tagging is a worker with tag calls on it or that a running job may send
// some to, whose next ones would wait behind a tile. Caller holds p.mu.
func (p *Pool) tagging(w *poolWorker) bool {
	return w.inUse > 0 || w.waking || p.job != nil && slices.Contains(p.takers(p.job.groups, p.job.only), w)
}

func overdue(w *poolWorker, since time.Time) bool {
	if w.letIn.After(since) {
		since = w.letIn
	}
	return !since.IsZero() && time.Since(since) >= MaxHeld
}

func (p *Pool) Upscales(name, model string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.find(name)
	return w != nil && w.upscaling[model] > 0
}

// A tile takes a CPU some ten seconds, a slow one a minute, and the model is
// read first.
var checkUpscaleLimit = 5 * time.Minute

const checkUpscaleSide = 64

func (p *Pool) checkUpscaler(ctx context.Context, w *poolWorker, m worker.Model, picture image.Image) error {
	p.mu.Lock()
	up := p.startUpscale(w, m.Name)
	p.mu.Unlock()
	defer up.Release()
	ctx, cancel := context.WithTimeout(ctx, checkUpscaleLimit)
	defer cancel()
	var frame bytes.Buffer
	if err := encodeRGB(&frame, padAndResize(picture, checkUpscaleSide, m.Input.Fill)); err != nil {
		return err
	}
	job, err := up.Client.Upscale(ctx, worker.UpscaleRequest{Model: m.Name, Priority: worker.PriorityInteractive}, frame.Bytes())
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = up.Client.DeleteUpscale(ctx, job.ID)
	}()
	for {
		at, err := up.Client.UpscaleProgress(ctx, job.ID)
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return fmt.Errorf("a %d px picture took more than %s", checkUpscaleSide, checkUpscaleLimit)
		case err != nil:
			return err
		case at.Error != "":
			return errors.New(at.Error)
		case at.Done >= at.Total:
			return checkUpscaled(ctx, up.Client, job.ID, checkUpscaleSide*m.Scale)
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func checkUpscaled(ctx context.Context, c worker.Client, id string, side int) error {
	body, _, err := c.UpscaleResult(ctx, id)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	img, err := png.Decode(body)
	if err != nil {
		return fmt.Errorf("the upscaled picture: %w", err)
	}
	if got := img.Bounds().Size(); got != image.Pt(side, side) {
		return fmt.Errorf("the upscaled picture is %dx%d, not %d px a side", got.X, got.Y, side)
	}
	return nil
}
