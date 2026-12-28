// Package gallery owns the open galleries: the set that publishes, switches
// and changes them, and each one's database, services, caches and
// background work.
package gallery

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/logx"
)

type Gallery struct {
	files.Handle

	RelationsSvc *relations.Service
	Degraded     bool

	// Resolved once at open: the built-in row never changes.
	GeneralCategoryID int64

	*state
}

// state is what every view of one open gallery shares.
type state struct {
	// A lazy read stamps what it stores with the generation it read before
	// its query, so a value taken before an invalidation cannot outlive it.
	CacheGen      atomic.Uint64
	FolderTreeAll atomic.Pointer[Stamped[[]files.FolderNode]]

	// Copy-on-write maps: readers hold no lock, so a stored map is never
	// mutated.
	InboxUnder      atomic.Pointer[Stamped[map[string]int]]
	folderTreeUnder atomic.Pointer[Stamped[map[string][]files.FolderNode]]

	Tallies *search.Tallies
	Cache   *search.AdjacencyCache

	// bgMu guards the watcher and the app's background work: a set change
	// starts them after its lock, so a shutdown's Close can come in between.
	bgMu          sync.Mutex
	watcher       *files.Watcher
	watcherCancel context.CancelFunc
	watcherDone   chan struct{}

	Ext Extension

	exports atomic.Int32
	closed  atomic.Bool
}

// Extension is an app's own state of an open gallery, kept beside the
// library's and driven by its hooks.
type Extension interface {
	Invalidate()
	Warm(cx *Gallery)
	ReleaseIdle(idle time.Duration) bool
	Start(cx *Gallery)
	Stop(cx *Gallery)
	Sink(database *db.DB) files.DerivedSink
	Source(src *search.Source)
}

var extend func(cx *Gallery) Extension

// Wire sets how the app builds its extension of a gallery New opens, once;
// nil is an app that keeps nothing of its own. library.Wire calls it.
func Wire(build func(cx *Gallery) Extension) {
	if extend != nil {
		panic("gallery: wired twice")
	}
	if build == nil {
		build = func(*Gallery) Extension { return noExtension{} }
	}
	extend = build
}

type noExtension struct{}

func (noExtension) Invalidate()                    {}
func (noExtension) Warm(*Gallery)                  {}
func (noExtension) ReleaseIdle(time.Duration) bool { return false }
func (noExtension) Start(*Gallery)                 {}
func (noExtension) Stop(*Gallery)                  {}
func (noExtension) Sink(*db.DB) files.DerivedSink  { return nil }
func (noExtension) Source(*search.Source)          {}

func (cx *Gallery) withEvents(c db.EventContext) *Gallery {
	if cx.DB.Events() == c {
		return cx
	}
	v := *cx
	v.DB = cx.DB.WithEvents(c)
	v.TagSvc = cx.TagSvc.On(v.DB)
	v.RelationsSvc = relations.New(v.DB, v.TagSvc, cx.InvalidateCaches)
	return &v
}

// As is the same gallery with its writes recorded as source's; "" is for
// those made in the UI and the app's own.
func (cx *Gallery) As(source string) *Gallery { return cx.withEvents(db.EventContext{Source: source}) }

// InTransfer is the same gallery while it sends an image to other, or
// takes one from it.
func (cx *Gallery) InTransfer(other string) *Gallery {
	c := cx.DB.Events()
	c.Transfer = other
	return cx.withEvents(c)
}

// Sync drops the caches itself, so no caller has to remember InvalidateCaches.
// changed runs before a progress tick that follows rows changing.
func (cx *Gallery) Sync(ctx context.Context, maxFileSizeMB int, naming files.Naming, progress func(processed, total int, message string), changed func()) (files.SyncResult, error) {
	onChange := func() {
		cx.InvalidateCaches()
		changed()
	}
	cx.WaitIngests(ctx)
	result, err := files.Sync(ctx, cx.Handle, maxFileSizeMB, naming, progress, onChange, cx.Ext.Sink(cx.DB))
	cx.InvalidateCaches()
	return result, err
}

// InvalidateCaches must follow every write that changes image membership.
func (cx *Gallery) InvalidateCaches() {
	if cx == nil {
		return
	}
	cx.CacheGen.Add(1)
	cx.FolderTreeAll.Store(nil)
	cx.InboxUnder.Store(nil)
	cx.folderTreeUnder.Store(nil)
	cx.Ext.Invalidate()
	if cx.Tallies != nil {
		cx.Tallies.Invalidate()
	}
	cx.Cache.Drop()
}

type Stamped[V any] struct {
	v   V
	gen uint64
}

func CachedValue[V any](gen *atomic.Uint64, slot *atomic.Pointer[Stamped[V]], query func() (V, error)) (V, error) {
	g := gen.Load()
	if p := slot.Load(); p != nil && p.gen == g {
		return p.v, nil
	}
	v, err := query()
	if err != nil {
		var zero V
		return zero, err
	}
	slot.Store(&Stamped[V]{v: v, gen: g})
	return v, nil
}

func (cx *Gallery) FolderTree() ([]files.FolderNode, error) {
	return CachedValue(&cx.CacheGen, &cx.FolderTreeAll, func() ([]files.FolderNode, error) { return files.FolderTree(cx.DB) })
}

func (cx *Gallery) VisibleCount() (int, bool) { return cx.Tallies.VisibleCount() }
func (cx *Gallery) InboxCount() (int, bool)   { return cx.Tallies.InboxCount() }
func (cx *Gallery) TagCount() (int, bool)     { return cx.Tallies.TagCount() }

func (cx *Gallery) CollectionsCount() (int, bool) { return cx.Tallies.CollectionsCount() }

func OkErr(n int, ok bool) (int, error) {
	if !ok {
		return 0, errCountUnavailable
	}
	return n, nil
}

var errCountUnavailable = errors.New("count unavailable")

func lookupByCeiling[V any](slot *atomic.Pointer[Stamped[map[string]V]], gen uint64, level string) (V, bool) {
	if m := slot.Load(); m != nil && m.gen == gen {
		if v, ok := m.v[level]; ok {
			return v, true
		}
	}
	var zero V
	return zero, false
}

func StoreByCeiling[V any](slot *atomic.Pointer[Stamped[map[string]V]], gen uint64, level string, value V) {
	for {
		current := slot.Load()
		if current != nil && current.gen > gen {
			return
		}
		newMap := make(map[string]V, 4)
		if current != nil && current.gen == gen {
			maps.Copy(newMap, current.v)
		}
		newMap[level] = value
		if slot.CompareAndSwap(current, &Stamped[map[string]V]{v: newMap, gen: gen}) {
			return
		}
	}
}

func CeilingCached[V any](c *Ceiling, blind func() (V, error), gen *atomic.Uint64, slot *atomic.Pointer[Stamped[map[string]V]], query func() (V, error)) (V, error) {
	if c == nil || !c.IsActive() {
		return blind()
	}
	g := gen.Load()
	if v, ok := lookupByCeiling(slot, g, c.level); ok {
		return v, nil
	}
	v, err := query()
	if err != nil {
		var zero V
		return zero, err
	}
	StoreByCeiling(slot, g, c.level, v)
	return v, nil
}

func (cx *Gallery) InboxCountUnder(c *Ceiling) (int, error) {
	return CeilingCached(c, func() (int, error) { return OkErr(cx.InboxCount()) }, &cx.CacheGen, &cx.InboxUnder,
		func() (int, error) { return files.InboxCountUnder(cx.DB, c.RankFilter()) })
}

func (cx *Gallery) FolderTreeUnder(c *Ceiling) ([]files.FolderNode, error) {
	return CeilingCached(c, cx.FolderTree, &cx.CacheGen, &cx.folderTreeUnder,
		func() ([]files.FolderNode, error) { return files.FolderTreeUnder(cx.DB, c.RankFilter()) })
}

func (cx *Gallery) WarmCaches() {
	if cx == nil || cx.DB == nil {
		return
	}
	cx.Ext.Warm(cx)
	cx.VisibleCount()
	cx.InboxCount()
	cx.TagCount()
	cx.CollectionsCount()
}

var processStart = time.Now()

func Open(g GalleryEntry) (*Gallery, error) {
	if dbDir := filepath.Dir(g.DBPath); dbDir != "" && dbDir != "." {
		if err := os.MkdirAll(dbDir, 0o755); err != nil {
			return nil, fmt.Errorf("gallery %q: create db dir: %w", g.Name, err)
		}
	}
	database, err := db.Open(g.DBPath)
	if err != nil {
		return nil, fmt.Errorf("gallery %q: open db: %w", g.Name, err)
	}
	if err := db.Bootstrap(database); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("gallery %q: bootstrap db: %w", g.Name, err)
	}
	if err := respellRelativeRows(database, g.GalleryPath); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("gallery %q: respell relative paths: %w", g.Name, err)
	}
	if _, drawn := files.MediumArtifacts(); drawn {
		if err := os.MkdirAll(g.ThumbnailsPath, 0o755); err != nil {
			_ = database.Close()
			return nil, fmt.Errorf("gallery %q: create thumbnails dir: %w", g.Name, err)
		}
	}
	files.SweepStaleTemps(filepath.Dir(g.DBPath), processStart)
	degraded := false
	if err := files.RootReadable(g.GalleryPath); err != nil {
		logx.Warnf("gallery %q: %v - degraded mode", g.Name, err)
		degraded = true
	}
	cx, err := New(files.Handle{
		Name:           g.Name,
		GalleryPath:    g.GalleryPath,
		ThumbnailsPath: g.ThumbnailsPath,
		DBPath:         g.DBPath,
		DB:             database,
		Bounds:         new(atomic.Pointer[files.Boundary]),
	})
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	cx.Degraded = degraded
	return cx, nil
}

// New wires a gallery around h's open, bootstrapped database, with its
// own tag service.
func New(h files.Handle) (*Gallery, error) {
	generalID, ok, err := tags.CategoryIDByName(h.DB, "general")
	if err == nil && !ok {
		err = sql.ErrNoRows
	}
	if err != nil {
		return nil, fmt.Errorf("gallery %q: resolve general category: %w", h.Name, err)
	}
	cx := &Gallery{
		Handle:            h,
		GeneralCategoryID: generalID,
		state: &state{
			Tallies: search.New(h.DB),
			Cache:   search.NewAdjacencyCache(),
		},
	}
	if extend == nil {
		panic("gallery: not wired: the app calls library.Wire at start")
	}
	cx.Ext = extend(cx)
	cx.TagSvc = tags.New(h.DB, cx.InvalidateCaches)
	cx.RelationsSvc = relations.New(h.DB, cx.TagSvc, cx.InvalidateCaches)
	return cx, nil
}

func (cx *Gallery) Source() search.Source {
	src := search.Source{DB: cx.DB, Tallies: cx.Tallies, Cache: cx.Cache}
	cx.Ext.Source(&src)
	return src
}

// Close leaves cx.DB set: an unjoined WarmCaches may still read it, and a
// closed pool errors where a nil one would panic.
func (cx *Gallery) Close() {
	cx.closed.Store(true)
	cx.bgMu.Lock()
	cx.stopWatcher()
	cx.Ext.Stop(cx)
	cx.bgMu.Unlock()
	cx.Cache.Drop()
	if cx.Tallies != nil {
		cx.Tallies.Invalidate()
	}
	if cx.DB != nil {
		_ = cx.DB.Close()
	}
}

// Closed reports a member an import or a refused rename closed and could
// not reopen: it stays in the set, so the import can be retried or a
// switch can reopen it.
func (cx *Gallery) Closed() bool { return cx.closed.Load() }

// An export streams without the gallery lock, so whatever closes the
// gallery must check exporting first.
func (cx *Gallery) BeginExport()    { cx.exports.Add(1) }
func (cx *Gallery) EndExport()      { cx.exports.Add(-1) }
func (cx *Gallery) exporting() bool { return cx.exports.Load() > 0 }

// ShrinkMemory skips an exporting gallery: the export holds a read
// connection the shrink would wait on for the whole stream.
func (cx *Gallery) ShrinkMemory() error {
	if cx.exporting() {
		return nil
	}
	return cx.DB.ShrinkMemory(context.Background())
}

// Optimize skips an exporting gallery for the reason ShrinkMemory does.
func (cx *Gallery) Optimize() error {
	if cx.exporting() {
		return nil
	}
	return cx.DB.Optimize(context.Background())
}

func (cx *Gallery) ReleaseIdle(idle time.Duration) (dropped bool, err error) {
	dropped = cx.Tallies.ReleaseIdleCountedTags(idle)
	if cx.Ext.ReleaseIdle(idle) {
		dropped = true
	}
	err = cmp.Or(cx.Optimize(), cx.ShrinkMemory())
	cx.Cache.Sweep()
	return dropped, err
}

func (cx *Gallery) exportBusy() error {
	if cx.exporting() {
		return fmt.Errorf("gallery %q is being exported; try again when the export finishes", cx.Name)
	}
	return nil
}

// WatcherRunning exists for other packages' tests.
func (cx *Gallery) WatcherRunning() bool { return cx != nil && cx.watcherCancel != nil }

// startBackground reads watch once; settings is read again at each ingest.
func (cx *Gallery) startBackground(settings func() Background, jm *jobs.Manager) {
	cx.bgMu.Lock()
	defer cx.bgMu.Unlock()
	if cx.Closed() {
		return
	}
	cx.startWatcher(settings, jm)
	cx.Ext.Start(cx)
}

func (cx *Gallery) startWatcher(settings func() Background, jm *jobs.Manager) {
	if !settings().Watch || cx.Degraded || cx.watcherCancel != nil {
		return
	}
	w, err := files.NewWatcher(cx.Handle, jm)
	if err != nil {
		logx.Warnf("gallery %q: watcher start: %v", cx.Name, err)
		return
	}
	w.Settings = func() (int, files.Naming) {
		b := settings()
		return b.MaxFileSizeMB, b.Naming
	}
	w.OnEvent = jm.SetWatcherMessage
	w.OnChange = cx.InvalidateCaches
	w.OnDerived = cx.Ext.Sink(cx.DB)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	cx.watcher = w
	cx.watcherCancel = cancel
	cx.watcherDone = done
	go func() {
		defer close(done)
		if err := w.Run(ctx); err != nil {
			logx.Warnf("gallery %q: watcher stopped: %v", cx.Name, err)
		}
	}()
	logx.Infof("gallery %q: watcher started", cx.Name)
}

// restartWatcher is for a folder handed back; the event filter already
// follows a folder fenced off.
func (cx *Gallery) restartWatcher(settings func() Background, jm *jobs.Manager) {
	cx.bgMu.Lock()
	defer cx.bgMu.Unlock()
	if cx.Closed() {
		return
	}
	cx.stopWatcher()
	cx.startWatcher(settings, jm)
}

func (cx *Gallery) stopWatcher() {
	if cx.watcherCancel == nil {
		return
	}
	cx.watcherCancel()
	<-cx.watcherDone
	cx.watcher = nil
	cx.watcherCancel = nil
	cx.watcherDone = nil
}

// WaitIngests is for a job that suppresses the watcher's ingests: one already
// past its check could otherwise rename a file under the job.
func (cx *Gallery) WaitIngests(ctx context.Context) {
	cx.bgMu.Lock()
	w := cx.watcher
	cx.bgMu.Unlock()
	if w != nil {
		_ = w.WaitIngests(ctx)
	}
}
