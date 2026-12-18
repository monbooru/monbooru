package plugins

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/monbooru/monbooru/internal/peer"
)

const (
	MaxTasks       = 4
	MaxTaskLabel   = 40
	MaxTaskMessage = 120
)

// A Task is a plugin's long work, shown beside the job. It never takes the
// job's lane.
type Task struct {
	ID      int64
	Plugin  string
	Label   string
	Message string
	Done    int
	Total   int
	// Cancel was asked for: the plugin reads it on its next update.
	Cancel bool
	// Phase is the work of a step of the schedule, which the job shows.
	Phase bool
	// run is the process that started it, 0 for one monbooru does not run.
	run int
}

// Over is a task whose count is full: its plugin may still say a last word.
func (t Task) Over() bool { return t.Total > 0 && t.Done >= t.Total }

type taskList struct {
	mu   sync.Mutex
	last int64
	list []*Task
}

var ErrTooManyTasks = fmt.Errorf("%d tasks at most", MaxTasks)

func (p *Peers) AddTask(plugin, label string, total int) (Task, error) {
	run := p.Runs(plugin)
	p.sweepTasks()
	p.tasks.mu.Lock()
	defer p.tasks.mu.Unlock()
	held := 0
	for _, t := range p.tasks.list {
		if t.Plugin == plugin {
			held++
		}
	}
	if held >= MaxTasks {
		return Task{}, ErrTooManyTasks
	}
	p.tasks.last++
	t := &Task{ID: p.tasks.last, Plugin: plugin, Label: label, Total: total, run: run}
	p.tasks.list = append(p.tasks.list, t)
	return *t, nil
}

var ErrNoTask = errors.New("no such task")

// EditTask changes a task of the plugin's own.
func (p *Peers) EditTask(plugin string, id int64, edit func(*Task)) (Task, error) {
	p.sweepTasks()
	p.tasks.mu.Lock()
	defer p.tasks.mu.Unlock()
	for _, t := range p.tasks.list {
		if t.ID == id && t.Plugin == plugin {
			edit(t)
			return *t, nil
		}
	}
	return Task{}, ErrNoTask
}

func (p *Peers) EndTask(plugin string, id int64) error {
	if n := p.endTasks(func(t *Task) bool { return t.ID == id && t.Plugin == plugin }); n == 0 {
		return ErrNoTask
	}
	return nil
}

func (p *Peers) CancelTask(id int64) {
	p.tasks.mu.Lock()
	defer p.tasks.mu.Unlock()
	for _, t := range p.tasks.list {
		if t.ID == id {
			t.Cancel = true
		}
	}
}

// Tasks are those of the plugins that still run, the oldest first.
func (p *Peers) Tasks() []Task {
	p.sweepTasks()
	p.tasks.mu.Lock()
	defer p.tasks.mu.Unlock()
	out := make([]Task, len(p.tasks.list))
	for i, t := range p.tasks.list {
		out[i] = *t
	}
	return out
}

// sweepTasks ends the tasks of a process that is gone, and of a plugin that
// no longer answers.
func (p *Peers) sweepTasks() {
	p.endTasks(func(t *Task) bool { return p.gone(t.Plugin, t.run) })
}

// gone tells the end of a plugin's process, by its run; a plugin monbooru does
// not run has none, and goes when it is down.
func (p *Peers) gone(name string, run int) bool {
	if run == 0 {
		return p.ProbeSeed(name).Conn == peer.ConnDown
	}
	return p.PID(name) == 0 || p.Runs(name) != run
}

func (p *Peers) task(plugin string, id int64) (Task, bool) {
	p.tasks.mu.Lock()
	defer p.tasks.mu.Unlock()
	for _, t := range p.tasks.list {
		if t.ID == id && t.Plugin == plugin {
			return *t, true
		}
	}
	return Task{}, false
}

func (p *Peers) endTasks(match func(*Task) bool) int {
	p.tasks.mu.Lock()
	defer p.tasks.mu.Unlock()
	n := len(p.tasks.list)
	p.tasks.list = slices.DeleteFunc(p.tasks.list, match)
	return n - len(p.tasks.list)
}
