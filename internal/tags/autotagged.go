// Package tags stamps auto_tagged_at on the images monbooru's taggers read.
package tags

import (
	"database/sql"
	"fmt"
)

// StampAutoTaggedAt stamps auto_tagged_at on an image a tagger read.
func StampAutoTaggedAt(tx *sql.Tx, imageID int64, stamp string) error {
	if _, err := tx.Exec(`UPDATE images SET auto_tagged_at = ? WHERE id = ?`, stamp, imageID); err != nil {
		return fmt.Errorf("stamp auto_tagged_at on image %d: %w", imageID, err)
	}
	return nil
}
