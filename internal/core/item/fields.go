package item

import (
	"database/sql"

	"github.com/monbooru/monbooru/internal/core/db"
)

type ImageFlag string

const (
	FlagFavorited ImageFlag = "is_favorited"
	FlagInbox     ImageFlag = "is_inbox"
)

// ToggleFlag reports the new value; sql.ErrNoRows for an unknown id.
func ToggleFlag(database *db.DB, id int64, flag ImageFlag) (bool, error) {
	col := string(flag)
	var v int
	err := database.Write.QueryRow(`UPDATE images SET `+col+` = 1 - `+col+` WHERE id = ? RETURNING `+col, id).Scan(&v)
	return v == 1, err
}

func ToggleFlags(database *db.DB, ids []int64, flag ImageFlag) error {
	col := string(flag)
	return db.Chunked(ids, 500, func(chunk []int64) error {
		in, args := db.InPlaceholders(chunk)
		_, err := database.Write.Exec(`UPDATE images SET `+col+` = 1 - `+col+` WHERE id IN (`+in+`)`, args...)
		return err
	})
}

func SetFlag(database *db.DB, ids []int64, flag ImageFlag, on bool) error {
	return db.Chunked(ids, 500, func(chunk []int64) error {
		in, args := db.InPlaceholders(chunk)
		_, err := database.Write.Exec(`UPDATE images SET `+string(flag)+` = ? WHERE id IN (`+in+`)`, append([]any{on}, args...)...)
		return err
	})
}

// SetNote reports sql.ErrNoRows for an unknown id.
func SetNote(database *db.DB, id int64, note string) error {
	res, err := database.Write.Exec(`UPDATE images SET note = ? WHERE id = ?`, note, id)
	return RequireAffected(res, err, sql.ErrNoRows)
}

// SetReadPage clears the position for page 0.
func SetReadPage(database *db.DB, id int64, page int) error {
	var value any
	if page > 0 {
		value = page
	}
	_, err := database.Write.Exec(`UPDATE images SET last_read_page = ? WHERE id = ?`, value, id)
	return err
}

// StampUploadBatch marks one upload's rows so the inbox shows them as one
// cluster.
func StampUploadBatch(database *db.DB, ids []int64, token int64) error {
	return db.Chunked(ids, 500, func(chunk []int64) error {
		in, args := db.InPlaceholders(chunk)
		_, err := database.Write.Exec(`UPDATE images SET upload_batch = ? WHERE id IN (`+in+`)`, append([]any{token}, args...)...)
		return err
	})
}
