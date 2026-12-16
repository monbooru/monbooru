package web

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger"
)

// taggerSetsFresh is how long monloader's answer serves, so a batch of tag
// jobs asks once.
const taggerSetsFresh = 30 * time.Second

type taggerSets struct {
	mu    sync.Mutex
	at    time.Time
	rules []contract.TaggerRule
	// answered is a monloader that served the call, which ships with its
	// Registry and Share pages.
	answered bool
	// asking is closed once the call out to monloader returns.
	asking chan struct{}
}

// taggerSetRules are the paired monloader's rule sets' rules for a tagger;
// none while it is unpaired, paused, unreachable or older than v1.16.0. A
// call that fails keeps the last answer.
func (s *Server) taggerSetRules(name string) []tagger.SetMapping {
	var out []tagger.SetMapping
	for _, r := range s.taggerSetsAll() {
		if r.Tagger == name {
			out = append(out, tagger.SetMapping{Set: r.Set, Mapping: worker.Mapping{Source: r.Label, Category: r.Category, Name: r.Name}})
		}
	}
	return out
}

func (s *Server) taggerSetsAll() []contract.TaggerRule { return s.taggerSets(false) }

// taggerSets asks monloader again when fresh is set, and its answer serves
// the next tag jobs too. While a call is out, a caller with an answer in hand
// and no need of a fresh one takes it rather than wait.
func (s *Server) taggerSets(fresh bool) []contract.TaggerRule {
	if s.ml == nil || !s.pairedWith(monloader.App) || s.ml.Paused() || !s.ml.Usable() {
		return nil
	}
	s.tsets.mu.Lock()
	asked := !s.tsets.at.IsZero()
	if !fresh && asked && time.Since(s.tsets.at) < taggerSetsFresh {
		defer s.tsets.mu.Unlock()
		return s.tsets.rules
	}
	if wait := s.tsets.asking; wait != nil {
		rules := s.tsets.rules
		s.tsets.mu.Unlock()
		if !fresh && asked {
			return rules
		}
		<-wait
		s.tsets.mu.Lock()
		defer s.tsets.mu.Unlock()
		return s.tsets.rules
	}
	done := make(chan struct{})
	s.tsets.asking = done
	s.tsets.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rules, err := s.ml.TaggerRules(ctx)
	s.tsets.mu.Lock()
	defer s.tsets.mu.Unlock()
	defer close(done)
	s.tsets.asking = nil
	switch {
	case errors.Is(err, monloader.ErrNoRules):
		s.tsets.rules, s.tsets.answered = nil, false
	case err != nil:
		logx.Debugf("monloader tagger rules: %v", err)
	default:
		s.tsets.rules, s.tsets.answered = rules, true
	}
	s.tsets.at = time.Now()
	return s.tsets.rules
}

// taggerSetsAnswered is whether the paired monloader served its sets'
// tagger rules the last time it was asked; a call that failed keeps the
// answer before it.
func (s *Server) taggerSetsAnswered() bool {
	s.taggerSetsAll()
	s.tsets.mu.Lock()
	defer s.tsets.mu.Unlock()
	return s.tsets.answered
}
