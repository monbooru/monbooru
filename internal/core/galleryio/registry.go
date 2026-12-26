package galleryio

import (
	"archive/zip"
	"cmp"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Providers are tried in registration order and the first Detect to match wins.
type Provider struct {
	Name      string
	Detect    func(entries []NormalizedEntry) bool
	Translate func(entries []NormalizedEntry) (Result, error)
}

type Result struct {
	Manifest Manifest
	Files    map[string]*zip.File // key: path under the gallery root
}

// Tags are "name" or "category:name"; the bare form, and an unknown
// category's subtag, land in general.
type Manifest struct {
	Images []ManifestImage
}

// SHA256 may be empty; set it only when it is surely the file's sha256,
// as a merge tags whatever image already has that sha. The light export
// writes this shape, kept small so other software can read and write it.
type ManifestImage struct {
	SHA256 string   `json:"sha256"`
	Path   string   `json:"path"`
	Tags   []string `json:"tags"`
}

// A general name holding a colon is qualified: bare, its prefix could read
// as a category on the way back in.
func TagToken(category, name string) string {
	if (category == "general" || category == "") && !strings.Contains(name, ":") {
		return name
	}
	return cmp.Or(category, "general") + ":" + name
}

type NormalizedEntry struct {
	Rel  string
	File *zip.File
}

// MaxDocumentBytes caps each document a foreign archive carries.
const MaxDocumentBytes = 16 << 30

// OpenDocument refuses a document past MaxDocumentBytes, by its declared
// size and again by the bytes it yields, which a header can understate.
func OpenDocument(f *zip.File) (io.ReadCloser, error) {
	if f.UncompressedSize64 > MaxDocumentBytes {
		return nil, documentTooLarge(f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", f.Name, err)
	}
	return struct {
		io.Reader
		io.Closer
	}{&cappedReader{r: rc, left: MaxDocumentBytes, name: f.Name}, rc}, nil
}

type cappedReader struct {
	r    io.Reader
	left int64
	name string
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left < 0 {
		return 0, documentTooLarge(c.name)
	}
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return 0, documentTooLarge(c.name)
	}
	return n, err
}

var ErrDocumentTooLarge = errors.New("exceeds the import limit")

func documentTooLarge(name string) error {
	return fmt.Errorf("archive entry %q %w of %d bytes", name, ErrDocumentTooLarge, int64(MaxDocumentBytes))
}

var providers []Provider

func registered() []Provider {
	appDocument()
	return providers
}

func Detect(files []*zip.File) string {
	entries := NormalizeEntries(files)
	for _, p := range registered() {
		if p.Detect(entries) {
			return p.Name
		}
	}
	return ""
}

func Translate(files []*zip.File, format string) (Result, error) {
	entries := NormalizeEntries(files)
	for _, p := range registered() {
		if p.Name == format {
			return p.Translate(entries)
		}
	}
	return Result{}, fmt.Errorf("unknown compat format %q", format)
}

// NormalizeEntries strips a top-level directory every entry shares and
// drops directory entries.
func NormalizeEntries(files []*zip.File) []NormalizedEntry {
	var prefix string
	havePrefix := false
	for _, f := range files {
		name := f.Name
		if name == "" {
			continue
		}
		idx := strings.Index(name, "/")
		if idx < 0 {
			havePrefix = false
			break
		}
		head := name[:idx+1]
		if !havePrefix {
			prefix = head
			havePrefix = true
			continue
		}
		if head != prefix {
			havePrefix = false
			break
		}
	}
	out := make([]NormalizedEntry, 0, len(files))
	for _, f := range files {
		rel := f.Name
		if havePrefix {
			rel = strings.TrimPrefix(rel, prefix)
		}
		if rel == "" || strings.HasSuffix(rel, "/") {
			continue
		}
		out = append(out, NormalizedEntry{Rel: rel, File: f})
	}
	return out
}

func PickValidSHA256(s string) string {
	if len(s) != 64 {
		return ""
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return s
}
