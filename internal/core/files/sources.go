package files

import (
	"context"

	"github.com/monbooru/monbooru/internal/core/db"
)

func ImageSHAAndType(q db.RowQuerier, id int64) (sha, fileType string, err error) {
	err = q.QueryRow(`SELECT sha256, file_type FROM images WHERE id = ?`, id).Scan(&sha, &fileType)
	return sha, fileType, err
}

// FileTypes leaves out the ids with no row.
func FileTypes(database *db.DB, ids []int64) (map[int64]string, error) {
	return fileTypes(database, ids, "")
}

func PresentFileTypes(database *db.DB, ids []int64) (map[int64]string, error) {
	return fileTypes(database, ids, "is_missing = 0 AND ")
}

func fileTypes(database *db.DB, ids []int64, filter string) (map[int64]string, error) {
	type typeRow struct {
		id       int64
		fileType string
	}
	types := make(map[int64]string, len(ids))
	err := db.Chunked(ids, 500, func(chunk []int64) error {
		in, args := db.InPlaceholders(chunk)
		rows, err := db.QueryAll(database.Read, db.ScanRow(func(r *typeRow) []any { return []any{&r.id, &r.fileType} }),
			`SELECT id, file_type FROM images WHERE `+filter+`id IN (`+in+`)`, args...)
		if err != nil {
			return err
		}
		for _, r := range rows {
			types[r.id] = r.fileType
		}
		return nil
	})
	return types, err
}

// ImageIDBySHA answers sql.ErrNoRows when no row holds the bytes.
func ImageIDBySHA(q db.RowQuerier, sha string) (int64, error) {
	var id int64
	err := q.QueryRow(`SELECT id FROM images WHERE sha256 = ?`, sha).Scan(&id)
	return id, err
}

// DropSource withdraws a tag source from every image: a tag another source
// also gives stays.
func DropSource(ctx context.Context, h Handle, source string, progress func(processed, total int, message string)) (removed int, err error) {
	ids, err := db.QueryIDs(h.DB.Read,
		`SELECT DISTINCT image_id FROM image_tag_sources WHERE source = ? ORDER BY image_id`, source)
	if err != nil {
		return 0, err
	}
	_, _, err = BackfillWalk(ctx, ids, progress, "removing "+source, "", func(id int64) error {
		_, n, err := h.TagSvc.DropSourceFromImageTags(id, source, nil)
		removed += n
		return err
	})
	return removed, err
}
