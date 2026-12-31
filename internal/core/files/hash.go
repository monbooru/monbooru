package files

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/monbooru/monbooru/internal/core/item"
)

func resolveSubdir(galleryPath, folder string) (string, error) {
	folder = strings.TrimSpace(folder)
	if folder == "" {
		return galleryPath, nil
	}
	// Before the trim, which would turn "/tmp/x" into a relative "tmp/x".
	if filepath.IsAbs(folder) {
		return "", fmt.Errorf("folder must be relative to the gallery root")
	}
	folder = strings.Trim(folder, "/\\")
	cleaned := filepath.Clean(filepath.ToSlash(folder))
	if !filepath.IsLocal(cleaned) {
		return "", fmt.Errorf("folder path escapes the gallery root")
	}
	abs, err := filepath.Abs(filepath.Join(galleryPath, cleaned))
	if err != nil {
		return "", err
	}
	galleryAbs, err := filepath.Abs(galleryPath)
	if err != nil {
		return "", err
	}
	if !PathInside(galleryAbs, abs) {
		return "", fmt.Errorf("folder path escapes the gallery root")
	}
	return abs, nil
}

// PathInside wants both paths clean and absolute, and counts root itself
// as inside. Rel, not a prefix test, which /data/gallery_backup would pass
// for /data/gallery.
func PathInside(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && !climbsOut(rel)
}

// A name that only starts with two dots, like "..drafts", is inside.
func climbsOut(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// NamedInside checks the name, not the resolved path: bytes behind a
// symlinked folder belong to the gallery. It trusts that only the app
// writes the stored paths it gates.
func NamedInside(root, target string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	return PathInside(rootAbs, targetAbs)
}

var ErrUnsupportedType = errors.New("unsupported file type")

// CreateUnique creates an empty file under filename, suffixed while the
// name is taken, and returns its path: the caller writes over its own
// reservation, so two writers never share one name.
func CreateUnique(dir, filename string) (string, error) {
	return createUniqueBy(dir, filename, uploadSuffix)
}

func createUniqueBy(dir, filename string, nameNth func(stem, ext string, i int) string) (string, error) {
	ext := filepath.Ext(filename)
	stem := strings.TrimSuffix(filename, ext)
	p := filepath.Join(dir, filename)
	for i := 1; ; i++ {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if err == nil {
			if err := f.Close(); err != nil {
				_ = os.Remove(p)
				return "", err
			}
			return p, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		p = filepath.Join(dir, nameNth(stem, ext, i))
	}
}

func uploadSuffix(stem, ext string, i int) string { return fmt.Sprintf("%s_%d%s", stem, i, ext) }

func uniquePathIn(dir, filename string, planned map[string]bool, nameNth func(stem, ext string, i int) string) string {
	// Any stat error counts as free: a name the filesystem refuses would
	// be refused at every suffix, and the loop would never end.
	free := func(p string) bool {
		if taken, ok := planned[p]; ok {
			return !taken
		}
		_, err := os.Stat(p)
		return err != nil
	}
	dst := filepath.Join(dir, filename)
	if free(dst) {
		return dst
	}
	ext := filepath.Ext(filename)
	stem := strings.TrimSuffix(filename, ext)
	for i := 1; ; i++ {
		if candidate := filepath.Join(dir, nameNth(stem, ext, i)); free(candidate) {
			return candidate
		}
	}
}

type cancellableReader struct {
	ctx context.Context
	r   io.Reader
}

func (c cancellableReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func streamFile(ctx context.Context, path string, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening file for hashing: %w", err)
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 32*1024)
	if _, err := io.CopyBuffer(w, cancellableReader{ctx, f}, buf); err != nil {
		return fmt.Errorf("hashing file: %w", err)
	}
	return nil
}

func hashFileWith(ctx context.Context, path string, h hash.Hash) (string, error) {
	if err := streamFile(ctx, path, h); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func HashFile(path string) (string, error) {
	return hashFileWith(context.Background(), path, sha256.New())
}

// Md5File is for lookups by md5 only; sha256 stays the content address
// and the dedup key.
func Md5File(path string) (string, error) { return hashFileWith(context.Background(), path, md5.New()) }

// One read for both digests, so the md5 a lookup searches by always
// describes the sha256's bytes.
func HashFileDigests(path string) (sha, sum string, err error) {
	shaH, md5H := sha256.New(), md5.New()
	if err := streamFile(context.Background(), path, io.MultiWriter(shaH, md5H)); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(shaH.Sum(nil)), hex.EncodeToString(md5H.Sum(nil)), nil
}

// DetectFileType trusts the extension so the sync walk opens no file it
// can name.
func DetectFileType(path string) (string, error) {
	if t := item.ExtFileType(path); t != "" {
		return t, nil
	}
	return RegisteredMedium().Sniff(path)
}

// ContentDispositionFor names the download: the byte routes have no
// extension, and two formats can share a Content-Type. Inline keeps the
// URL usable as the src of a page's element.
func ContentDispositionFor(canonPath string) string {
	return mime.FormatMediaType("inline", map[string]string{"filename": filepath.Base(canonPath)})
}
