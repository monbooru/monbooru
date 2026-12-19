package plugins

import (
	"context"
	"errors"
	"net"
	"net/url"
	"time"

	"github.com/monbooru/monbooru/internal/peer"
)

// A Fault is the last call to a plugin that went wrong.
type Fault struct {
	At         time.Time
	Call, Text string
}

// Note keeps why a call failed for the plugin's row. A nil err clears what
// the same call left there.
func (p *Peers) Note(name, call string, err error) {
	var text string
	if err != nil {
		text = p.Mask(name, faultText(err))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case err != nil:
		p.faults[name] = Fault{At: time.Now(), Call: call, Text: text}
	case p.faults[name].Call == call:
		delete(p.faults, name)
	}
}

func (p *Peers) Fault(name string) (Fault, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.faults[name]
	return f, ok
}

func (p *Peers) ForgetFault(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.faults, name)
}

// Refused is a plugin nothing listens for. One that is slow, or that dropped
// the call, may still be up: its /health says.
func Refused(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial" && !op.Timeout()
}

func faultText(err error) string {
	var ue *url.Error
	switch {
	case peer.IsStatusError(err):
		return err.Error()
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ue) && ue.Timeout():
		return "no answer in time"
	case errors.As(err, &ue):
		return "no answer: " + ue.Err.Error()
	}
	return err.Error()
}
