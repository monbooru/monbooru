package web

import (
	"context"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

const (
	eventsKept      = 7 * 24 * time.Hour
	eventsTrimEvery = 6 * time.Hour
)

// wantedEvents are the event types someone reads: every one while a client
// that is no plugin reads the log, else what the plugins that are on were
// approved to hear.
func (s *Server) wantedEvents() []string {
	if clientReads(s.cfgSnapshot().API.EventsRead, time.Now()) {
		return plugin.Events
	}
	return plugins.Heard(s.cfgSnapshot())
}

// clientReads is a week after the day of the last read at the latest.
func clientReads(day string, now time.Time) bool {
	read, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	return err == nil && now.Before(read.AddDate(0, 0, 8))
}

// clientReadsEvents keeps the day a client read the log, at most once a
// day, and logs every type from then on. The caller holds no gallery lock.
func (s *Server) clientReadsEvents() {
	today := time.Now().Format(time.DateOnly)
	if s.cfgSnapshot().API.EventsRead == today {
		return
	}
	if err := s.writeConfig(func(c *config.Config) error {
		c.API.EventsRead = today
		return nil
	}, true); err != nil {
		logx.Warnf("events: the day of a client's read is kept for this run only: %v", err)
	}
	s.syncEventTypes()
}

// syncEventTypes follows a change of wantedEvents. The caller holds no
// gallery lock.
func (s *Server) syncEventTypes() {
	s.eventsMu.Lock()
	defer s.eventsMu.Unlock()
	s.set.SetEventTypes(s.wantedEvents())
}

func (s *Server) trimEvents(ctx context.Context) {
	for _, cx := range s.allContexts() {
		n, err := cx.DB.TrimEvents(ctx, time.Now().Add(-eventsKept))
		if err != nil {
			logx.Warnf("events %q: trim: %v", cx.Name, err)
		} else if n > 0 {
			logx.Debugf("events %q: dropped %d past their week", cx.Name, n)
		}
	}
}

func (s *Server) runEventTrim() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticker := time.NewTicker(eventsTrimEvery)
	defer ticker.Stop()
	for {
		s.trimEvents(ctx)
		// A client that stopped reading stops the log of every type.
		s.syncEventTypes()
		select {
		case <-ticker.C:
		case <-s.done:
			return
		}
	}
}
