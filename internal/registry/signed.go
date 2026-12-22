package registry

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/fsx"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/manifest"
	"github.com/monbooru/monbooru/internal/shared/worker"
)

// Signed keeps the newest manifest monloader passed and the registry files
// that came with it, in memory and in one file, so a manifest older than
// one taken is refused after a restart too.
type Signed struct {
	file string
	key  ed25519.PublicKey
	mu   sync.Mutex
	kept manifest.Bundle
	m    manifest.Manifest
}

// OpenSigned reads what file keeps, checked with key: a file the manifest
// does not list with its bytes is dropped.
func OpenSigned(file string, key ed25519.PublicKey) *Signed {
	s := &Signed{file: file, key: key}
	if file == "" {
		return s
	}
	data, err := os.ReadFile(file)
	if err != nil {
		if !os.IsNotExist(err) {
			logx.Warnf("registry: %v", err)
		}
		return s
	}
	var b manifest.Bundle
	if err := json.Unmarshal(data, &b); err != nil {
		logx.Warnf("registry: %s: %v", file, err)
		return s
	}
	m, err := manifest.Verify(key, b.Signed)
	if err != nil {
		logx.Warnf("registry: %s: %v", file, err)
		return s
	}
	s.kept, s.m = manifest.Bundle{Signed: b.Signed, Files: listed(m, b.Files)}, m
	return s
}

func listed(m manifest.Manifest, files map[string][]byte) map[string][]byte {
	out := map[string][]byte{}
	for p, data := range files {
		if m.Check(p, data) == nil {
			out[p] = data
		}
	}
	return out
}

// Accept takes a bundle once its signature and files check, it is at most
// manifest.MaxAge old and it is not older than the newest manifest taken;
// newer when it is newer than that one. The files kept before stay while
// the new manifest lists them with their bytes.
func (s *Signed) Accept(b manifest.Bundle) (newer bool, err error) {
	m, err := b.Verify(s.key)
	if err != nil {
		return false, err
	}
	if err := m.Fresh(time.Now()); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := m.NotOlder(s.m.At); err != nil {
		return false, err
	}
	files := listed(m, s.kept.Files)
	for p, data := range b.Files {
		files[p] = data
	}
	kept := manifest.Bundle{Signed: b.Signed, Files: files}
	if s.file != "" {
		data, err := json.Marshal(kept)
		if err == nil {
			err = fsx.WriteFile(s.file, data)
		}
		if err != nil {
			return false, fmt.Errorf("keep the registry's manifest: %w", err)
		}
	}
	newer = m.At.After(s.m.At)
	s.kept, s.m = kept, m
	return newer, nil
}

// Kept is the kept manifest and when the registry signed it, zero when
// none is kept.
func (s *Signed) Kept() (manifest.Signed, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kept.Signed, s.m.At
}

// Withdraws reports whether the kept manifest withdraws kind/name.
func (s *Signed) Withdraws(kind, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.IsWithdrawn(kind, name)
}

// Plugin is the asset of plugin name for platform, as the kept
// plugins/<name>.json lists it while the kept manifest is fresh.
func (s *Signed) Plugin(name, platform string) (contract.PluginAsset, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m.IsWithdrawn("plugins", name) {
		return contract.PluginAsset{}, fmt.Errorf("%s: %w", name, manifest.ErrWithdrawn)
	}
	a, ok := pluginAsset(s.kept.Files["plugins/"+name+".json"], platform)
	if !ok {
		return contract.PluginAsset{}, fmt.Errorf("plugins/%s.json for %s: %w", name, platform, manifest.ErrNotListed)
	}
	if err := s.m.Fresh(time.Now()); err != nil {
		return contract.PluginAsset{}, err
	}
	return a, nil
}

// Model is the kept manifest with the registry files a worker runs the model
// name with, while the kept manifest is fresh: a tagger's folder, or the files
// of the plugins that declare it and are not withdrawn.
func (s *Signed) Model(name string) (manifest.Bundle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files := s.model(name)
	if len(files) == 0 {
		return manifest.Bundle{}, fmt.Errorf("a model named %s: %w", name, manifest.ErrNotListed)
	}
	if err := s.m.Fresh(time.Now()); err != nil {
		return manifest.Bundle{}, err
	}
	return manifest.Bundle{Signed: s.kept.Signed, Files: files}, nil
}

// Caller holds s.mu.
func (s *Signed) model(name string) map[string][]byte {
	files := map[string][]byte{}
	dir := "taggers/" + name + "/"
	if _, ok := s.kept.Files[dir+"model.json"]; ok {
		for p, data := range s.kept.Files {
			if strings.HasPrefix(p, dir) {
				files[p] = data
			}
		}
		return files
	}
	for p, data := range s.kept.Files {
		rest, ok := strings.CutPrefix(p, "plugins/")
		if !ok || s.m.IsWithdrawn("plugins", strings.TrimSuffix(rest, ".json")) {
			continue
		}
		models, err := worker.PluginModels(data)
		if err == nil && slices.ContainsFunc(models, func(m worker.PluginModel) bool { return m.Name == name }) {
			files[p] = data
		}
	}
	return files
}

// pluginAsset reads a registry plugins/<name>.json for one platform's asset.
func pluginAsset(data []byte, platform string) (contract.PluginAsset, bool) {
	var p struct {
		Assets map[string]contract.PluginAsset `json:"assets"`
	}
	if json.Unmarshal(data, &p) != nil {
		return contract.PluginAsset{}, false
	}
	a, ok := p.Assets[platform]
	return a, ok && a.SHA256 != "" && a.Size > 0
}
