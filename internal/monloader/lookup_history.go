package monloader

import (
	"context"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/lookup"
	"github.com/monbooru/moncore/logx"
)

// Comfortably past a real backlog, so a busy queue is never mistaken for
// a lost callback.
const lookupGrace = 6 * time.Hour

// The rows are marked before the call, since monloader's callback can land
// before its answer. A history failure is only logged.
func (l *Link) EnqueueLookup(ctx context.Context, cx *gallery.Gallery, imageID int64, backend, md5, sha256 string, background, budgeted bool) error {
	backends, now := lookup.Backends(backend), time.Now()
	logged := func(err error) {
		if err != nil {
			logx.Warnf("lookup history for image %d: %v", imageID, err)
		}
	}
	logged(cx.Edit(func(d *db.DB) error { return lookup.Enqueued(d, imageID, backends, 0, now) }))
	jobID, err := l.enqueueHashLookup(ctx, imageID, cx.Name, backend, md5, sha256, background, budgeted)
	if err != nil {
		logged(cx.Edit(func(d *db.DB) error { return lookup.Refused(d, imageID, backends, now) }))
		return err
	}
	logged(cx.Edit(func(d *db.DB) error { return lookup.Accepted(d, imageID, backends, jobID, time.Now()) }))
	return nil
}

// Never from a render path: a monloader round trip there would spend the
// page's latency budget on a link that may be down.
func (l *Link) reconcileLookups(ctx context.Context, cx *gallery.Gallery) (resolved, inconclusive int) {
	waiting, err := lookup.Waiting(cx.DB, time.Now().Add(-lookupGrace))
	if err != nil {
		logx.Warnf("lookup reconcile %q: %v", cx.Name, err)
		return 0, 0
	}
	for _, f := range waiting {
		if ctx.Err() != nil {
			return resolved, inconclusive
		}
		result, ok := l.jobOutcome(ctx, f.JobID)
		if !ok {
			continue
		}
		if result == "" {
			// Evidence about the plumbing, not the image: the ladder
			// stays and the row is due now.
			inconclusive++
			result = lookup.ResultError
		}
		if err := cx.Edit(func(d *db.DB) error { return lookup.Record(d, f.ImageID, f.Backend, result, 0, time.Now()) }); err != nil {
			logx.Warnf("lookup reconcile %q image %d: %v", cx.Name, f.ImageID, err)
			continue
		}
		resolved++
	}
	return resolved, inconclusive
}

func (l *Link) ReconcileAll(galleries []*gallery.Gallery) {
	if !l.Usable() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, cx := range galleries {
		l.reconcileLookups(ctx, cx)
	}
}
