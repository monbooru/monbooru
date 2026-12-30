// Package galleryext holds what monbooru keeps per open gallery, its
// Extension, and the functions that read and write it.
package galleryext

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/counts"
	"github.com/monbooru/monbooru/internal/phash"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/monbooru/internal/searchkeys"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

type monbooruState struct {
	phashGen          atomic.Uint64
	sourceLabelCounts atomic.Pointer[gallery.Stamped[[]picture.SourceLabelCount]]

	phashMissingUnder      atomic.Pointer[gallery.Stamped[map[string]int]]
	sourceLabelCountsUnder atomic.Pointer[gallery.Stamped[map[string][]picture.SourceLabelCount]]

	bkTree *phash.BKTree
	phash  *counts.PhashTally

	mangaReclaim *picture.MangaCacheReclaimer
}

func NewExtension(cx *gallery.Gallery) gallery.Extension {
	return &monbooruState{bkTree: phash.NewBKTree(), phash: counts.NewPhashTally(cx.Tallies)}
}

func own(cx *gallery.Gallery) *monbooruState { return cx.Ext.(*monbooruState) }

func (x *monbooruState) Invalidate() {
	x.phashGen.Add(1)
	x.sourceLabelCounts.Store(nil)
	x.phashMissingUnder.Store(nil)
	x.sourceLabelCountsUnder.Store(nil)
}

func (x *monbooruState) Warm(cx *gallery.Gallery) {
	SourceLabelCounts(cx) //nolint:errcheck
}

func (x *monbooruState) ReleaseIdle(idle time.Duration) bool { return x.bkTree.ReleaseIdle(idle) }

func (x *monbooruState) Start(cx *gallery.Gallery) {
	startMangaReclaim(cx)
	indexWorkflows(cx)
	backfillBirthTimes(cx)
	backfillColors(cx)
}

// Existing libraries get their stored file-creation times from the files
// still on disk. This runs once per gallery open, off the request path, in
// bounded batches; files without a real birth time stay unknown.
func backfillBirthTimes(cx *gallery.Gallery) {
	pending, err := files.BirthTimesPending(cx.DB)
	if err != nil || pending == 0 {
		return
	}
	go func() {
		_, updated, err := files.BackfillBirthTimes(context.Background(), cx.DB, cx.InvalidateCaches)
		if err != nil {
			logx.Warnf("gallery %q: file creation backfill: %v", cx.Name, err)
			return
		}
		logx.Infof("gallery %q: recorded %d file creation %s", cx.Name, updated, webui.Plural(updated, "time", "times"))
	}()
}

// Existing libraries derive colour buckets from their current thumbnails.
// This runs once per gallery open, off the request path, in bounded batches.
func backfillColors(cx *gallery.Gallery) {
	pending, err := picture.ColorsPending(cx.DB)
	if err != nil || pending == 0 {
		return
	}
	go func() {
		_, updated, err := picture.BackfillColors(context.Background(), cx.DB, cx.ThumbnailsPath, cx.InvalidateCaches)
		if err != nil {
			logx.Warnf("gallery %q: colour backfill: %v", cx.Name, err)
			return
		}
		logx.Infof("gallery %q: recorded %d colour %s", cx.Name, updated, webui.Plural(updated, "bucket", "buckets"))
	}()
}

func (x *monbooruState) Stop(cx *gallery.Gallery) { stopMangaReclaim(cx) }

func (x *monbooruState) Sink(database *db.DB) files.DerivedSink {
	return phash.PhashSink(database, x.bkTree)
}

func (x *monbooruState) Source(src *search.Source) { src.Ext = searchkeys.AppExt{Tree: x.bkTree} }

func SetScheduledLookup(cx *gallery.Gallery, ids []int64, backends []string, on bool) error {
	defer cx.InvalidateCaches()
	return picture.SetScheduledLookup(cx.DB, ids, backends, on)
}

func SetDimensions(ctx context.Context, cx *gallery.Gallery, id int64, width, height int) error {
	defer cx.InvalidateCaches()
	return picture.SetDimensions(ctx, cx.DB, id, width, height)
}

// RecomputePhash also feeds the index and drops the missing-phash counts.
func RecomputePhash(ctx context.Context, cx *gallery.Gallery, id int64) (int64, error) {
	h, err := picture.RecomputeAndStorePhash(ctx, cx.DB, id, cx.ThumbnailsPath)
	if err != nil {
		return 0, err
	}
	cx.Ext.Sink(cx.DB).Stored(id, &h)
	invalidatePhashMissing(cx)
	return h, nil
}

// BackfillPhashes leaves the index to rebuild on its next use, against the
// fully hashed table.
func BackfillPhashes(ctx context.Context, cx *gallery.Gallery, progress phash.PhashBackfillProgress) (processed, updated int, err error) {
	tree := own(cx).bkTree
	defer func() {
		tree.Reset()
		invalidatePhashMissing(cx)
	}()
	return phash.BackfillPhashes(ctx, cx.DB, tree, cx.ThumbnailsPath, progress)
}

// FindPairs also stores the phashes it computes, so it drops the
// missing-phash counts.
func FindPairs(ctx context.Context, cx *gallery.Gallery, opts relations.FindPairsOptions, progress relations.FindPairsProgress) (int, error) {
	defer invalidatePhashMissing(cx)
	opts.ThumbnailsPath = cx.ThumbnailsPath
	opts.VisibleCount = cx.VisibleCount
	return phash.FindPairs(ctx, cx.DB, own(cx).bkTree, opts, progress)
}

func SourceLabelCounts(cx *gallery.Gallery) ([]picture.SourceLabelCount, error) {
	return gallery.CachedValue(&cx.CacheGen, &own(cx).sourceLabelCounts, func() ([]picture.SourceLabelCount, error) {
		return picture.SourceLabelCountsUnderQuery(cx.DB, 25, item.RankCeiling{})
	})
}

func PhashMissingUnder(cx *gallery.Gallery, c *gallery.Ceiling) (int, error) {
	x := own(cx)
	return gallery.CeilingCached(c,
		func() (int, error) { return gallery.OkErr(x.phash.PhashMissing()) },
		&x.phashGen, &x.phashMissingUnder,
		func() (int, error) { return picture.PhashMissingUnder(cx.DB, c.RankFilter()) })
}

// invalidatePhashMissing is for phash writes: they move no image in or out
// of the folder tree or the tag counts.
func invalidatePhashMissing(cx *gallery.Gallery) {
	x := own(cx)
	x.phashGen.Add(1)
	x.phash.InvalidatePhashMissing()
	x.phashMissingUnder.Store(nil)
	cx.Cache.Drop()
}

func SourceLabelCountsUnder(cx *gallery.Gallery, c *gallery.Ceiling) ([]picture.SourceLabelCount, error) {
	return gallery.CeilingCached(c, func() ([]picture.SourceLabelCount, error) { return SourceLabelCounts(cx) }, &cx.CacheGen, &own(cx).sourceLabelCountsUnder,
		func() ([]picture.SourceLabelCount, error) {
			return picture.SourceLabelCountsUnderQuery(cx.DB, 25, c.RankFilter())
		})
}

func mangaCacheDir(cx *gallery.Gallery) string {
	return picture.MangaCacheDir(cx.ThumbnailsPath)
}

// ReclaimerRunning exists for other packages' tests.
func ReclaimerRunning(cx *gallery.Gallery) bool { return cx != nil && own(cx).mangaReclaim != nil }

func indexWorkflows(cx *gallery.Gallery) {
	pending, err := picture.ComfyTermsPending(cx.DB)
	if err != nil || pending == 0 {
		return
	}
	go func() {
		indexed, err := picture.BackfillComfyTerms(context.Background(), cx.DB, nil)
		if indexed > 0 {
			cx.InvalidateCaches()
		}
		if err != nil {
			logx.Warnf("gallery %q: workflow index: %v", cx.Name, err)
			return
		}
		logx.Infof("gallery %q: indexed %d %s", cx.Name, indexed, webui.Plural(indexed, "workflow", "workflows"))
	}()
}

func startMangaReclaim(cx *gallery.Gallery) {
	x := own(cx)
	if x.mangaReclaim != nil {
		return
	}
	r := picture.NewMangaCacheReclaimer(mangaCacheDir(cx))
	r.Start(context.Background())
	x.mangaReclaim = r
}

func stopMangaReclaim(cx *gallery.Gallery) {
	x := own(cx)
	if x.mangaReclaim == nil {
		return
	}
	x.mangaReclaim.Stop()
	x.mangaReclaim = nil
}
