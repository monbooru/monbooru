package plugins

import (
	"errors"
	"slices"
	"sync"
	"time"
)

const (
	MaxNotice      = 200
	noticesAMinute = 5
	// A browser opened the next morning still hears of the night.
	noticeKept  = 24 * time.Hour
	noticesKept = 20
)

// A Notice is a line of a plugin's that each browser shows once. Seq orders
// them, across restarts too: a browser remembers the last one it showed.
type Notice struct {
	Seq          int64
	Plugin, Text string
	Warn         bool
	at           time.Time
}

type noticeList struct {
	mu   sync.Mutex
	list []Notice
	sent map[string][]time.Time
}

var ErrTooManyNotices = errors.New("five notices a minute at most")

func (p *Peers) AddNotice(plugin, text string, warn bool) error {
	return p.notices.add(plugin, text, warn, time.Now())
}

func (l *noticeList) add(plugin, text string, warn bool, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sent == nil {
		l.sent = map[string][]time.Time{}
	}
	recent := slices.DeleteFunc(l.sent[plugin], func(at time.Time) bool { return now.Sub(at) >= time.Minute })
	if len(recent) >= noticesAMinute {
		l.sent[plugin] = recent
		return ErrTooManyNotices
	}
	l.sent[plugin] = append(recent, now)
	seq := now.UnixMicro()
	if n := len(l.list); n > 0 {
		seq = max(seq, l.list[n-1].Seq+1)
	}
	l.list = append(l.list, Notice{Seq: seq, Plugin: plugin, Text: text, Warn: warn, at: now})
	l.list = l.list[max(0, len(l.list)-noticesKept):]
	return nil
}

// Notices are those after the one seen last.
func (p *Peers) Notices(seen int64) []Notice { return p.notices.after(seen, time.Now()) }

func (l *noticeList) after(seen int64, now time.Time) []Notice {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = slices.DeleteFunc(l.list, func(n Notice) bool { return now.Sub(n.at) >= noticeKept })
	var out []Notice
	for _, n := range l.list {
		if n.Seq > seen {
			out = append(out, n)
		}
	}
	return out
}
