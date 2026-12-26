// Package library holds what monbooru keeps per open gallery, its
// Extension, and the functions that read and write it.
package library

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	coregallery "github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	corerelations "github.com/monbooru/monbooru/internal/core/relations"
	coresearch "github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/counts"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/relations"
	"github.com/monbooru/monbooru/internal/search"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

// monbooruState is what monbooru keeps per open gallery beside the
// library's state.
type monbooruState struct {
	phashGen          atomic.Uint64
	sourceLabelCounts atomic.Pointer[coregallery.Stamped[[]gallery.SourceLabelCount]]

	phashMissingUnder      atomic.Pointer[coregallery.Stamped[map[string]int]]
	sourceLabelCountsUnder atomic.Pointer[coregallery.Stamped[map[string][]gallery.SourceLabelCount]]

	bkTree *relations.BKTree
	phash  *counts.PhashTally

	mangaReclaim *gallery.MangaCacheReclaimer
}

// NewExtension builds what monbooru keeps per open gallery.
func NewExtension(cx *coregallery.Gallery) coregallery.Extension {
	return &monbooruState{bkTree: relations.NewBKTree(), phash: counts.NewPhashTally(cx.Tallies)}
}

func own(cx *coregallery.Gallery) *monbooruState { return cx.Ext.(*monbooruState) }

func (x *monbooruState) Invalidate() {
	x.phashGen.Add(1)
	x.sourceLabelCounts.Store(nil)
	x.phashMissingUnder.Store(nil)
	x.sourceLabelCountsUnder.Store(nil)
}

func (x *monbooruState) Warm(cx *coregallery.Gallery) {
	SourceLabelCounts(cx) //nolint:errcheck
}

func (x *monbooruState) ReleaseIdle(idle time.Duration) bool { return x.bkTree.ReleaseIdle(idle) }

func (x *monbooruState) Start(cx *coregallery.Gallery) {
	startMangaReclaim(cx)
	indexWorkflows(cx)
}

func (x *monbooruState) Stop(cx *coregallery.Gallery) { stopMangaReclaim(cx) }

func (x *monbooruState) Sink(database *db.DB) files.DerivedSink {
	return relations.PhashSink(database, x.bkTree)
}

func (x *monbooruState) Source(src *coresearch.Source) { src.Ext = search.AppExt{Tree: x.bkTree} }

func SetScheduledLookup(cx *coregallery.Gallery, ids []int64, backends []string, on bool) error {
	defer cx.InvalidateCaches()
	return gallery.SetScheduledLookup(cx.DB, ids, backends, on)
}

func SetDimensions(ctx context.Context, cx *coregallery.Gallery, id int64, width, height int) error {
	defer cx.InvalidateCaches()
	return gallery.SetDimensions(ctx, cx.DB, id, width, height)
}

// RecomputePhash also feeds the index and drops the missing-phash counts.
func RecomputePhash(ctx context.Context, cx *coregallery.Gallery, id int64) (int64, error) {
	h, err := gallery.RecomputeAndStorePhash(ctx, cx.DB, id, cx.ThumbnailsPath)
	if err != nil {
		return 0, err
	}
	cx.Ext.Sink(cx.DB).Stored(id, &h)
	invalidatePhashMissing(cx)
	return h, nil
}

// BackfillPhashes leaves the index to rebuild on its next use, against the
// fully hashed table.
func BackfillPhashes(ctx context.Context, cx *coregallery.Gallery, progress relations.PhashBackfillProgress) (processed, updated int, err error) {
	tree := own(cx).bkTree
	defer func() {
		if tree != nil {
			tree.Reset()
		}
		invalidatePhashMissing(cx)
	}()
	return relations.BackfillPhashes(ctx, cx.DB, tree, cx.ThumbnailsPath, progress)
}

// FindPairs also stores the phashes it computes, so it drops the
// missing-phash counts.
func FindPairs(ctx context.Context, cx *coregallery.Gallery, opts corerelations.FindPairsOptions, progress corerelations.FindPairsProgress) (int, error) {
	defer invalidatePhashMissing(cx)
	opts.ThumbnailsPath = cx.ThumbnailsPath
	opts.VisibleCount = cx.VisibleCount
	return relations.FindPairs(ctx, cx.DB, own(cx).bkTree, opts, progress)
}

func SourceLabelCounts(cx *coregallery.Gallery) ([]gallery.SourceLabelCount, error) {
	return coregallery.CachedValue(&cx.CacheGen, &own(cx).sourceLabelCounts, func() ([]gallery.SourceLabelCount, error) {
		return gallery.SourceLabelCountsUnderQuery(cx.DB, 25, item.RankCeiling{})
	})
}

func PhashMissingUnder(cx *coregallery.Gallery, c *coregallery.Ceiling) (int, error) {
	x := own(cx)
	return coregallery.CeilingCached(c,
		func() (int, error) { return coregallery.OkErr(x.phash.PhashMissing()) },
		&x.phashGen, &x.phashMissingUnder,
		func() (int, error) { return gallery.PhashMissingUnder(cx.DB, c.RankFilter()) })
}

// invalidatePhashMissing is for phash writes: they move no image in or out
// of the folder tree or the tag counts.
func invalidatePhashMissing(cx *coregallery.Gallery) {
	if cx == nil {
		return
	}
	x := own(cx)
	x.phashGen.Add(1)
	x.phash.InvalidatePhashMissing()
	x.phashMissingUnder.Store(nil)
	cx.Cache.Drop()
}

func SourceLabelCountsUnder(cx *coregallery.Gallery, c *coregallery.Ceiling) ([]gallery.SourceLabelCount, error) {
	return coregallery.CeilingCached(c, func() ([]gallery.SourceLabelCount, error) { return SourceLabelCounts(cx) }, &cx.CacheGen, &own(cx).sourceLabelCountsUnder,
		func() ([]gallery.SourceLabelCount, error) {
			return gallery.SourceLabelCountsUnderQuery(cx.DB, 25, c.RankFilter())
		})
}

func mangaCacheDir(cx *coregallery.Gallery) string {
	if cx == nil {
		return ""
	}
	return gallery.MangaCacheDir(cx.ThumbnailsPath)
}

// ReclaimerRunning exists for other packages' tests.
func ReclaimerRunning(cx *coregallery.Gallery) bool { return cx != nil && own(cx).mangaReclaim != nil }

func indexWorkflows(cx *coregallery.Gallery) {
	if cx.DB == nil {
		return
	}
	pending, err := gallery.ComfyTermsPending(cx.DB)
	if err != nil || pending == 0 {
		return
	}
	go func() {
		indexed, err := gallery.BackfillComfyTerms(context.Background(), cx.DB, nil)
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

func startMangaReclaim(cx *coregallery.Gallery) {
	x := own(cx)
	if x.mangaReclaim != nil {
		return
	}
	r := gallery.NewMangaCacheReclaimer(mangaCacheDir(cx))
	r.Start(context.Background())
	x.mangaReclaim = r
}

func stopMangaReclaim(cx *coregallery.Gallery) {
	x := own(cx)
	if x.mangaReclaim == nil {
		return
	}
	x.mangaReclaim.Stop()
	x.mangaReclaim = nil
}
