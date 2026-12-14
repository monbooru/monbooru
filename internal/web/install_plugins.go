package web

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/registry"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
)

const (
	maxPluginArchive  = 64 << 20
	maxPluginUnpacked = 256 << 20
)

// The registry's names for a plugin, less the ones monbooru keeps.
var pluginName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// listedPlugins is what this release lists for this platform.
var listedPlugins = func() map[string]registry.Asset {
	return registry.Listed(registry.FS, runtime.GOOS+"_"+runtime.GOARCH)
}

type unpackedFile struct {
	data []byte
	exec bool
}

var errPlugin = errors.New("plugin")

func pluginRefusal(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errPlugin}, args...)...)
}

// unpackPlugin reads a release asset, tar.gz or zip, with its top folder
// name/ taken off: regular files only, none leaving the folder, none twice,
// 256 MiB at most in all.
func unpackPlugin(name string, data []byte) (map[string]unpackedFile, error) {
	files := map[string]unpackedFile{}
	total := 0
	add := func(raw string, regular, exec bool, r io.Reader) error {
		rel, ok := strings.CutPrefix(strings.TrimPrefix(raw, "./"), name+"/")
		if !ok || rel == "" {
			if strings.TrimSuffix(raw, "/") == name {
				return nil
			}
			return pluginRefusal("%s is outside the folder %s/", raw, name)
		}
		if strings.HasSuffix(rel, "/") {
			return nil
		}
		clean := path.Clean(rel)
		switch {
		case !regular:
			return pluginRefusal("%s is not a plain file", raw)
		case clean != rel || strings.HasPrefix(clean, "../") || clean == ".." || path.IsAbs(clean) || strings.Contains(clean, `\`):
			return pluginRefusal("%s leaves the folder", raw)
		case files[clean].data != nil:
			return pluginRefusal("%s is there twice", raw)
		}
		body, err := io.ReadAll(io.LimitReader(r, maxPluginUnpacked+1))
		if err != nil {
			return pluginRefusal("the archive is cut")
		}
		if total += len(body); total > maxPluginUnpacked {
			return pluginRefusal("the archive unpacks to more than 256 MiB")
		}
		files[clean] = unpackedFile{data: body, exec: exec}
		return nil
	}
	if zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data))); err == nil {
		for _, f := range zr.File {
			if strings.HasSuffix(f.Name, "/") {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return nil, pluginRefusal("%s: %v", f.Name, err)
			}
			err = add(f.Name, f.Mode().IsRegular(), f.Mode()&0o111 != 0, rc)
			_ = rc.Close()
			if err != nil {
				return nil, err
			}
		}
		return files, nil
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, pluginRefusal("neither a zip nor a tar.gz")
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, pluginRefusal("the archive is cut")
		}
		if h.Typeflag == tar.TypeDir || h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if err := add(h.Name, h.Typeflag == tar.TypeReg, h.Mode&0o111 != 0, tr); err != nil {
			return nil, err
		}
	}
}

func (s *Server) installPluginPut(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !pluginName.MatchString(name) || slices.Contains([]string{"monbooru", "monloader", "api", "default"}, name) {
		contract.WriteError(w, http.StatusUnprocessableEntity, "bad_name", fmt.Sprintf("%q is not a name a plugin can take", name))
		return
	}
	listed, ok := listedPlugins()[name]
	if !ok {
		contract.WriteError(w, http.StatusUnprocessableEntity, "not_listed", name+" is not a plugin this release lists for this platform")
		return
	}
	if s.peers.State(name) == "running" {
		contract.WriteError(w, http.StatusConflict, "running", name+" is running: stop it first")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPluginArchive))
	if err != nil {
		contract.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "a plugin's archive is 64 MiB at most")
		return
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != listed.SHA256 {
		contract.WriteError(w, http.StatusUnprocessableEntity, "hash_mismatch", "the archive is not the one this release lists")
		return
	}
	files, err := unpackPlugin(name, data)
	if err != nil {
		contract.WriteError(w, http.StatusUnprocessableEntity, "bad_archive", strings.TrimPrefix(err.Error(), "plugin: "))
		return
	}
	if err := writePlugin(s.pluginsDir(), name, files); err != nil {
		contract.WriteError(w, http.StatusConflict, "read_only", "the plugins folder cannot be written: "+err.Error())
		return
	}
	logx.Infof("install: plugin %s from monloader, not enabled", name)
	w.WriteHeader(http.StatusNoContent)
}

// writePlugin puts the files in dir/name through a temporary folder, the
// executable bit kept and nothing else of a file's mode.
func writePlugin(dir, name string, files map[string]unpackedFile) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".install-"+name+"-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for rel, f := range files {
		dst := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if f.exec {
			mode = 0o755
		}
		if err := os.WriteFile(dst, f.data, mode); err != nil {
			return err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	final := filepath.Join(dir, name)
	old := final + ".old"
	_ = os.RemoveAll(old)
	if _, err := os.Stat(final); err == nil {
		if err := os.Rename(final, old); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Rename(old, final)
		return err
	}
	return os.RemoveAll(old)
}

func (s *Server) installPluginRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	p, ok := s.effective(name)
	switch {
	case !pluginName.MatchString(name) || !ok || !p.Installed:
		contract.WriteError(w, http.StatusNotFound, "unknown_plugin", fmt.Sprintf("no plugin %q in the plugins folder", name))
		return
	case s.peers.State(name) == "running":
		contract.WriteError(w, http.StatusConflict, "running", name+" is running: stop it first")
		return
	}
	if err := os.RemoveAll(filepath.Join(s.pluginsDir(), name)); err != nil {
		contract.WriteError(w, http.StatusConflict, "read_only", err.Error())
		return
	}
	logx.Infof("install: removed plugin %s for monloader", name)
	w.WriteHeader(http.StatusNoContent)
}
