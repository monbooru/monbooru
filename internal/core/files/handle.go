// Package files owns the files under a gallery root. Paths on disk are
// native; the folder_path column is "/"-separated on every platform.
package files

import (
	"database/sql"
	"errors"
	"sync/atomic"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/tags"
)

type Handle struct {
	Name           string
	GalleryPath    string
	ThumbnailsPath string
	DBPath         string
	DB             *db.DB
	TagSvc         *tags.Service
	// A pointer, so every copy of the handle and the watcher see a redraw.
	Bounds *atomic.Pointer[Boundary]
}

func (h Handle) Boundary() *Boundary {
	if h.Bounds != nil {
		if b := h.Bounds.Load(); b != nil {
			return b
		}
	}
	return NewBoundary(h.GalleryPath, nil, nil)
}

// Medium is what a gallery's files are to the library: how one is
// recognised and read, what is derived from it, and what goes with it.
type Medium interface {
	Sniff(path string) (string, error)
	// Probe's error is a file it could not open, a *ProbeError; the facts
	// still carry what it read.
	Probe(path, fileType, logCtx string) (Facts, error)
	// Placeholder is what a row holds before its file was ever read.
	Placeholder() Facts
	// WriteFacts stores the rows Probe read beside the image's row: fresh
	// is a row just inserted, otherwise one whose file was read again.
	WriteFacts(tx *sql.Tx, imageID int64, f Facts, fresh bool) error
	// Derive returns the value the gallery's sink takes; past a fresh row,
	// what the old bytes left goes first.
	Derive(h Handle, path string, imageID int64, fileType, logCtx string, fresh bool) *int64
	OnBytesReplaced(tx *sql.Tx, imageID int64, newBytes bool, f Facts) error
	// OnReplaced runs last in the transaction of a file replaced by
	// another: old is what the replaced file's row held, f what Probe read
	// of the new one.
	OnReplaced(tx *sql.Tx, imageID int64, old, f Facts) error
	// ImageExt is the Ext of an image read as f, with what Derive returned.
	ImageExt(f Facts, derived *int64) any
	// Derived is what Derive returned for img, as its Ext keeps it.
	Derived(img *item.Image) *int64
	// NameTokens are the medium's own tokens of a name template, those read
	// from the row in the order of their columns.
	NameTokens() []NameToken
}

// Artifacts is what a medium that draws files for its items, in the
// gallery's thumbnails folder, adds to its Medium. A gallery of a medium
// without them has no thumbnails folder.
type Artifacts interface {
	Render(path, thumbnailsPath string, imageID int64, fileType string) error
	DropArtifacts(thumbnailsPath string, imageID int64, fileType string)
	// ArtifactOwner is the image a file of the thumbnails folder was made
	// for.
	ArtifactOwner(name string) (imageID int64, ok bool)
	CacheDirs(thumbnailsPath string) []string
	// CacheName names what CacheDirs hold, in the errors of clearing them.
	CacheName() string
	// WaitRendered reports whether what Render left running, in any
	// gallery, finished within d.
	WaitRendered(d time.Duration) bool
	// ScratchPrefixes name the folders a killed run of the medium's leaves
	// beside the thumbnails folder.
	ScratchPrefixes() []string
}

// MediumArtifacts is the registered medium's Artifacts, when it draws any.
func MediumArtifacts() (Artifacts, bool) {
	a, ok := RegisteredMedium().(Artifacts)
	return a, ok
}

// Facts is what Probe reads of a file for its row; Ext is the medium's own.
type Facts struct {
	Width, Height *int
	PageCount     *int
	DurationSec   *float64
	SourceType    string
	Series        string
	Ext           any
}

// ProbeError is a file Probe could not open; What names the kind of file
// in the messages that say it was skipped.
type ProbeError struct {
	What string
	Err  error
}

func (e *ProbeError) Error() string { return e.Err.Error() }
func (e *ProbeError) Unwrap() error { return e.Err }

func probeWhat(err error) string {
	var pe *ProbeError
	if errors.As(err, &pe) {
		return pe.What
	}
	return "file"
}

var theMedium Medium

// Wire sets the medium every gallery holds, once; library.Wire calls it.
func Wire(m Medium) {
	if theMedium != nil {
		panic("files: wired twice")
	}
	theMedium = m
}

func RegisteredMedium() Medium {
	if theMedium == nil {
		panic("files: not wired: the app calls library.Wire at start")
	}
	return theMedium
}
