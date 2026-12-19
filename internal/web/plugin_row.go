package web

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// contract2Row is what the row of a contract 2 plugin shows beyond its name
// and address.
type contract2Row struct {
	State, Why string
	Asks       *plugins.Consent
	Warnings   []string
	Command    string
	// Gone is a plugin neither paired nor in the plugins folder any more,
	// whose block Remove alone takes away.
	// Lost is one whose approval went from the config file before that.
	Gone, Lost, Removable bool
	// Live is a process to stop, whatever its folder has become since.
	Live bool
	// NoHello is a process that runs for a while and has yet to say hello.
	NoHello bool
	// Settings is a plugin whose approved manifest has some.
	Settings bool
	// Infer is a plugin approved to run models, Wake one that may start an
	// on-demand worker for it.
	Infer, Wake bool
	Fault       *plugins.Fault
	Tail        []string
	// Events is how far behind it is on each gallery's log it reads.
	Events []string
}

func (c contract2Row) StateClass() string {
	switch c.State {
	case contract.InstallRunning:
		return "status-enabled"
	case contract.InstallStopped:
		return "status-off"
	}
	return "status-warn"
}

func (c contract2Row) StateText() string {
	text := c.State
	if text == contract.InstallAsksMore {
		return "asks for more: " + c.Why
	}
	if c.Why != "" {
		text += ", " + c.Why
	}
	return text
}

// contract2State is the state of a plugin monbooru runs on a token of its
// own, and why when that needs a word.
func (s *Server) contract2State(e plugins.Effective) (state, why string) {
	switch run := s.peers.State(e.Name); {
	case run == contract.InstallStopped:
		if more := e.More(); !more.Empty() {
			return contract.InstallAsksMore, plugins.Names(more)
		}
		return contract.InstallStopped, ""
	case run == contract.InstallRunning && s.peers.Hello(e.Name):
		return contract.InstallRunning, ""
	case run == contract.InstallRunning || run == contract.InstallStarting:
		return contract.InstallStarting, ""
	default:
		return contract.InstallFailing, run
	}
}

// A plugin that loads much before it serves has this long.
var helloLate = 15 * time.Second

func (s *Server) lacksHello(name string) bool {
	return !s.peers.Hello(name) && s.peers.Up(name) >= helloLate
}

func (s *Server) contract2Row(e plugins.Effective) *contract2Row {
	if e.Contract < 2 && e.Folder < 2 {
		return nil
	}
	row := &contract2Row{Removable: s.removable(e), Warnings: e.Launch.Warnings, Gone: e.Dir == "" && !s.pairedWith(e.Name)}
	m, shown := e.Approved()
	row.Lost = row.Gone && !shown
	row.Settings = len(m.Settings) > 0
	row.Infer, row.Wake = slices.Contains(m.Grants, plugin.GrantInfer), e.WakeWorkers
	if f, ok := s.peers.Fault(e.Name); ok {
		row.Fault = &f
	}
	row.Live = s.peers.State(e.Name) != contract.InstallStopped
	if e.Contract2() {
		m, shown = e.Launch.Manifest, true
		row.Command = e.CommandLine()
	}
	if e.Contract2() || row.Live {
		row.State, row.Why = s.contract2State(e)
		row.NoHello = s.lacksHello(e.Name)
		row.Tail = s.peers.Tail(e.Name)
	}
	if len(m.Events) > 0 {
		row.Events = s.eventLag(e.Name, m.Events)
	}
	if shown {
		asks := plugins.ConsentFor(m)
		row.Asks = &asks
	}
	return row
}

func (s *Server) eventLag(name string, types []string) []string {
	cursors := s.peers.EventCursors(name)
	var out []string
	for _, gallery := range slices.Sorted(maps.Keys(cursors)) {
		cx := s.get(gallery)
		if cx == nil {
			continue
		}
		n, err := cx.DB.EventsPast(cursors[gallery], types, plugins.Source(name))
		switch {
		case err != nil:
		case n == 0:
			out = append(out, gallery+" up to date")
		default:
			out = append(out, fmt.Sprintf("%s %d behind", gallery, n))
		}
	}
	return out
}
