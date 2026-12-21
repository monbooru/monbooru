package web

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/plugin"
	"github.com/monbooru/monbooru/internal/tagger"
)

// contract2Row is what the row of a contract 2 plugin shows beyond its name
// and address.
type contract2Row struct {
	State, Why string
	Asks       *plugins.Consent
	// Description and Summary are the manifest's own line and what the
	// folded lines say in a few words.
	Description string
	Summary     []string
	Warnings    []string
	Command     string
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
	// Infer is a plugin approved to run models, on any worker but one on
	// demand while AnyWorker, else on the Workers ticked.
	Infer, AnyWorker, OnDemand bool
	Workers                    []scheduleChoice
	// Unheld are the models it was approved to run that none of its workers
	// holds, and Registry where to get them.
	Unheld   []unheldModel
	Registry string
	Fault    *plugins.Fault
	Tail     []string
	// Events is how far behind it is on each gallery's log it reads, shown
	// while Behind. Late are the galleries where it has left an event unread
	// for over eventsLate.
	Events []string
	Behind bool
	Late   []string
}

// unheldModel is a model none of a plugin's workers holds, Elsewhere naming
// the workers it does not use that hold it.
type unheldModel struct {
	Name, Elsewhere string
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

// Leftover is a plugin removed elsewhere, whose tags, data and settings
// wait for Remove.
func (c contract2Row) Leftover() bool { return c.Gone && !c.Lost }

func (c contract2Row) StateWord() string {
	if c.State == contract.InstallAsksMore {
		return contract.InstallStopped
	}
	return c.State
}

func (c contract2Row) StateNote() string {
	if c.State == contract.InstallAsksMore {
		return "asks for more: " + c.Why
	}
	return c.Why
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
	row.Infer = slices.Contains(m.Grants, plugin.GrantInfer)
	if row.Infer && !row.Gone {
		views := tagger.CurrentPool().Workers()
		row.AnyWorker, row.Workers = len(e.Workers) == 0, workerChoices(views, e.Workers)
		row.OnDemand = slices.ContainsFunc(views, func(w tagger.WorkerView) bool { return w.OnDemand })
		for _, model := range m.Models {
			if !tagger.CurrentPool().HoldsUpscaler(model, e.Workers) {
				row.Unheld = append(row.Unheld, unheldModel{Name: model, Elsewhere: strings.Join(tagger.CurrentPool().UpscalerHolders(model), ", ")})
			}
		}
		if len(row.Unheld) > 0 {
			row.Registry = s.monloaderRegistry()
		}
	}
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
		row.Events, row.Behind, row.Late = s.eventLag(e.Name, m.Events)
	}
	if shown {
		asks := plugins.ConsentFor(m)
		row.Asks = &asks
		row.Description = m.Description
		row.Summary = consentSummary(plugins.AsksOf(m).Grants, asks)
	}
	return row
}

func consentSummary(grants []string, c plugins.Consent) []string {
	var out []string
	if may := libraryWords(grants); may != "" {
		out = append(out, may)
	}
	if len(c.Runs) > 0 {
		out = append(out, "runs "+strings.Join(c.Runs, ", "))
	}
	if n := len(c.Hears); n > 0 {
		out = append(out, fmt.Sprintf("reacts to %d %s", n, models.Plural(n, "event", "events")))
	}
	if n := len(c.Shows); n > 0 {
		out = append(out, showsIn(n))
	}
	return out
}

func showsIn(n int) string {
	return fmt.Sprintf("shows in %d %s", n, models.Plural(n, "place", "places"))
}

// libraryWords say in a few words what grants or scopes let a peer do to
// the library.
func libraryWords(grants []string) string {
	var verbs []string
	for _, g := range []struct{ grant, verb string }{{config.ScopeRead, "read"}, {config.ScopeWrite, "edit"}, {config.ScopeDelete, "delete"}} {
		if slices.Contains(grants, g.grant) {
			verbs = append(verbs, g.verb)
		}
	}
	object := " the library"
	if slices.Contains(grants, config.ScopeDelete) {
		object = " from the library"
	}
	switch n := len(verbs); n {
	case 0:
		return ""
	case 1:
		return "may " + verbs[0] + object
	default:
		return "may " + strings.Join(verbs[:n-1], ", ") + " and " + verbs[n-1] + object
	}
}

// A plugin that reads with a wait has an event within a second.
var eventsLate = time.Minute

func (s *Server) eventLag(name string, types []string) (lag []string, behind bool, late []string) {
	cursors := s.peers.EventCursors(name)
	for _, gallery := range slices.Sorted(maps.Keys(cursors)) {
		cx := s.get(gallery)
		if cx == nil {
			continue
		}
		n, oldest, err := cx.DB.EventsPast(cursors[gallery], types, plugins.Source(name))
		switch {
		case err != nil:
		case n == 0:
			lag = append(lag, gallery+" up to date")
		default:
			lag = append(lag, fmt.Sprintf("%s %d behind", gallery, n))
			behind = true
			if time.Since(oldest) > eventsLate {
				late = append(late, fmt.Sprintf("%s %d", gallery, n))
			}
		}
	}
	return lag, behind, late
}
