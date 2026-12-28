package registry_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/registry"
	wireregistry "github.com/monbooru/monwire/registry"
)

const entry = `{"assets":{"linux_amd64":{"url":"https://x/a.tar.gz","size":3,"sha256":"abc"}}}`

func sign(t *testing.T, priv ed25519.PrivateKey, at time.Time, listed map[string]string, sent ...string) wireregistry.Bundle {
	t.Helper()
	return signWithdrawing(t, priv, at, listed, nil, sent...)
}

func signWithdrawing(t *testing.T, priv ed25519.PrivateKey, at time.Time, listed map[string]string, gone []wireregistry.Withdrawn, sent ...string) wireregistry.Bundle {
	t.Helper()
	m := wireregistry.Manifest{Format: 1, At: at, Files: map[string]string{}, Withdrawn: gone}
	b := wireregistry.Bundle{Files: map[string][]byte{}}
	for p, data := range listed {
		sum := sha256.Sum256([]byte(data))
		m.Files[p] = hex.EncodeToString(sum[:])
	}
	for _, p := range sent {
		b.Files[p] = []byte(listed[p])
	}
	body, _ := json.Marshal(m)
	b.Signed = wireregistry.Signed{Manifest: body, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body))}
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
	if _, err := s.Plugin("a", "windows_amd64"); !errors.Is(err, wireregistry.ErrNotListed) {
		t.Errorf("another platform: %v", err)
	}
	moved := map[string]string{"plugins/a.json": `{"assets":{}}`, "plugins/b.json": entry}
	if _, err := s.Accept(sign(t, priv, at.Add(time.Hour), moved)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Plugin("a", "linux_amd64"); !errors.Is(err, wireregistry.ErrNotListed) {
		t.Errorf("a file the newer manifest lists with other bytes is kept: %v", err)
	}
	if _, err := s.Plugin("b", "linux_amd64"); err != nil {
		t.Errorf("a file the newer manifest still lists is dropped: %v", err)
	}
}

func TestAnUpscalersFilesAreThoseOfThePluginsThatDeclareIt(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	file := filepath.Join(t.TempDir(), "registry.json")
	s := registry.OpenSigned(file, pub)
	at := time.Now().UTC().Truncate(time.Second)
	const declares = `{"models":[{"name":"x4","kind":"upscaler","scale":4}]}`
	files := map[string]string{"plugins/a.json": entry, "plugins/b.json": declares, "plugins/c.json": declares + "\n", "taggers/wd/model.json": "{}", "taggers/wd/dispatch_default.json": "{}"}
	var sent []string
	for p := range files {
		sent = append(sent, p)
	}
	if _, err := s.Accept(sign(t, priv, at, files, sent...)); err != nil {
		t.Fatal(err)
	}
	holds := func(when, model string, want ...string) {
		t.Helper()
		for _, s := range []*registry.Signed{s, registry.OpenSigned(file, pub)} {
			b, err := s.Model(model)
			if len(want) == 0 {
				if !errors.Is(err, wireregistry.ErrNotListed) {
					t.Errorf("%s: %v", when, err)
				}
				continue
			}
			if got := slices.Sorted(maps.Keys(b.Files)); err != nil || !slices.Equal(got, want) {
				t.Errorf("%s: %v, %v, want %v", when, got, err, want)
			}
			if _, err := b.Verify(pub); err != nil {
				t.Errorf("%s: the bundle does not check: %v", when, err)
			}
		}
	}
	holds("a model two plugins declare", "x4", "plugins/b.json", "plugins/c.json")
	holds("a tagger", "wd", "taggers/wd/dispatch_default.json", "taggers/wd/model.json")
	holds("a model no file lists", "x2")
	withdraw := func(after time.Duration, names ...string) {
		t.Helper()
		var gone []wireregistry.Withdrawn
		for _, name := range names {
			gone = append(gone, wireregistry.Withdrawn{Kind: "plugins", Name: name})
		}
		if _, err := s.Accept(signWithdrawing(t, priv, at.Add(after), files, gone)); err != nil {
			t.Fatal(err)
		}
	}
	withdraw(time.Minute, "b")
	holds("the first withdrawn", "x4", "plugins/c.json")
	withdraw(2*time.Minute, "b", "c")
	holds("both withdrawn", "x4")
}

func TestAManifestMoreThanAWeekOldIsRefused(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	s := registry.OpenSigned(filepath.Join(t.TempDir(), "registry.json"), pub)
	old := time.Now().Add(-wireregistry.MaxAge - time.Hour)
	if _, err := s.Accept(sign(t, priv, old, map[string]string{"plugins/a.json": entry}, "plugins/a.json")); !errors.Is(err, wireregistry.ErrStale) {
		t.Errorf("a manifest past a week: %v", err)
	}
	if _, err := s.Plugin("a", "linux_amd64"); !errors.Is(err, wireregistry.ErrNotListed) {
		t.Errorf("a refused manifest vouches: %v", err)
	}
}

func TestAKeptManifestThatWentStaleNoLongerVouches(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	file := filepath.Join(t.TempDir(), "registry.json")
	listed := map[string]string{"plugins/a.json": entry, "taggers/t/model.json": "{}"}
	data, _ := json.Marshal(sign(t, priv, time.Now().Add(-wireregistry.MaxAge-time.Hour), listed, "plugins/a.json", "taggers/t/model.json"))
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	s := registry.OpenSigned(file, pub)
	if _, err := s.Plugin("a", "linux_amd64"); !errors.Is(err, wireregistry.ErrStale) {
		t.Errorf("a stale manifest's plugin: %v", err)
	}
	if _, err := s.Plugin("b", "linux_amd64"); !errors.Is(err, wireregistry.ErrNotListed) {
		t.Errorf("a plugin it does not list: %v", err)
	}
	if _, err := s.Model("t"); !errors.Is(err, wireregistry.ErrStale) {
		t.Errorf("a stale manifest's tagger: %v", err)
	}
	if _, err := s.Model("u"); !errors.Is(err, wireregistry.ErrNotListed) {
		t.Errorf("a tagger it does not hold: %v", err)
	}
}
