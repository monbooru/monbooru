package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/moncore/logx"
)

// PruneOrphanThumbnails fails the sweep on a failed id read: a partial set
// would make live thumbnails look orphaned.
func PruneOrphanThumbnails(ctx context.Context, database *db.DB, thumbnailsPath string, progress func(done, total int)) (removed, processed, total int, err error) {
	art, drawn := MediumArtifacts()
	if !drawn {
		return 0, 0, 0, nil
	}
	entries, err := os.ReadDir(thumbnailsPath)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("read thumbnails dir: %w", err)
	}
	cacheDirs := art.CacheDirs(thumbnailsPath)
	caches := make([][]os.DirEntry, len(cacheDirs))
	total = len(entries)
	for i, dir := range cacheDirs {
		caches[i], _ = os.ReadDir(dir)
		total += len(caches[i])
	}
	ids, err := db.QueryIDsContext(ctx, database.Read, `SELECT id FROM images`)
	if err != nil {
		return 0, 0, total, err
	}
	known := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		known[id] = struct{}{}
	}
	report := func(done int) {
		if progress != nil {
			progress(done, total)
		}
	}
	report(0)
	for i, e := range entries {
		if ctx.Err() != nil {
			return removed, processed, total, nil
		}
		if (i+1)%50 == 0 {
			report(i + 1)
		}
		if e.IsDir() {
			continue
		}
		processed++
		id, ok := art.ArtifactOwner(e.Name())
		if !ok {
			continue
		}
		if _, held := known[id]; held {
			continue
		}
		if err := os.Remove(filepath.Join(thumbnailsPath, e.Name())); err == nil {
			removed++
		}
	}
	done := len(entries)
	for d, dir := range cacheDirs {
		for _, e := range caches[d] {
			if ctx.Err() != nil {
				return removed, processed, total, nil
			}
			if done++; done%50 == 0 {
				report(done)
			}
			if !e.IsDir() {
				continue
			}
			processed++
			id, err := strconv.ParseInt(e.Name(), 10, 64)
			if err != nil {
				continue
			}
			if _, held := known[id]; held {
				continue
			}
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err == nil {
				removed++
			}
		}
	}
	// The sweep holds the job lane, so no scratch folder is in use.
	dataDir := filepath.Dir(thumbnailsPath)
	siblings, _ := os.ReadDir(dataDir)
	scratch := art.ScratchPrefixes()
	for _, e := range siblings {
		if e.IsDir() && slices.ContainsFunc(scratch, func(p string) bool { return strings.HasPrefix(e.Name(), p) }) {
			if err := os.RemoveAll(filepath.Join(dataDir, e.Name())); err == nil {
				removed++
			}
		}
	}
	report(total)
	return removed, processed, total, nil
}

var staleTempPrefixes = []string{"export-", "import-", "merge-", "thumbnails-import-"}

func SweepStaleTemps(dataDir string, before time.Time) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !slices.ContainsFunc(staleTempPrefixes, func(p string) bool { return strings.HasPrefix(e.Name(), p) }) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(before) {
			continue
		}
		path := filepath.Join(dataDir, e.Name())
		if err := os.RemoveAll(path); err != nil {
			logx.Warnf("remove stale temp %q: %v", path, err)
			continue
		}
		logx.Infof("removed stale temp %q", path)
	}
}
