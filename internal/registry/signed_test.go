package registry_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/registry"
	"github.com/monbooru/monbooru/internal/shared/manifest"
)

const entry = `{"assets":{"linux_amd64":{"url":"https://x/a.tar.gz","size":3,"sha256":"abc"}}}`

func sign(t *testing.T, priv ed25519.PrivateKey, at time.Time, listed map[string]string, sent ...string) manifest.Bundle {
	t.Helper()
	m := manifest.Manifest{Format: 1, At: at, Files: map[string]string{}}
	b := manifest.Bundle{Files: map[string][]byte{}}
	for p, data := range listed {
		sum := sha256.Sum256([]byte(data))
		m.Files[p] = hex.EncodeToString(sum[:])
	}
	for _, p := range sent {
		b.Files[p] = []byte(listed[p])
	}
	body, _ := json.Marshal(m)
	b.Signed = manifest.Signed{Manifest: body, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body))}
	return b
}

func TestAKeptFileStaysWhileTheNewestManifestListsIt(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	s := registry.OpenSigned(filepath.Join(t.TempDir(), "registry.json"), pub)
	at := time.Now().UTC().Truncate(time.Second)
	both := map[string]string{"plugins/a.json": entry, "plugins/b.json": entry}
	if _, err := s.Accept(sign(t, priv, at, both, "plugins/a.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(sign(t, priv, at, both, "plugins/b.json")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if a, err := s.Plugin(name, "linux_amd64"); err != nil || a.SHA256 != "abc" {
			t.Errorf("%s under the same manifest: %+v, %v", name, a, err)
		}
	}
	if _, err := s.Plugin("a", "windows_amd64"); !errors.Is(err, manifest.ErrNotListed) {
		t.Errorf("another platform: %v", err)
	}
	moved := map[string]string{"plugins/a.json": `{"assets":{}}`, "plugins/b.json": entry}
	if _, err := s.Accept(sign(t, priv, at.Add(time.Hour), moved)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Plugin("a", "linux_amd64"); !errors.Is(err, manifest.ErrNotListed) {
		t.Errorf("a file the newer manifest lists with other bytes is kept: %v", err)
	}
	if _, err := s.Plugin("b", "linux_amd64"); err != nil {
		t.Errorf("a file the newer manifest still lists is dropped: %v", err)
	}
}

func TestAManifestMoreThanAWeekOldIsRefused(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	s := registry.OpenSigned(filepath.Join(t.TempDir(), "registry.json"), pub)
	old := time.Now().Add(-manifest.MaxAge - time.Hour)
	if _, err := s.Accept(sign(t, priv, old, map[string]string{"plugins/a.json": entry}, "plugins/a.json")); !errors.Is(err, manifest.ErrStale) {
		t.Errorf("a manifest past a week: %v", err)
	}
	if _, err := s.Plugin("a", "linux_amd64"); !errors.Is(err, manifest.ErrNotListed) {
		t.Errorf("a refused manifest vouches: %v", err)
	}
}

func TestAKeptManifestThatWentStaleNoLongerVouches(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	file := filepath.Join(t.TempDir(), "registry.json")
	listed := map[string]string{"plugins/a.json": entry, "taggers/t/model.json": "{}"}
	data, _ := json.Marshal(sign(t, priv, time.Now().Add(-manifest.MaxAge-time.Hour), listed, "plugins/a.json", "taggers/t/model.json"))
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	s := registry.OpenSigned(file, pub)
	if _, err := s.Plugin("a", "linux_amd64"); !errors.Is(err, manifest.ErrStale) {
		t.Errorf("a stale manifest's plugin: %v", err)
	}
	if _, err := s.Plugin("b", "linux_amd64"); !errors.Is(err, manifest.ErrNotListed) {
		t.Errorf("a plugin it does not list: %v", err)
	}
	if _, err := s.Tagger("t"); !errors.Is(err, manifest.ErrStale) {
		t.Errorf("a stale manifest's tagger: %v", err)
	}
	if _, err := s.Tagger("u"); !errors.Is(err, manifest.ErrNotListed) {
		t.Errorf("a tagger it does not hold: %v", err)
	}
}
