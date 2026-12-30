package files

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/moncore/logx"
)

// ApplyReplacedFile commits the row before the staged file renames into
// place, so the watcher finds a sha the DB already carries. stagedPath,
// and the backup beside it, must lie outside the watched tree.
func ApplyReplacedFile(h Handle, imageID int64, stagedPath, newSHA, newMD5, newType string) (*int64, error) {
	database, b := h.DB, h.Boundary()
	galleryPath := b.Root()
	var oldPath string
	var old Facts
	if err := database.Read.QueryRow(
		`SELECT canonical_path, width, height FROM images WHERE id = ?`, imageID,
	).Scan(&oldPath, &old.Width, &old.Height); err != nil {
		return nil, fmt.Errorf("load image %d: %w", imageID, err)
	}
	if !NamedInside(galleryPath, oldPath) {
		return nil, fmt.Errorf("refusing to replace %q outside gallery root %q", oldPath, galleryPath)
	}
	if err := b.Check(oldPath); err != nil {
		return nil, fmt.Errorf("refusing to replace image %d: %w", imageID, err)
	}

	fi, err := os.Stat(stagedPath)
	if err != nil {
		return nil, fmt.Errorf("stat staged file: %w", err)
	}
	created, createdNano, _ := BirthTime(stagedPath)
	// newType comes from the client's filename; the bytes decide.
	if actual, magicErr := RegisteredMedium().Sniff(stagedPath); magicErr == nil {
		newType = actual
	}
	facts, _ := RegisteredMedium().Probe(stagedPath, newType, "replace")

	newPath := oldPath
	if newExt := item.ExtForFileType(newType); newExt != "" && item.ExtFileType(oldPath) != newType {
		stem := filepath.Base(oldPath)
		stem = stem[:len(stem)-len(filepath.Ext(stem))]
		if newPath, err = CreateUnique(filepath.Dir(oldPath), stem+newExt); err != nil {
			return nil, fmt.Errorf("reserve the new name: %w", err)
		}
		if err := b.Check(newPath); err != nil {
			_ = os.Remove(newPath)
			return nil, fmt.Errorf("refusing to replace image %d: %w", imageID, err)
		}
		if err := refuseAliasCollision(database, imageID, newPath); err != nil {
			_ = os.Remove(newPath)
			return nil, fmt.Errorf("refusing to replace image %d: %w", imageID, err)
		}
	}
	dropReservation := func() {
		if newPath != oldPath {
			_ = os.Remove(newPath)
		}
	}

	backupPath := stagedPath + ".old"
	hadOld := true
	if err := MoveIntoPlace(oldPath, backupPath); errors.Is(err, fs.ErrNotExist) {
		hadOld = false
	} else if err != nil {
		dropReservation()
		return nil, fmt.Errorf("move old file aside: %w", err)
	}

	commit := func(tx *sql.Tx) error {
		// The derived value and the auto-tag stamp go with the old bytes: the
		// backfill and the nightly auto-tag revisit a NULL, never a stale one.
		if _, err := tx.Exec(
			`UPDATE images SET sha256 = ?, md5 = ?, canonical_path = ?, file_type = ?, file_size = ?,
			        width = ?, height = ?, source_type = ?, phash = NULL, color_bucket = NULL, auto_tagged_at = NULL WHERE id = ?`,
			newSHA, newMD5, newPath, newType, fi.Size(), facts.Width, facts.Height, facts.SourceType, imageID,
		); err != nil {
			return fmt.Errorf("update images row: %w", err)
		}
		if err := rewroteBytesTx(tx, imageID, true, facts); err != nil {
			return err
		}
		if _, err := tx.Exec(
			`UPDATE image_paths SET path = ?, mtime_unix = ?, mtime_nsec = ?, created_unix = ?, created_nsec = ? WHERE image_id = ? AND is_canonical = 1`,
			newPath, fi.ModTime().Unix(), fi.ModTime().UnixNano(), created, createdNano, imageID,
		); err != nil {
			return fmt.Errorf("update canonical path: %w", err)
		}
		return RegisteredMedium().OnReplaced(tx, imageID, old, facts)
	}
	if err := db.InWriteTx(database.Write, commit); err != nil {
		dropReservation()
		if hadOld {
			if rbErr := MoveIntoPlace(backupPath, oldPath); rbErr != nil {
				logx.Warnf("replace: restore of %q failed after aborted swap: %v", oldPath, rbErr)
			}
		}
		return nil, err
	}

	// The staged file is a 0600 os.CreateTemp, and the rename would carry
	// that mode into the gallery.
	if err := os.Chmod(stagedPath, 0o644); err != nil {
		logx.Warnf("replace: chmod staged file %q: %v", stagedPath, err)
	}
	if err := MoveIntoPlace(stagedPath, newPath); err != nil {
		PutOldFileBack(database, galleryPath, imageID, oldPath, newPath, backupPath, hadOld)
		return nil, fmt.Errorf("place replaced file: %w", err)
	}
	if fi, statErr := os.Stat(newPath); statErr == nil {
		created, createdNano, _ := BirthTime(newPath)
		if _, err := database.Write.Exec(
			`UPDATE image_paths SET mtime_unix = ?, mtime_nsec = ?, created_unix = ?, created_nsec = ? WHERE image_id = ? AND is_canonical = 1`,
			fi.ModTime().Unix(), fi.ModTime().UnixNano(), created, createdNano, imageID,
		); err != nil {
			logx.Warnf("replace: refresh path timestamps for image %d: %v", imageID, err)
		}
	}
	if err := os.Remove(backupPath); err != nil && !os.IsNotExist(err) {
		logx.Warnf("replace: removing backup %q: %v", backupPath, err)
	}

	stored := RegisteredMedium().Derive(h, newPath, imageID, newType, "replace", false)
	logx.Infof("replace: image id=%d now %q (sha %s)", imageID, newPath, newSHA)
	return stored, nil
}

// The committed row names bytes that never landed. With the old file back
// where the row points, the watcher or the next sync re-derives the row
// from it, tags kept, rather than both versions being lost.
func PutOldFileBack(database *db.DB, galleryPath string, imageID int64, oldPath, newPath, backupPath string, hadOld bool) {
	if newPath != oldPath {
		if err := db.InWriteTx(database.Write, func(tx *sql.Tx) error {
			// No mtime: the row names the new bytes, so the old file must be hashed.
			return RepointCanonical(tx, imageID, oldPath, FolderPath(galleryPath, oldPath), newPath, 0, 0)
		}); err != nil {
			logx.Warnf("replace: pointing image %d back at %q: %v", imageID, oldPath, err)
		}
		if err := os.Remove(newPath); err != nil && !os.IsNotExist(err) {
			logx.Warnf("replace: removing reservation %q: %v", newPath, err)
		}
	}
	if !hadOld {
		return
	}
	if err := MoveIntoPlace(backupPath, oldPath); err != nil {
		logx.Warnf("replace: putting %q back after a failed placement: %v", oldPath, err)
	}
}

// MoveIntoPlace copies across devices (the data and gallery mounts, a
// linked folder). A source that cannot go undoes the copy: a file in two
// places is worse than one not moved.
func MoveIntoPlace(src, dst string) error {
	err := os.Rename(src, dst)
	if err == nil {
		return nil
	}
	// Only across devices: a copy that succeeds where the rename failed turns an
	// atomic move into a copy plus an unlink.
	if !crossDevice(err) {
		return err
	}
	if err := CopyFileContents(src, dst); err != nil {
		return err
	}
	if err := os.Remove(src); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}

func CopyFileContents(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

func rewroteBytesTx(tx *sql.Tx, imageID int64, newBytes bool, f Facts) error {
	if _, err := SetMissingTx(tx, []int64{imageID}, false); err != nil {
		return fmt.Errorf("mark row present: %w", err)
	}
	if newBytes {
		if _, err := tx.Exec(`DELETE FROM image_paths WHERE image_id = ? AND is_canonical = 0`, imageID); err != nil {
			return fmt.Errorf("drop stale aliases: %w", err)
		}
	}
	return RegisteredMedium().OnBytesReplaced(tx, imageID, newBytes, f)
}
