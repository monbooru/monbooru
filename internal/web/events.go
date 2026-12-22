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

func (s *Server) wantedEvents() []string {
	if clientReads(s.cfgSnapshot().API.EventsRead, time.Now()) {
		return plugin.Events
	}
	return plugins.Heard(s.cfgSnapshot())
}

// The day kept has no hour: 8 days leave a full week after any read of it.
func clientReads(day string, now time.Time) bool {
	read, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	return err == nil && now.Before(read.AddDate(0, 0, 8))
}

// The caller holds no gallery lock.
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

// The caller holds no gallery lock.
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
	s.trimEvents(ctx)
	for {
		select {
		case <-ticker.C:
		case <-s.done:
			return
		}
		s.trimEvents(ctx)
		s.syncEventTypes()
	}
}
