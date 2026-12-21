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
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/fsx"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/manifest"
)

const (
	maxPluginArchive  = 64 << 20
	maxPluginUnpacked = 256 << 20
)

type unpackedFile struct {
	data []byte
	exec bool
}

var errPlugin = errors.New("plugin")

func pluginRefusal(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errPlugin}, args...)...)
}

// unpackPlugin reads a release asset, tar.gz or zip, with its top folder
// name/ taken off: regular files only, none leaving the folder, none twice
// even by case, each a name Windows and macOS can hold, 256 MiB at most in
// all.
func unpackPlugin(name string, data []byte) (map[string]unpackedFile, error) {
	files := map[string]unpackedFile{}
	total := 0
	add := func(raw string, regular, exec bool, size int64, r io.Reader) error {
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
		case slices.ContainsFunc(strings.Split(clean, "/"), func(part string) bool { return !portableName(part) }):
			return pluginRefusal("%s is a name not every system can hold", raw)
		}
		tooBig := pluginRefusal("the archive unpacks to more than 256 MiB")
		if size > int64(maxPluginUnpacked-total) {
			return tooBig
		}
		body, err := io.ReadAll(io.LimitReader(r, int64(maxPluginUnpacked-total)+1))
		if err != nil {
			return pluginRefusal("the archive is cut")
		}
		if total += len(body); total > maxPluginUnpacked {
			return tooBig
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
			err = add(f.Name, f.Mode().IsRegular(), f.Mode()&0o111 != 0, int64(min(f.UncompressedSize64, 1<<62)), rc)
			_ = rc.Close()
			if err != nil {
				return nil, err
			}
		}
		return withManifest(files)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, pluginRefusal("neither a zip nor a tar.gz")
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return withManifest(files)
		}
		if err != nil {
			return nil, pluginRefusal("the archive is cut")
		}
		if h.Typeflag == tar.TypeDir || h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if err := add(h.Name, h.Typeflag == tar.TypeReg, h.Mode&0o111 != 0, h.Size, tr); err != nil {
			return nil, err
		}
	}
}

func withManifest(files map[string]unpackedFile) (map[string]unpackedFile, error) {
	if _, ok := files["plugin.toml"]; !ok {
		return nil, pluginRefusal("the folder has no plugin.toml")
	}
	folded := map[string]string{}
	for rel := range files {
		if other, ok := folded[strings.ToLower(rel)]; ok {
			return nil, pluginRefusal("%s and %s are one name to Windows and macOS", min(rel, other), max(rel, other))
		}
		folded[strings.ToLower(rel)] = rel
	}
	for rel := range files {
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			if other, ok := folded[strings.ToLower(dir)]; ok {
				return nil, pluginRefusal("%s is both a file and a folder", other)
			}
		}
	}
	return files, nil
}

var windowsDevice = regexp.MustCompile(`(?i)^(con|nul|aux|prn|com[1-9]|lpt[1-9])$`)

// portableName is a file name Windows and macOS keep as written: ASCII,
// since they fold case and Unicode forms, none of the characters Windows
// refuses, no dot or space at its end, and no device name, extension or not.
func portableName(name string) bool {
	for _, r := range name {
		if r < ' ' || r > '~' || strings.ContainsRune(`<>:"|?*`, r) {
			return false
		}
	}
	return name != "" && !strings.HasSuffix(name, ".") && !strings.HasSuffix(name, " ") &&
		!windowsDevice.MatchString(strings.SplitN(name, ".", 2)[0])
}

func (s *Server) installPluginPut(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !contract.ValidPluginName(name) || contract.ReservedPluginName(name) {
		contract.WriteError(w, http.StatusUnprocessableEntity, "bad_name", fmt.Sprintf("%q is not a name a plugin can take", name))
		return
	}
	signed, unsigned := s.signed.Plugin(name, runtime.GOOS+"_"+runtime.GOARCH)
	switch {
	case errors.Is(unsigned, manifest.ErrWithdrawn):
		contract.WriteError(w, http.StatusUnprocessableEntity, "withdrawn", "the registry withdrew "+name)
		return
	case errors.Is(unsigned, manifest.ErrStale):
		contract.WriteError(w, http.StatusUnprocessableEntity, "stale_manifest", staleManifest)
		return
	case unsigned != nil:
		contract.WriteError(w, http.StatusUnprocessableEntity, "not_listed", name+" is not a plugin the registry's signed manifest lists for this platform")
		return
	}
	if p, ok := s.effective(name); s.peers.State(name) == "running" && (!ok || !p.Contract2() || !p.Enabled) {
		contract.WriteError(w, http.StatusConflict, "running", name+" is running: stop it first")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPluginArchive))
	if err != nil {
		contract.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "a plugin's archive is 64 MiB at most")
		return
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != signed.SHA256 || int64(len(data)) != signed.Size {
		contract.WriteError(w, http.StatusUnprocessableEntity, "hash_mismatch", "the archive is not the one the registry's signed manifest lists")
		return
	}
	files, err := unpackPlugin(name, data)
	if err != nil {
		contract.WriteError(w, http.StatusUnprocessableEntity, "bad_archive", strings.TrimPrefix(err.Error(), "plugin: "))
		return
	}
	defer s.peers.Hold(name)()
	p, ok := s.effective(name)
	restart := ok && p.Contract2() && p.Enabled
	switch {
	case s.peers.State(name) == "running" && !restart:
		contract.WriteError(w, http.StatusConflict, "running", name+" is running: stop it first")
		return
	case restart:
		s.stopPlugin(name)
	case ok && p.Contract2() || s.ownsToken(name):
		if err := s.turnOff(name); err != nil {
			contract.WriteError(w, http.StatusInternalServerError, "internal_error", "could not save: "+err.Error())
			return
		}
	case ok && p.Enabled:
		_ = s.setPluginEnabled(name, false)
		s.peers.Halt(name)
	}
	if err := writePlugin(s.pluginsDir(), name, got, files); err != nil {
		contract.WriteError(w, http.StatusConflict, "read_only", "the plugins folder cannot be written: "+err.Error())
		return
	}
	if restart {
		s.pluginsChanged()
		if e, ok := s.effective(name); ok {
			if err := s.runPlugin(e); err != nil {
				logx.Warnf("install: plugin %s updated from monloader, not started again: %v", name, err)
			}
		}
		logx.Infof("install: plugin %s updated from monloader and started again", name)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	logx.Infof("install: plugin %s from monloader, not enabled", name)
	w.WriteHeader(http.StatusNoContent)
}

// writePlugin puts the files of the archive sum in dir/name, the executable
// bit kept and nothing else of a file's mode. What the folder held beyond its
// last archive, a token or a cache the plugin keeps there, comes along.
func writePlugin(dir, name, sum string, files map[string]unpackedFile) error {
	delete(files, plugins.InstalledList)
	dst := filepath.Join(dir, name)
	return fsx.ReplaceDir(dst, func(tmp string) error {
		for rel, f := range files {
			at := filepath.Join(tmp, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				return err
			}
			mode := fs.FileMode(0o644)
			if f.exec {
				mode = 0o755
			}
			if err := os.WriteFile(at, f.data, mode); err != nil {
				return err
			}
		}
		if err := carryOver(dst, tmp, files); err != nil {
			return err
		}
		list := plugins.ArchiveSum + sum + "\n" + strings.Join(slices.Sorted(maps.Keys(files)), "\n") + "\n"
		return os.WriteFile(filepath.Join(tmp, plugins.InstalledList), []byte(list), 0o644)
	})
}

// carryOver copies what old holds and neither its last archive nor the new
// one does. A name the new archive uses as a folder, or under which it has a
// file, is the archive's. Copied, so a fill that fails leaves old whole.
func carryOver(old, tmp string, files map[string]unpackedFile) error {
	root, err := filepath.EvalSymlinks(old)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	shipped := map[string]bool{plugins.InstalledList: true}
	if list, err := os.ReadFile(filepath.Join(root, plugins.InstalledList)); err == nil {
		for rel := range strings.Lines(string(list)) {
			shipped[strings.TrimSuffix(rel, "\n")] = true
		}
	}
	return filepath.WalkDir(root, func(from string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, from)
		if err != nil {
			return err
		}
		if _, taken := files[filepath.ToSlash(rel)]; taken {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || shipped[filepath.ToSlash(rel)] {
			return nil
		}
		to := filepath.Join(tmp, rel)
		if _, err := os.Lstat(to); err == nil {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		return carryFile(from, to, d)
	})
}

func carryFile(from, to string, d fs.DirEntry) error {
	switch {
	case d.Type()&fs.ModeSymlink != 0:
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		return os.Symlink(target, to)
	case !d.Type().IsRegular():
		return nil
	}
	info, err := d.Info()
	if err != nil {
		return err
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}

func (s *Server) installPluginStop(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	p, ok := s.effective(name)
	if !contract.ValidPluginName(name) || !ok || !p.Installed {
		contract.WriteError(w, http.StatusNotFound, "not_installed", fmt.Sprintf("no plugin %q in the plugins folder", name))
		return
	}
	if p.Contract2() || s.ownsToken(name) {
		if err := s.disablePlugin(name); err != nil {
			contract.WriteError(w, http.StatusInternalServerError, "internal_error", "could not save: "+err.Error())
			return
		}
	} else {
		_ = s.setPluginEnabled(name, false)
		s.peers.Halt(name)
	}
	logx.Infof("install: stopped plugin %s for monloader", name)
	w.WriteHeader(http.StatusNoContent)
}

// The code folder alone: what a contract 2 plugin wrote, and what was set for
// it, stay until Remove on its row.
func (s *Server) installPluginRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	defer s.peers.Hold(name)()
	p, ok := s.effective(name)
	switch {
	case !contract.ValidPluginName(name) || !ok || !p.Installed && p.Refused == "":
		contract.WriteError(w, http.StatusNotFound, "unknown_plugin", fmt.Sprintf("no plugin %q in the plugins folder", name))
		return
	case s.peers.State(name) == "running":
		contract.WriteError(w, http.StatusConflict, "running", name+" is running: stop it first")
		return
	}
	switch {
	case p.Contract2() || s.ownsToken(name):
		if err := s.turnOff(name); err != nil {
			contract.WriteError(w, http.StatusInternalServerError, "internal_error", "could not save: "+err.Error())
			return
		}
	case p.PeerToken != "" || s.pairedWith(name):
		if saveErr, _ := s.removePeerPairing(r, name); saveErr != nil {
			contract.WriteError(w, http.StatusInternalServerError, "internal_error", "could not save: "+saveErr.Error())
			return
		}
	case p.Enabled:
		_ = s.setPluginEnabled(name, false)
		s.peers.Halt(name)
	}
	if err := os.RemoveAll(filepath.Join(s.pluginsDir(), name)); err != nil {
		contract.WriteError(w, http.StatusConflict, "read_only", err.Error())
		return
	}
	s.pairs.DropPending(name)
	logx.Infof("install: removed plugin %s for monloader", name)
	w.WriteHeader(http.StatusNoContent)
}
