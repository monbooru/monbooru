package web

import (
	"context"
	"net/http"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
	"github.com/monbooru/monbooru/internal/shared/session"
)

const (
	eventsKept      = 7 * 24 * time.Hour
	eventsTrimEvery = 6 * time.Hour
)

// wantedEvents are the event types someone reads: every one for the API's
// clients, else what the plugins that are on were approved to hear.
func (s *Server) wantedEvents() []string {
	if s.cfgSnapshot().API.KeepEvents {
		return plugin.Events
	}
	return plugins.Heard(s.cfgSnapshot())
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
		select {
		case <-ticker.C:
		case <-s.done:
			return
		}
	}
}

func (s *Server) keepEventsPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	keep := r.FormValue("keep_events") == "1"
	if err := s.withConfig(func(c *config.Config) error {
		c.API.KeepEvents = keep
		return nil
	}); err != nil {
		writeFlashOOB(w, "flash-plugins", "err", "Could not save: "+err.Error())
	} else {
		logx.Infof("settings: events for API clients %s from %s", map[bool]string{true: "kept", false: "no longer kept"}[keep], session.ClientIP(r))
		s.syncEventTypes()
	}
	s.renderTemplate(w, "partials/keep_events.html", s.cfgSnapshot().API.KeepEvents)
}
