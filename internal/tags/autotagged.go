// Package tags stamps auto_tagged_at on the images monbooru's taggers read,
// and names the tag origins of its own.
package tags

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/monbooru/monwire/loader"
)

// StampAutoTaggedAt stamps auto_tagged_at on an image a tagger read.
func StampAutoTaggedAt(tx *sql.Tx, imageID int64, stamp string) error {
	if _, err := tx.Exec(`UPDATE images SET auto_tagged_at = ? WHERE id = ?`, stamp, imageID); err != nil {
		return fmt.Errorf("stamp auto_tagged_at on image %d: %w", imageID, err)
	}
	return nil
}

func OriginName(origin string) string {
	if strings.EqualFold(origin, loader.SourcePTR) {
		return "the Public Tag Repository"
	}
	return ""
}
