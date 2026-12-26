package web

import (
	"context"
	"time"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/logx"
)

const (
	eventsKept      = 7 * 24 * time.Hour
	eventsTrimEvery = 6 * time.Hour
)

func (s *Library[C]) wantedEvents() []string {
	c := s.conf()
	if clientReads(*c.EventsRead, time.Now()) {
		return plugins.Host().Events
	}
	return plugins.Heard(c.Plugins)
}

// The day kept has no hour: 8 days leave a full week after any read of it.
func clientReads(day string, now time.Time) bool {
	read, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	return err == nil && now.Before(read.AddDate(0, 0, 8))
}

// The caller holds no gallery lock.
func (s *Library[C]) ClientReadsEvents() {
	today := time.Now().Format(time.DateOnly)
	if *s.conf().EventsRead == today {
		return
	}
	if err := s.WriteConfig(func(c *C) error {
		*s.O.Sections(c).EventsRead = today
		return nil
	}, true); err != nil {
		logx.Warnf("events: the day of a client's read is kept for this run only: %v", err)
	}
	s.SyncEventTypes()
}

// The caller holds no gallery lock.
func (s *Library[C]) SyncEventTypes() {
	s.eventsMu.Lock()
	defer s.eventsMu.Unlock()
	s.Set.SetEventTypes(s.wantedEvents())
}

func (s *Library[C]) TrimEvents(ctx context.Context) {
	for _, cx := range s.AllContexts() {
		n, err := cx.DB.TrimEvents(ctx, time.Now().Add(-eventsKept))
		if err != nil {
			logx.Warnf("events %q: trim: %v", cx.Name, err)
		} else if n > 0 {
			logx.Debugf("events %q: dropped %d past their week", cx.Name, n)
		}
	}
}

func (s *Library[C]) RunEventTrim() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticker := time.NewTicker(eventsTrimEvery)
	defer ticker.Stop()
	s.TrimEvents(ctx)
	for {
		select {
		case <-ticker.C:
		case <-s.Done():
			return
		}
		s.TrimEvents(ctx)
		s.SyncEventTypes()
	}
}
