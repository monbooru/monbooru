// Package infer runs the models plugins ask for on the workers: a queue per
// plugin, below the tagging unless someone waits for the result.
package infer

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/worker"
)

const MaxWaiting = 8

var (
	ErrFull    = fmt.Errorf("%d calls wait already", MaxWaiting)
	ErrGone    = errors.New("no such job: deleted, expired, or lost with a restart")
	ErrNotDone = errors.New("the job is not done")
)

var (
	turnEvery = 250 * time.Millisecond
	// silentFor is how long a worker that stops answering has to come back.
	silentFor = 30 * time.Second
)

const (
	callTimeout = 10 * time.Second
	sendTimeout = 2 * time.Minute

	sameWorkerTries = 3
	maxTries        = 3 * sameWorkerTries
)

// Call is what a plugin asks for. Frame is the PNG the worker gets, a file
// the queue removes.
type Call struct {
	// Token is the id of the plugin's token, which alone sees the job.
	Token, Plugin, Model string
	// Image is 0 for a picture of the plugin's own.
	Gallery string
	Image   int64
	Frame   string
}

type job struct {
	Call
	id       string
	ctx      context.Context
	cancel   context.CancelFunc
	progress worker.UpscaleProgress
	ended    bool
	// client and remote are where the result is, once it is made.
	client worker.Client
	remote string
	tries  int
}

type Queue struct {
	// Awaited reports whether someone looks at the image now and waits for
	// what the plugin makes of it; such a job passes the tagging. Nil is no.
	Awaited func(plugin, gallery string, image int64) bool
	// Workers are those a plugin's runs keep to, none for any.
	Workers func(plugin string) []string

	mu   sync.Mutex
	jobs map[string]*job
	// lanes are each token's jobs that did not end, the running one among
	// them, in the order they came.
	lanes   map[string][]*job
	running map[string]bool
	closed  bool
	wg      sync.WaitGroup
}

func New() *Queue {
	return &Queue{jobs: map[string]*job{}, lanes: map[string][]*job{}, running: map[string]bool{}}
}

func (q *Queue) Room(token string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.room(token)
}

func (q *Queue) room(token string) error {
	if len(q.lanes[token]) > MaxWaiting {
		return ErrFull
	}
	return nil
}

// Add takes the frame's file with the job; one it refuses stays the caller's.
func (q *Queue) Add(c Call) (id string, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return "", ErrGone
	}
	if err := q.room(c.Token); err != nil {
		return "", err
	}
	j := &job{Call: c, id: rand.Text()}
	j.ctx, j.cancel = context.WithCancel(context.Background())
	q.jobs[j.id] = j
	q.lanes[c.Token] = append(q.lanes[c.Token], j)
	if !q.running[c.Token] {
		q.running[c.Token] = true
		q.wg.Go(func() { q.run(c.Token) })
	}
	return j.id, nil
}

func (q *Queue) find(token, id string) (*job, error) {
	j, ok := q.jobs[id]
	if !ok || j.Token != token {
		return nil, ErrGone
	}
	return j, nil
}

// Progress counts tiles, one to come until the worker said how many: Done
// reaches Total once the result can be read.
func (q *Queue) Progress(token, id string) (worker.UpscaleProgress, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, err := q.find(token, id)
	if err != nil {
		return worker.UpscaleProgress{}, err
	}
	at := j.progress
	at.Total = max(1, at.Total)
	return at, nil
}

func (q *Queue) Result(ctx context.Context, token, id string) (io.ReadCloser, int64, error) {
	q.mu.Lock()
	j, err := q.find(token, id)
	if err != nil {
		q.mu.Unlock()
		return nil, 0, err
	}
	client, remote, failed := j.client, j.remote, j.progress.Error
	q.mu.Unlock()
	switch {
	case failed != "":
		return nil, 0, fmt.Errorf("%w: %s", ErrNotDone, failed)
	case remote == "":
		return nil, 0, ErrNotDone
	}
	body, size, err := client.UpscaleResult(ctx, remote)
	if gone(err) {
		q.forget(j)
		return nil, 0, ErrGone
	}
	return body, size, err
}

func (q *Queue) Drop(token, id string) error {
	q.mu.Lock()
	j, err := q.find(token, id)
	q.mu.Unlock()
	if err != nil {
		return err
	}
	q.forget(j)
	return nil
}

func (q *Queue) Keep(token func(id string) bool) {
	q.mu.Lock()
	var out []*job
	for _, j := range q.jobs {
		if !token(j.Token) {
			out = append(out, j)
		}
	}
	q.mu.Unlock()
	for _, j := range out {
		q.forget(j)
	}
}

func (q *Queue) Close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.Keep(func(string) bool { return false })
	done := make(chan struct{})
	go func() {
		q.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

func (q *Queue) forget(j *job) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.jobs[j.id] != j {
		return
	}
	delete(q.jobs, j.id)
	q.leave(j)
	j.cancel()
	if j.remote != "" {
		client, remote := j.client, j.remote
		q.wg.Go(func() { drop(client, remote) })
	}
}

func (q *Queue) leave(j *job) {
	_ = os.Remove(j.Frame)
	q.lanes[j.Token] = slices.DeleteFunc(q.lanes[j.Token], func(o *job) bool { return o == j })
}

func drop(c worker.Client, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	if err := c.DeleteUpscale(ctx, id); err != nil && !gone(err) {
		logx.Debugf("infer: %v", err)
	}
}

func gone(err error) bool {
	var se *worker.StatusError
	return errors.As(err, &se) && se.Status == http.StatusNotFound && se.Code == worker.CodeJobGone
}

func (q *Queue) end(j *job, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if j.ended || q.jobs[j.id] != j {
		return
	}
	j.ended = true
	q.leave(j)
	if err != nil {
		j.progress.Error = err.Error()
		logx.Warnf("infer: %s for plugin %s: %v", j.Model, j.Plugin, err)
	}
	time.AfterFunc(worker.UpscaleKept, func() { q.forget(j) })
}

// next is the token's job whose turn it is: one someone waits for, else the
// oldest. The lane ends with its last job.
func (q *Queue) next(token string) (j *job, awaited bool) {
	q.mu.Lock()
	lane := slices.Clone(q.lanes[token])
	if len(lane) == 0 {
		delete(q.lanes, token)
		delete(q.running, token)
	}
	q.mu.Unlock()
	if len(lane) == 0 {
		return nil, false
	}
	if q.Awaited != nil {
		for _, j := range lane {
			if j.Image != 0 && q.Awaited(j.Plugin, j.Gallery, j.Image) {
				return j, true
			}
		}
	}
	return lane[0], false
}

func (q *Queue) workers(plugin string) []string {
	if q.Workers == nil {
		return nil
	}
	return q.Workers(plugin)
}

func (q *Queue) run(token string) {
	var held time.Time
	for {
		j, awaited := q.next(token)
		if j == nil {
			return
		}
		up, err := tagger.CurrentPool().TakeUpscaler(j.Model, tagger.UpscaleAsk{
			Interactive: awaited, Workers: q.workers(j.Plugin), Since: held})
		switch {
		case errors.Is(err, tagger.ErrTagging):
			if held.IsZero() {
				held = time.Now()
			}
			time.Sleep(turnEvery)
		case errors.Is(err, tagger.ErrUpscaling):
			time.Sleep(turnEvery)
		case err != nil:
			q.end(j, err)
		default:
			held = time.Time{}
			q.upscale(j, up, awaited)
		}
	}
}

func (q *Queue) upscale(j *job, up *tagger.Upscaling, awaited bool) {
	defer up.Release()
	if up.OnDemand {
		if err := tagger.CurrentPool().Wake(j.ctx, []string{up.Worker}, nil); err != nil {
			q.end(j, err)
			return
		}
	}
	frame, err := os.ReadFile(j.Frame)
	if err != nil {
		q.end(j, err)
		return
	}
	priority := worker.PriorityBatch
	if awaited {
		priority = worker.PriorityInteractive
	}
	started := time.Now()
	// Not the job's own context: a worker that took the call when it ends
	// would keep an upscale nobody knows the id of.
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	remote, err := up.Client.Upscale(ctx, worker.UpscaleRequest{Model: j.Model, Priority: priority}, frame)
	var se *worker.StatusError
	switch {
	case errors.As(err, &se):
		q.end(j, fmt.Errorf("worker %s: %s", up.Worker, cmp.Or(se.Msg, se.Error())))
		return
	case err != nil:
		if j.tries++; j.tries%sameWorkerTries == 0 {
			up.Lost(err)
		}
		if j.tries == maxTries {
			q.end(j, fmt.Errorf("worker %s stopped answering", up.Worker))
		}
		time.Sleep(turnEvery)
		return
	}
	if err := q.follow(j, up, remote.ID); err != nil {
		drop(up.Client, remote.ID)
		q.end(j, err)
		return
	}
	logx.Infof("infer: %s for plugin %s on %s in %s", j.Model, j.Plugin, up.Worker, time.Since(started).Round(100*time.Millisecond))
}

func (q *Queue) follow(j *job, up *tagger.Upscaling, remote string) error {
	answered := time.Now()
	every := turnEvery
	for {
		ctx, cancel := context.WithTimeout(j.ctx, callTimeout)
		at, err := up.Client.UpscaleProgress(ctx, remote)
		cancel()
		var se *worker.StatusError
		switch {
		case j.ctx.Err() != nil:
			return j.ctx.Err()
		case gone(err):
			q.forget(j)
			return ErrGone
		case errors.As(err, &se) && se.Status < http.StatusInternalServerError:
			return fmt.Errorf("worker %s: %s", up.Worker, cmp.Or(se.Msg, se.Error()))
		case err != nil && time.Since(answered) > silentFor:
			up.Lost(err)
			return fmt.Errorf("worker %s stopped answering", up.Worker)
		case err != nil:
		case at.Error != "":
			return fmt.Errorf("worker %s: %s", up.Worker, at.Error)
		default:
			answered = time.Now()
			if q.reached(j, at, up.Client, remote) {
				return nil
			}
		}
		select {
		case <-j.ctx.Done():
		case <-time.After(every):
			every = min(every*5/4, time.Second)
		}
	}
}

func (q *Queue) reached(j *job, at worker.UpscaleProgress, c worker.Client, remote string) (done bool) {
	q.mu.Lock()
	if q.jobs[j.id] != j {
		q.mu.Unlock()
		return false
	}
	j.progress = at
	done = at.Done >= at.Total
	if done {
		j.client, j.remote = c, remote
	}
	q.mu.Unlock()
	if done {
		q.end(j, nil)
	}
	return done
}
