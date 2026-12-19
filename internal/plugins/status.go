package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

const (
	StatusInterval = 30 * time.Second
	StatusTimeout  = 2 * time.Second
	maxStatus      = 40
)

const (
	LevelOK   = "ok"
	LevelWarn = "warn"
	LevelOff  = "off"
)

type Status struct {
	Plugin, Level, Text string
}

type statusKey struct{ plugin, slot string }

// Statuses are what the plugins last said for the footer. One that has not
// been asked yet is left out.
func (p *Peers) Statuses(c *config.Config) []Status {
	var out []Status
	for _, d := range p.Declared(c, plugin.SlotStatus) {
		if d.Why != "" {
			out = append(out, Status{Plugin: d.Plugin.Name, Level: LevelOff, Text: d.Why})
			continue
		}
		p.mu.Lock()
		s, ok := p.statuses[statusKey{d.Plugin.Name, d.Slot.ID}]
		p.mu.Unlock()
		if ok {
			out = append(out, s)
		}
	}
	return out
}

// AskStatuses asks each plugin with a status, or name's alone, once: every
// footer reads the answer.
func (p *Peers) AskStatuses(ctx context.Context, c *config.Config, name string) {
	var wg sync.WaitGroup
	for _, d := range p.Declared(c, plugin.SlotStatus) {
		base := p.Base(c, d.Plugin)
		if d.Why != "" || base == "" || name != "" && d.Plugin.Name != name {
			continue
		}
		wg.Go(func() {
			s, err := callStatus(ctx, d.Plugin.Name, base+d.Slot.Path, d.Plugin.PeerToken)
			err = p.MaskError(d.Plugin.Name, err)
			if err != nil {
				logx.Debugf("plugin %s: status: %v", d.Plugin.Name, err)
				s = Status{Plugin: d.Plugin.Name, Level: LevelOff, Text: "no answer"}
			}
			p.Note(d.Plugin.Name, "status "+d.Slot.ID, err)
			p.mu.Lock()
			p.statuses[statusKey{d.Plugin.Name, d.Slot.ID}] = s
			p.mu.Unlock()
		})
	}
	wg.Wait()
}

func callStatus(ctx context.Context, name, target, token string) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, StatusTimeout)
	defer cancel()
	resp, err := call(ctx, name, http.MethodGet, target, token, nil)
	if err != nil {
		return Status{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	var wire struct {
		Level string `json:"level"`
		Text  words  `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&wire); err != nil {
		return Status{}, errors.New("the answer is not a status")
	}
	if !slices.Contains([]string{LevelOK, LevelWarn, LevelOff}, wire.Level) {
		return Status{}, errors.New("level is none of ok, warn and off")
	}
	return Status{Plugin: name, Level: wire.Level, Text: strings.TrimSpace(wire.Text.cut(maxStatus))}, nil
}
