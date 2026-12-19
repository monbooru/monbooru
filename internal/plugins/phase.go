package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

const (
	PhaseStart = 10 * time.Second
	// A crash's respawn has this long to say hello again.
	PhaseWake = 30 * time.Second
	phasePoll = 250 * time.Millisecond
)

// Action names a plugin's step in the schedule.
func (d Declared) Action() string { return config.PluginAction(d.Plugin.Name, d.Slot.ID) }

type phaseRequest struct {
	Gallery string `json:"gallery"`
	Phase   string `json:"phase"`
	Run     string `json:"run"`
}

// phase finds the step in the config as it is now, waiting for a plugin that
// is starting: its hello changes the address and the token in there.
func (p *Peers) phase(ctx context.Context, config func() *config.Config, action string, progress func(Task)) (d Declared, base string) {
	giveUp := time.Now().Add(PhaseWake)
	for {
		c := config()
		d = Declared{}
		for _, each := range p.Declared(c, plugin.SlotSchedule) {
			if each.Action() == action {
				d = each
			}
		}
		if d.Why != Starting || time.Now().After(giveUp) {
			return d, p.Base(c, d.Plugin)
		}
		progress(Task{Message: Starting})
		select {
		case <-ctx.Done():
			return d, ""
		case <-time.After(phasePoll):
		}
	}
}

// RunPhase has a plugin do its step of the schedule on one gallery, and
// returns when the task it answered with is over, at the slot's max, when the
// plugin stops, or when ctx ends. The last three ask the plugin to stop.
// progress is told how far the task is.
func (p *Peers) RunPhase(ctx context.Context, config func() *config.Config, action, gallery, run string, progress func(Task)) error {
	d, base := p.phase(ctx, config, action, progress)
	name := d.Plugin.Name
	switch {
	case name == "":
		return errors.New("its plugin is off")
	case d.Why != "":
		return fmt.Errorf("%s is %s", name, d.Why)
	case base == "":
		return fmt.Errorf("%s has no address to call", name)
	}
	progress(Task{})
	process := p.Runs(name)
	deadline := time.Now().Add(d.Slot.Phase())
	type answer struct {
		task int64
		err  error
	}
	answered := make(chan answer, 1)
	// Not on ctx: a pass cancelled before the answer still has a task to stop.
	go func() {
		task, err := startPhase(name, base+d.Slot.Path, d.Plugin.PeerToken, phaseRequest{Gallery: gallery, Phase: d.Slot.ID, Run: run})
		err = p.MaskError(name, err)
		p.Note(name, "schedule "+d.Slot.ID, err)
		answered <- answer{task, err}
	}()
	var id int64
	select {
	case <-ctx.Done():
		go func() { p.CancelTask((<-answered).task) }()
		return ctx.Err()
	case a := <-answered:
		if a.err != nil || a.task == 0 {
			return a.err
		}
		id = a.task
	}
	_, _ = p.EditTask(name, id, func(t *Task) { t.Phase = true })
	ticker := time.NewTicker(phasePoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			p.CancelTask(id)
			return ctx.Err()
		case <-ticker.C:
		}
		// Read first: the task of a plugin that stopped goes with it.
		stopped := p.gone(name, process)
		switch t, held := p.task(name, id); {
		case stopped:
			return fmt.Errorf("%s stopped before it was done", name)
		case !held || t.Over():
			return nil
		case time.Now().After(deadline):
			p.CancelTask(id)
			return fmt.Errorf("timed out after %s", d.Slot.Phase())
		default:
			progress(t)
		}
	}
}

// startPhase gives the task that is the phase's work, 0 when there is none to
// do.
func startPhase(name, target, token string, body phaseRequest) (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), PhaseStart)
	defer cancel()
	resp, err := call(ctx, name, http.MethodPost, target, token, body)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNoContent {
		return 0, nil
	}
	var answer struct {
		Task int64 `json:"task"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&answer); err != nil || answer.Task == 0 {
		return 0, errors.New(name + " answered without a task")
	}
	return answer.Task, nil
}
