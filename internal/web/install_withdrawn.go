package web

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/manifest"
	"github.com/monbooru/monbooru/internal/tagger"
)

var registryKey = manifest.Key

// turnOffWithdrawn turns off each installed plugin and each tagger the kept
// manifest withdraws, as their Disable does.
func (s *Server) turnOffWithdrawn() {
	for _, p := range s.effectivePlugins() {
		if p.Installed && p.Enabled && s.signed.Withdraws("plugins", p.Name) {
			if p.Contract2() {
				if err := s.disablePlugin(p.Name); err != nil {
					logx.Errorf("plugins: persist enabled=false for %s: %v", p.Name, err)
				}
			} else {
				s.setPluginEnabled(p.Name, false)
				s.peers.Halt(p.Name)
			}
			logx.Infof("install: turned off plugin %s, withdrawn by the registry", p.Name)
		}
	}
	withdrawn := func(t config.TaggerInstance) bool { return t.Enabled && s.signed.Withdraws("taggers", t.Name) }
	if !slices.ContainsFunc(s.cfgSnapshot().Tagger.Taggers, withdrawn) {
		return
	}
	if err := s.withConfig(func(c *config.Config) error {
		for i, t := range c.Tagger.Taggers {
			if withdrawn(t) {
				c.Tagger.Taggers[i].Enabled = false
				logx.Infof("install: turned off tagger %q, withdrawn by the registry", t.Name)
			}
		}
		return nil
	}); err != nil {
		logx.Warnf("install: turn off withdrawn taggers: %v", err)
	}
}

const passTimeout = 10 * time.Second

// passManifest sends a newer manifest, without files, to each worker
// online, which drops a received tagger it withdraws from its catalog. A
// worker without the route, or one that does not answer, is left out.
func (s *Server) passManifest(ctx context.Context, signed manifest.Signed) {
	data, err := json.Marshal(manifest.Bundle{Signed: signed, Files: map[string][]byte{}})
	if err != nil {
		logx.Warnf("install: %v", err)
		return
	}
	pool := tagger.CurrentPool()
	var wg sync.WaitGroup
	for _, v := range pool.Workers() {
		client, ok := pool.InstallClient(v.Name)
		if state := installWorkerState(v); state != contract.WorkerOnline || !ok {
			logx.Infof("install: the registry's manifest not passed to %s, %s", v.Name, state)
			continue
		}
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, passTimeout)
			defer cancel()
			switch err := client.PutRegistry(ctx, data); {
			case lacksRegistry(err):
				logx.Infof("install: the registry's manifest not passed to %s, which needs monworker v1.1.0", v.Name)
			case err != nil:
				logx.Warnf("install: the registry's manifest to %s: %v", v.Name, err)
			default:
				logx.Infof("install: the registry's manifest passed to %s", v.Name)
			}
		})
	}
	wg.Wait()
}
