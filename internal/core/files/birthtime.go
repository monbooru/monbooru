package files

import (
	"context"

	"github.com/monbooru/monbooru/internal/core/db"
)

// BirthTime returns the file's creation time as Unix seconds and nanoseconds.
// ok is false when the platform or filesystem does not report a real birth
// time; callers must not substitute the modification time.
func BirthTime(path string) (unix, nsec int64, ok bool) {
	unix, nsec, ok = birthTime(path)
	if !ok || unix == 0 && nsec == 0 {
		return 0, 0, false
	}
	return unix, nsec, true
}

// BirthTimesPending counts canonical files whose creation time has not been
// recorded yet.
func BirthTimesPending(database *db.DB) (int, error) {
	var n int
	err := database.Read.QueryRow(
		`SELECT COUNT(*) FROM image_paths ip JOIN images i ON i.id = ip.image_id
		  WHERE ip.is_canonical = 1 AND i.is_missing = 0 AND ip.created_unix = 0`,
	).Scan(&n)
	return n, err
}

// BackfillBirthTimes reads the canonical files' birth times, leaving unknown
// values at zero. Batches keep memory bounded; the caller can run it off the
// request path.
func BackfillBirthTimes(ctx context.Context, database *db.DB, onUpdated func()) (processed, updated int, err error) {
	const batchSize = 500
	var after int64
	for {
		if ctx.Err() != nil {
			return processed, updated, ctx.Err()
		}
		type pendingPath struct {
			id   int64
			path string
		}
		rows, err := db.QueryAll(database.Read, db.ScanRow(func(p *pendingPath) []any {
			return []any{&p.id, &p.path}
		}), `SELECT ip.id, ip.path FROM image_paths ip JOIN images i ON i.id = ip.image_id
		       WHERE ip.is_canonical = 1 AND i.is_missing = 0 AND ip.created_unix = 0 AND ip.id > ?
		       ORDER BY ip.id LIMIT ?`, after, batchSize)
		if err != nil {
			return processed, updated, err
		}
		if len(rows) == 0 {
			return processed, updated, nil
		}
		batchUpdated := 0
		for _, row := range rows {
			if ctx.Err() != nil {
				return processed, updated, ctx.Err()
			}
			after = row.id
			processed++
			unix, nsec, ok := BirthTime(row.path)
			if !ok {
				continue
			}
			res, err := database.Write.ExecContext(ctx,
				`UPDATE image_paths SET created_unix = ?, created_nsec = ? WHERE id = ? AND created_unix = 0`,
				unix, nsec, row.id,
			)
			if err != nil {
				return processed, updated, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				updated++
				batchUpdated++
			}
		}
		if batchUpdated > 0 && onUpdated != nil {
			onUpdated()
		}
		if len(rows) < batchSize {
			return processed, updated, nil
		}
	}
}
