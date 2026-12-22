package web

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/fsx"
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
	// away is a monloader that did not answer the last call: rules are the
	// answer before.
	away bool
	// read is the answer kept in the data folder, read once.
	read bool
	// asking is closed once the call out to monloader returns.
	asking chan struct{}
}

// taggerSetRules are the paired monloader's rule sets' rules for a tagger;
// none while it is unpaired or older than v2.0.0. While it is paused or
// does not answer, its last answer serves, kept across a restart.
func (s *Server) taggerSetRules(name string) []tagger.SetMapping {
	rules, kept := s.taggerSets(false)
	var out []tagger.SetMapping
	for _, r := range rules {
		if r.Tagger == name {
			out = append(out, tagger.SetMapping{Set: r.Set, Mapping: worker.Mapping{Source: r.Label, Category: r.Category, Name: r.Name}, Kept: kept})
		}
	}
	return out
}

func (s *Server) taggerSetsAll() []contract.TaggerRule {
	rules, _ := s.taggerSets(false)
	return rules
}

func (s *Server) taggerSetsFile() string { return filepath.Join(s.dataPath(), "tagger-sets.json") }

// taggerSets asks monloader again when fresh is set, and its answer serves
// the next tag jobs too; kept is an answer from before monloader went away.
// While a call is out, a caller with an answer in hand and no need of a fresh
// one takes it rather than wait.
func (s *Server) taggerSets(fresh bool) (rules []contract.TaggerRule, kept bool) {
	if s.ml == nil || !s.pairedWith(monloader.App) {
		return nil, false
	}
	file := s.taggerSetsFile()
	s.tsets.mu.Lock()
	s.readTaggerSets(file)
	if s.ml.Paused() || !s.ml.Usable() {
		defer s.tsets.mu.Unlock()
		return s.tsets.rules, len(s.tsets.rules) > 0
	}
	asked := !s.tsets.at.IsZero()
	if !fresh && asked && time.Since(s.tsets.at) < taggerSetsFresh {
		defer s.tsets.mu.Unlock()
		return s.tsets.answer()
	}
	if wait := s.tsets.asking; wait != nil {
		rules, kept := s.tsets.answer()
		s.tsets.mu.Unlock()
		if !fresh && asked {
			return rules, kept
		}
		<-wait
		s.tsets.mu.Lock()
		defer s.tsets.mu.Unlock()
		return s.tsets.answer()
	}
	done := make(chan struct{})
	s.tsets.asking = done
	s.tsets.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	answer, err := s.ml.TaggerRules(ctx)
	s.tsets.mu.Lock()
	defer s.tsets.mu.Unlock()
	defer close(done)
	s.tsets.asking = nil
	switch {
	case errors.Is(err, monloader.ErrNoRules):
		keepTaggerSets(file, nil)
		s.tsets.rules, s.tsets.answered, s.tsets.away = nil, false, false
	case err != nil:
		logx.Debugf("monloader tagger rules: %v", err)
		s.tsets.away = true
	default:
		if !slices.Equal(answer, s.tsets.rules) {
			keepTaggerSets(file, answer)
		}
		s.tsets.rules, s.tsets.answered, s.tsets.away = answer, true, false
	}
	s.tsets.at = time.Now()
	return s.tsets.answer()
}

// Caller holds t.mu.
func (t *taggerSets) answer() ([]contract.TaggerRule, bool) {
	return t.rules, t.away && len(t.rules) > 0
}

// readTaggerSets takes the answer kept in file, once. Caller holds
// s.tsets.mu.
func (s *Server) readTaggerSets(file string) {
	if s.tsets.read {
		return
	}
	s.tsets.read = true
	data, err := os.ReadFile(file)
	if err != nil {
		if !os.IsNotExist(err) {
			logx.Warnf("monloader tagger rules: %v", err)
		}
		return
	}
	var kept contract.TaggerRules
	if err := json.Unmarshal(data, &kept); err != nil {
		logx.Warnf("monloader tagger rules: %s: %v", file, err)
		return
	}
	s.tsets.rules = kept.Rules
}

// keepTaggerSets writes monloader's answer to file; none removes it.
func keepTaggerSets(file string, rules []contract.TaggerRule) {
	var err error
	if len(rules) == 0 {
		if err = os.Remove(file); os.IsNotExist(err) {
			err = nil
		}
	} else {
		var data []byte
		if data, err = json.Marshal(contract.TaggerRules{Rules: rules}); err == nil {
			err = fsx.WriteFile(file, data)
		}
	}
	if err != nil {
		logx.Warnf("monloader tagger rules: keep the answer: %v", err)
	}
}

// forgetTaggerSets drops the kept answer, in memory and on disk, when
// monloader's pairing ends or a re-pair replaces it.
func (s *Server) forgetTaggerSets() {
	file := s.taggerSetsFile()
	s.tsets.mu.Lock()
	defer s.tsets.mu.Unlock()
	s.tsets.rules, s.tsets.at, s.tsets.answered, s.tsets.away, s.tsets.read = nil, time.Time{}, false, false, true
	keepTaggerSets(file, nil)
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
