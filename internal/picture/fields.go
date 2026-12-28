package picture

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/lookup"
	"github.com/monbooru/monbooru/internal/metadata"
	"github.com/monbooru/monbooru/internal/models"
)

// SetScheduledLookup resets the ladder on an opt-in: a spent one would
// leave nothing to try.
func SetScheduledLookup(database *db.DB, ids []int64, backends []string, on bool) error {
	sets := make([]string, len(backends))
	vals := make([]any, len(backends))
	for i, b := range backends {
		sets[i] = lookup.FlagColumn(b) + " = ?"
		vals[i] = on
	}
	now := time.Now()
	return db.Chunked(ids, 500, func(chunk []int64) error {
		in, args := db.InPlaceholders(chunk)
		return db.InWriteTx(database.Write, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`UPDATE images SET `+strings.Join(sets, ", ")+` WHERE id IN (`+in+`)`, append(append([]any{}, vals...), args...)...); err != nil {
				return err
			}
			if !on {
				return nil
			}
			return lookup.ResetFor(tx, in, args, backends, now)
		})
	})
}

func SetDimensions(ctx context.Context, database *db.DB, id int64, width, height int) error {
	_, err := database.Write.ExecContext(ctx, `UPDATE images SET width = ?, height = ? WHERE id = ?`, width, height, id)
	return err
}

// ReadComicInfo is nil, nil for an archive that carries none.
func ReadComicInfo(path string) (*models.MangaMetadata, error) {
	m, err := OpenManga(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = m.Close() }()
	return metadata.ParseComicInfo(m.Reader())
}

// ApplyReExtract runs in one transaction, so a failure never leaves the
// new source_type over missing metadata. A nil durationSec leaves the
// column alone, as a false rewriteManga leaves manga_metadata; a nil
// manga with it set drops the row.
func ApplyReExtract(ctx context.Context, database *db.DB, imageID int64, sourceType string, durationSec *float64, sd *models.SDMetadata, comfy *models.ComfyUIMetadata, manga *models.MangaMetadata, rewriteManga bool) error {
	tx, err := database.Write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE images SET source_type = ? WHERE id = ?`, sourceType, imageID); err != nil {
		return fmt.Errorf("update source_type: %w", err)
	}
	if durationSec != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE images SET duration_seconds = ? WHERE id = ?`, *durationSec, imageID); err != nil {
			return fmt.Errorf("update duration_seconds: %w", err)
		}
	}
	if err := replaceGenerationMetadata(ctx, tx, imageID, sd, comfy); err != nil {
		return err
	}
	if rewriteManga {
		if _, err := tx.ExecContext(ctx, `DELETE FROM manga_metadata WHERE image_id = ?`, imageID); err != nil {
			return fmt.Errorf("clear manga_metadata: %w", err)
		}
		if manga != nil {
			manga.ImageID = imageID
			if err := insertMangaMeta(tx, manga); err != nil {
				return fmt.Errorf("insert manga_metadata: %w", err)
			}
		}
	}
	return tx.Commit()
}

// RebuildComfyTerms re-derives every workflow's terms, not only the ones
// indexed under an older version.
func RebuildComfyTerms(ctx context.Context, database *db.DB, progress func(processed, total int, message string)) (int, error) {
	if _, err := database.Write.ExecContext(ctx, `UPDATE comfyui_metadata SET terms_version = 0`); err != nil {
		return 0, err
	}
	return BackfillComfyTerms(ctx, database, progress)
}
