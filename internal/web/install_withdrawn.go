package web

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/install"
	"github.com/monbooru/monwire/registry"
	"github.com/monbooru/monwire/worker"
)

// registryKey checks what monloader passes of the registry's signed
// manifest; a string, so a build can name another key.
var registryKey = registry.PublicKey

func signingKey() ed25519.PublicKey {
	key, err := registry.ParseKey(registryKey)
	if err != nil {
		logx.Warnf("registry: the signing key: %v", err)
	}
	return key
}

func (s *Server) turnOffWithdrawn() {
	for _, p := range s.effectivePlugins() {
		if p.Installed && p.Enabled && s.signed.Withdraws("plugins", p.Name) {
			if p.Contract2() {
				if err := s.disablePlugin(p.Name); err != nil {
					logx.Errorf("plugins: persist enabled=false for %s: %v", p.Name, err)
				}
			} else {
				_ = s.setPluginEnabled(p.Name, false)
				s.peers.Halt(p.Name)
			}
			logx.Infof("install: turned off plugin %s, withdrawn by the registry", p.Name)
		}
	}
	withdrawn := func(t config.TaggerInstance) bool { return t.Enabled && s.signed.Withdraws("taggers", t.Name) }
	if !slices.ContainsFunc(s.cfgSnapshot().Tagger.Taggers, withdrawn) {
		return
	}
	var off []string
	if err := s.WithConfig(func(c *config.Config) error {
		off = nil
		for i, t := range c.Tagger.Taggers {
			if withdrawn(t) {
				c.Tagger.Taggers[i].Enabled = false
				off = append(off, t.Name)
			}
		}
		return nil
	}); err != nil {
		logx.Warnf("install: turn off withdrawn taggers: %v", err)
		return
	}
	for _, name := range off {
		logx.Infof("install: turned off tagger %q, withdrawn by the registry", name)
	}
}

const passTimeout = 10 * time.Second

// passManifest sends the kept manifest, without files, to each worker
// online, which drops a received model it withdraws from its catalog; one
// asleep, offline or paused gets it once it answers again.
func (s *Server) passManifest(ctx context.Context) {
	signed, at := s.signed.Kept()
	var wg sync.WaitGroup
	for _, v := range tagger.CurrentPool().Workers() {
		if state := installWorkerState(v); state != install.WorkerOnline {
			logx.Infof("install: the registry's manifest waits for %s, %s", v.Name, state)
			continue
		}
		wg.Go(func() { s.passTo(ctx, v.Name, signed, at) })
	}
	wg.Wait()
}

func (s *Server) passKept(name string) {
	signed, at := s.signed.Kept()
	if !at.IsZero() {
		s.passTo(context.Background(), name, signed, at)
	}
}

func (s *Server) passTo(ctx context.Context, name string, signed registry.Signed, at time.Time) {
	client, ok := tagger.CurrentPool().InstallClient(name)
	if !ok || !s.passing(name, at) {
		return
	}
	data, err := json.Marshal(registry.Bundle{Signed: signed, Files: map[string][]byte{}})
	if err != nil {
		logx.Warnf("install: %v", err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, passTimeout)
	defer cancel()
	var se *worker.StatusError
	switch err := client.PutRegistry(ctx, data); {
	case lacksRoute(err):
		logx.Infof("install: the registry's manifest not passed to %s, which needs monworker v1.1.0", name)
	case err != nil:
		if !errors.As(err, &se) {
			s.passMu.Lock()
			delete(s.passed, name)
			s.passMu.Unlock()
		}
		logx.Warnf("install: the registry's manifest to %s: %v", name, err)
	default:
		logx.Infof("install: the registry's manifest passed to %s", name)
	}
}

func (s *Server) passing(name string, at time.Time) bool {
	s.passMu.Lock()
	defer s.passMu.Unlock()
	if !s.passed[name].Before(at) {
		return false
	}
	if s.passed == nil {
		s.passed = map[string]time.Time{}
	}
	s.passed[name] = at
	return true
}
