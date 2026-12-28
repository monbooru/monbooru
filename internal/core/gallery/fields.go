package gallery

import (
	"context"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/item"
)

// These fields feed a filter or a cached count, so each write drops the
// caches.

func (cx *Gallery) ToggleFlag(id int64, flag item.ImageFlag) (bool, error) {
	on, err := item.ToggleFlag(cx.DB, id, flag)
	if err == nil {
		cx.InvalidateCaches()
	}
	return on, err
}

func (cx *Gallery) ToggleFlags(ids []int64, flag item.ImageFlag) error {
	defer cx.InvalidateCaches()
	return item.ToggleFlags(cx.DB, ids, flag)
}

func (cx *Gallery) SetFlag(ids []int64, flag item.ImageFlag, on bool) error {
	defer cx.InvalidateCaches()
	return item.SetFlag(cx.DB, ids, flag, on)
}

// SetPluginData drops the caches once, however many images it writes.
func (cx *Gallery) SetPluginData(plugin, key string, values map[int64]item.DataValue) (written int, err error) {
	defer cx.InvalidateCaches()
	return item.SetPluginData(cx.DB, plugin, key, values)
}

// Edit runs one of the gallery package's writes on this gallery's database
// and drops the caches after it, whatever it returned: a write that failed
// half-way may still have changed rows.
func (cx *Gallery) Edit(write func(*db.DB) error) error {
	defer cx.InvalidateCaches()
	return write(cx.DB)
}

// StoreMD5 drops the caches only when it stored a digest: the image page
// asks on every view of a file it cannot read.
func (cx *Gallery) StoreMD5(ctx context.Context, id int64) (string, error) {
	sum, err := files.ComputeAndStoreMD5(ctx, cx.DB, id)
	if err == nil {
		cx.InvalidateCaches()
	}
	return sum, err
}

func (cx *Gallery) BackfillMD5s(ctx context.Context, progress files.MD5BackfillProgress) (processed, updated int, err error) {
	defer cx.InvalidateCaches()
	return files.BackfillMD5s(ctx, cx.DB, progress)
}

// NameFacts drops the caches only when it stored a digest: the name
// preview runs it on every keystroke.
func (cx *Gallery) NameFacts(ctx context.Context, id, md5Cap int64, tmpls ...*files.NameTemplate) (files.NameFacts, error) {
	f, stored, err := files.LoadNameFacts(ctx, cx.DB, cx.Name, id, md5Cap, tmpls...)
	if stored {
		cx.InvalidateCaches()
	}
	return f, err
}

func (cx *Gallery) StampUploadBatch(ids []int64, token int64) error {
	defer cx.InvalidateCaches()
	return item.StampUploadBatch(cx.DB, ids, token)
}

// ReplaceFile also feeds the index the new file's derived value.
func (cx *Gallery) ReplaceFile(id int64, staged, sha, md5, fileType string) error {
	defer cx.InvalidateCaches()
	derived, err := files.ApplyReplacedFile(cx.Handle, id, staged, sha, md5, fileType)
	if err != nil {
		return err
	}
	cx.Ext.Sink(cx.DB).Stored(id, derived)
	return nil
}

// ReadPlaceholder also feeds the index the file's derived value.
func (cx *Gallery) ReadPlaceholder(id int64, path string) error {
	defer cx.InvalidateCaches()
	derived, err := files.ReadPlaceholder(cx.Handle, path)
	if err != nil {
		return err
	}
	cx.Ext.Sink(cx.DB).Stored(id, derived)
	return nil
}

func (cx *Gallery) PlaceImage(id int64, folder, name *string) (*files.MoveImageResult, error) {
	defer cx.InvalidateCaches()
	return files.PlaceImage(cx.DB, cx.Boundary(), id, folder, name)
}
