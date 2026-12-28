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
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/fsx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/worker"
)

// taggerSetsFresh is how long monloader's answer serves, so a batch of tag
// jobs asks once.
const taggerSetsFresh = 30 * time.Second

type taggerSets struct {
	mu   sync.Mutex
	at   time.Time
	last loader.TaggerRules
	// answered is a monloader that served the call, which ships with its
	// Registry and Share pages.
	answered bool
	// away is a monloader that did not answer the last call: last is the
	// answer before.
	away bool
	// read is the answer kept in the data folder, read once.
	read bool
	// asking is closed once the call out to monloader returns.
	asking chan struct{}
}

// While monloader is paused or does not answer, its last answer serves, kept
// across a restart.
func (s *Server) taggerSetRules(name string) []tagger.SetMapping {
	answer, kept := s.taggerSets(false)
	var out []tagger.SetMapping
	for _, r := range answer.Rules {
		if r.Tagger == name {
			out = append(out, tagger.SetMapping{Set: r.Set, Mapping: worker.Mapping{Source: r.Label, Category: r.Category, Name: r.Name}, Kept: kept})
		}
	}
	return out
}

func (s *Server) taggerRulesOff(name string) map[string]string {
	answer, _ := s.taggerSets(false)
	out := map[string]string{}
	for _, r := range answer.Off {
		if r.Tagger == name {
			out[r.Label] = r.Group
		}
	}
	return out
}

func (s *Server) taggerSetsFile() string { return filepath.Join(s.dataPath(), "tagger-sets.json") }

// kept marks an answer from before monloader went away. While a call is out, a
// caller with an answer in hand and no need of a fresh one takes it rather than
// wait.
func (s *Server) taggerSets(fresh bool) (last loader.TaggerRules, kept bool) {
	if s.ml == nil || !s.PairedWith(monloader.App) {
		return loader.TaggerRules{}, false
	}
	file := s.taggerSetsFile()
	s.tsets.mu.Lock()
	s.readTaggerSets(file)
	if s.ml.Paused() || !s.ml.Usable() {
		defer s.tsets.mu.Unlock()
		return s.tsets.last, len(s.tsets.last.Rules) > 0
	}
	asked := !s.tsets.at.IsZero()
	if !fresh && asked && time.Since(s.tsets.at) < taggerSetsFresh {
		defer s.tsets.mu.Unlock()
		return s.tsets.answer()
	}
	if wait := s.tsets.asking; wait != nil {
		last, kept := s.tsets.answer()
		s.tsets.mu.Unlock()
		if !fresh && asked {
			return last, kept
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
		keepTaggerSets(file, loader.TaggerRules{})
		s.tsets.last, s.tsets.answered, s.tsets.away = loader.TaggerRules{}, false, false
	case err != nil:
		logx.Debugf("monloader tagger rules: %v", err)
		s.tsets.away = true
	default:
		if !slices.Equal(answer.Rules, s.tsets.last.Rules) || !slices.Equal(answer.Off, s.tsets.last.Off) {
			keepTaggerSets(file, answer)
		}
		s.tsets.last, s.tsets.answered, s.tsets.away = answer, true, false
	}
	s.tsets.at = time.Now()
	return s.tsets.answer()
}

// Caller holds t.mu.
func (t *taggerSets) answer() (loader.TaggerRules, bool) {
	return t.last, t.away && len(t.last.Rules) > 0
}

// Caller holds s.tsets.mu.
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
	var kept loader.TaggerRules
	if err := json.Unmarshal(data, &kept); err != nil {
		logx.Warnf("monloader tagger rules: %s: %v", file, err)
		return
	}
	s.tsets.last = kept
}

func keepTaggerSets(file string, answer loader.TaggerRules) {
	var err error
	if len(answer.Rules)+len(answer.Off) == 0 {
		if err = os.Remove(file); os.IsNotExist(err) {
			err = nil
		}
	} else {
		var data []byte
		if data, err = json.Marshal(answer); err == nil {
			err = fsx.WriteFile(file, data)
		}
	}
	if err != nil {
		logx.Warnf("monloader tagger rules: keep the answer: %v", err)
	}
}

func (s *Server) forgetTaggerSets() {
	file := s.taggerSetsFile()
	s.tsets.mu.Lock()
	defer s.tsets.mu.Unlock()
	s.tsets.last, s.tsets.at, s.tsets.answered, s.tsets.away, s.tsets.read = loader.TaggerRules{}, time.Time{}, false, false, true
	keepTaggerSets(file, loader.TaggerRules{})
}

// taggerSetsAnswered is whether the paired monloader served its sets'
// tagger rules the last time it was asked; a call that failed keeps the
// answer before it.
func (s *Server) taggerSetsAnswered() bool {
	s.taggerSets(false)
	s.tsets.mu.Lock()
	defer s.tsets.mu.Unlock()
	return s.tsets.answered
}
