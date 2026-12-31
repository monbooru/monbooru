package gallery

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/moncore/webui"
)

const CollectionChunk = 500

// RenameCollection renames the collection whose members are ids, merging it
// into newName's when that one exists. A cancel leaves the members not
// reached under oldName.
func (cx *Gallery) RenameCollection(ctx context.Context, mgr *jobs.Manager, ids []int64, oldName, newName string) (processed int, cancelled bool, err error) {
	// A case-only rename hits the same NOCASE label: merging would delete
	// the very rows it is meant to recase.
	merging := !strings.EqualFold(oldName, newName)
	// Read once before any chunk: the target's own members are never
	// renumbered, so the offset holds for the whole job.
	var posOffset int
	if merging {
		var spelled sql.NullString
		if err := cx.DB.Read.QueryRow(
			`SELECT COALESCE(MAX(position), 0), MIN(name) FROM image_collections WHERE name = ?`, newName,
		).Scan(&posOffset, &spelled); err != nil {
			return 0, false, err
		}
		if spelled.Valid {
			newName = spelled.String
		}
	}
	if err := collections.RenameCollectionRow(cx.DB.Write, oldName, newName); err != nil {
		return 0, false, err
	}
	processed, cancelled, err = jobs.Chunked(ctx, mgr, ids, CollectionChunk, "renaming collection", func(chunk []int64) error {
		return cx.Edit(func(d *db.DB) error {
			return collections.RenameCollectionForImages(d, chunk, oldName, newName, posOffset, merging)
		})
	})
	return processed, cancelled, cmp.Or(err, cx.Edit(func(d *db.DB) error {
		if cancelled || err != nil {
			return collections.SettleCollectionRow(d, oldName, newName)
		}
		return collections.RenameCollectionFindRelations(d, oldName, newName, merging)
	}))
}

// RenameCollectionJob runs RenameCollection as mgr's job. A merge ends on the
// target's name and what it now holds.
func (cx *Gallery) RenameCollectionJob(ctx context.Context, mgr *jobs.Manager, ids []int64, oldName, newName string) {
	_, held, err := collections.CollectionSize(cx.DB, newName)
	if err != nil {
		mgr.Fail(err.Error())
		return
	}
	n, cancelled, err := cx.RenameCollection(ctx, mgr, ids, oldName, newName)
	done := fmt.Sprintf("Renamed collection across %d %s.", n, webui.Plural(n, "image", "images"))
	if err == nil && held > 0 && !strings.EqualFold(oldName, newName) {
		var into string
		into, held, err = collections.CollectionSize(cx.DB, newName)
		done = fmt.Sprintf("Merged %d %s into %s (%d).", n, webui.Plural(n, "image", "images"), into, held)
	}
	mgr.Finish(err, cancelled, fmt.Sprintf("rename cancelled (%d/%d processed)", n, len(ids)), done)
}

// DissolveCollection takes name off ids, its members, and drops its opt-in,
// so a later collection reusing the name starts opted out.
func (cx *Gallery) DissolveCollection(ctx context.Context, mgr *jobs.Manager, ids []int64, name string) (processed int, cancelled bool, err error) {
	processed, cancelled, err = jobs.Chunked(ctx, mgr, ids, CollectionChunk, "removing from collection", func(chunk []int64) error {
		return cx.Edit(func(d *db.DB) error { return collections.RemoveCollectionFromImages(d, chunk, name) })
	})
	if cancelled || err != nil {
		return processed, cancelled, err
	}
	return processed, false, cx.Edit(func(d *db.DB) error { return collections.SetCollectionFindRelations(d, name, false) })
}
