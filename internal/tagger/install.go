package tagger

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net/http"
	"slices"
	"time"

	"github.com/monbooru/monbooru/internal/shared/worker"
)

// InstallClient calls the named worker with no overall time limit: a model
// file is sent for as long as it moves.
func (p *Pool) InstallClient(name string) (worker.Client, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.find(name)
	if w == nil {
		return worker.Client{}, false
	}
	c := w.client
	c.HTTP = &http.Client{Transport: p.httpClient.Transport, CheckRedirect: p.httpClient.CheckRedirect}
	return c, true
}

// Reread reads what the named worker holds again, on demand or not, and goes
// on when ctx ends; one that does not answer within limit keeps its state.
func (p *Pool) Reread(ctx context.Context, name string, limit time.Duration) {
	p.mu.Lock()
	w := p.find(name)
	read := w != nil && !w.def.Paused && w.def.URL != ""
	p.mu.Unlock()
	if read {
		_ = p.refreshOne(context.WithoutCancel(ctx), w, true, limit)
	}
}

func ReadingWeights(m worker.Model) bool { return !m.Ready && m.Reason == reasonReading }

func (p *Pool) workerModel(name, model string) (worker.Model, *poolWorker, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.find(name)
	if w == nil {
		return worker.Model{}, nil, fmt.Errorf("no worker %s", name)
	}
	all := slices.Concat(w.cache.Models, w.cache.Others)
	i := slices.IndexFunc(all, func(m worker.Model) bool { return m.Name == model })
	if i < 0 {
		return worker.Model{}, nil, fmt.Errorf("%s does not hold %s", name, model)
	}
	return all[i], w, nil
}

func (p *Pool) find(name string) *poolWorker {
	i := slices.IndexFunc(p.workers, func(w *poolWorker) bool { return w.def.Name == name })
	if i < 0 {
		return nil
	}
	return p.workers[i]
}

// SetFailing marks the worker's copy of model as failing a check, with why;
// an empty why clears it. A failing copy takes no tag call.
func (p *Pool) SetFailing(name, model, why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.find(name)
	if w == nil {
		return
	}
	if why == "" {
		delete(w.failing, model)
		return
	}
	if w.failing == nil {
		w.failing = map[string]string{}
	}
	w.failing[model] = why
}

// Failing is why the worker's copy of model last failed a check.
func (p *Pool) Failing(name, model string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if w := p.find(name); w != nil {
		return w.failing[model]
	}
	return ""
}

// readingPoll is how often a check asks again whether a worker has read the
// weights of the model it checks.
var readingPoll = time.Second

// CheckModel runs picture through model on the named worker alone, once the
// worker has read its weights.
func (p *Pool) CheckModel(ctx context.Context, name, model string, picture image.Image) error {
	m, w, err := p.workerModel(name, model)
	for err == nil && ReadingWeights(m) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(readingPoll):
		}
		p.Reread(ctx, name, readingPoll)
		m, w, err = p.workerModel(name, model)
	}
	if err != nil {
		return err
	}
	p.mu.Lock()
	client := w.client
	p.mu.Unlock()
	if !m.Ready {
		return errors.New(m.Reason)
	}
	if m.Kind == worker.KindUpscaler {
		return p.checkUpscaler(ctx, w, m, picture)
	}
	frame := rgb8(padAndResize(picture, m.Input.Size, m.Input.Fill))
	resp, err := client.Tag(ctx, worker.TagRequest{Models: []string{model}, Priority: worker.PriorityInteractive, Frames: worker.FrameSpec{Size: m.Input.Size}}, [][]byte{frame})
	if err != nil {
		return err
	}
	if len(resp.Results) == 0 {
		return errors.New("the worker answered no scores")
	}
	return nil
}
