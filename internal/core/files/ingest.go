package files

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/moncore/logx"
)

// FolderPath returns "" for the root and outside it; the value is stored,
// so it is "/"-separated on every platform.
func FolderPath(galleryPath, filePath string) string {
	// Rel cleans both sides, so a "/"-configured gallery path still
	// matches native walk paths.
	rel, err := filepath.Rel(galleryPath, filepath.Dir(filePath))
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// Ingest's bool reports a duplicate of an existing image; an empty origin
// records OriginIngest.
func Ingest(h Handle, path, origin string) (*item.Image, bool, error) {
	img, out, err := ingestPath(h, path, origin)
	return img, out == ingestDuplicate, err
}

type ingestOutcome int

const (
	ingestCreated ingestOutcome = iota
	ingestDuplicate
	ingestMoved
	ingestRestored
	ingestEdited
)

func ingestPath(h Handle, path, origin string) (*item.Image, ingestOutcome, error) {
	hash, sum, err := HashFileDigests(path)
	if err != nil {
		return nil, ingestCreated, fmt.Errorf("hashing file: %w", err)
	}
	ClaimOwnership(h.GalleryPath, path)
	return ingestWithHash(h, path, hash, sum, origin)
}

// The caller supplies path's digests and claims its ownership.
func ingestWithHash(h Handle, path, hash, sum, origin string) (*item.Image, ingestOutcome, error) {
	database, galleryPath, thumbnailsPath := h.DB, h.GalleryPath, h.ThumbnailsPath
	origin = cmp.Or(origin, item.OriginIngest)

	// The path's own row decides first: by SHA alone, a file renamed over
	// another would read as a move of that other image onto this path.
	var prevID int64
	var prevCanonical int
	var prevSHA string
	switch pathErr := database.Read.QueryRow(
		`SELECT ip.image_id, ip.is_canonical, i.sha256 FROM image_paths ip JOIN images i ON i.id = ip.image_id WHERE ip.path = ?`, path,
	).Scan(&prevID, &prevCanonical, &prevSHA); {
	case pathErr == sql.ErrNoRows, pathErr == nil && prevSHA == hash:
	case pathErr != nil:
		return nil, ingestCreated, fmt.Errorf("checking image_paths: %w", pathErr)
	case prevCanonical == 1:
		return ingestInPlaceEdit(h, path, hash, sum, prevID)
	default:
		// A rewritten alias: the image keeps its own file, and this path
		// is classified afresh.
		if _, delErr := database.Write.Exec(`DELETE FROM image_paths WHERE path = ? AND is_canonical = 0`, path); delErr != nil {
			return nil, ingestCreated, fmt.Errorf("dropping stale alias path: %w", delErr)
		}
	}

	existingID, err := ImageIDBySHA(database.Read, hash)

	if err == nil {
		img, scanErr := loadDuplicateRow(database.Read, existingID)
		if scanErr != nil {
			return nil, ingestDuplicate, fmt.Errorf("looking up duplicate image %d: %w", existingID, scanErr)
		}
		fi, statErr := os.Stat(path)
		if statErr != nil {
			return nil, ingestCreated, fmt.Errorf("stat file: %w", statErr)
		}
		mtime, mtimeNano := fi.ModTime().Unix(), fi.ModTime().UnixNano()
		created, createdNano, _ := BirthTime(path)

		if img.IsMissing {
			newFolder := FolderPath(galleryPath, path)
			if err := db.InWriteTx(database.Write, func(tx *sql.Tx) error {
				if err := RepointCanonical(tx, existingID, path, newFolder, "", mtime, mtimeNano); err != nil {
					return err
				}
				_, err := tx.Exec(`UPDATE images SET md5 = ? WHERE id = ?`, sum, existingID)
				return err
			}); err != nil {
				return nil, ingestCreated, fmt.Errorf("reactivate image: %w", err)
			}
			// file_size 0 marks a row whose bytes were never read: an import placeholder.
			if img.FileSize != 0 {
				if art, drawn := MediumArtifacts(); drawn {
					_ = art.Render(path, thumbnailsPath, existingID, img.FileType)
				}
			} else if derived, editErr := applyInPlaceEdit(h, path, hash, sum, mtime, mtimeNano, fi.Size()); editErr != nil {
				logx.Warnf("ingest: read restored %q: %v", path, editErr)
			} else {
				img.FileSize, img.Ext = fi.Size(), RegisteredMedium().ImageExt(Facts{}, derived)
			}
			img.IsMissing = false
			img.CanonicalPath = path
			img.FolderPath = newFolder
			logx.Infof("ingest: reactivated previously missing image id=%d path=%q", existingID, path)
			return img, ingestRestored, nil
		}

		// The old canonical is gone, so this is a move: the old path kept
		// as an alias would show as a phantom duplicate.
		if _, statErr := os.Stat(img.CanonicalPath); statErr != nil {
			newFolder := FolderPath(galleryPath, path)
			if err := db.InWriteTx(database.Write, func(tx *sql.Tx) error {
				return RepointCanonical(tx, existingID, path, newFolder, img.CanonicalPath, mtime, mtimeNano)
			}); err != nil {
				return nil, ingestCreated, fmt.Errorf("promote canonical path: %w", err)
			}
			img.CanonicalPath = path
			img.FolderPath = newFolder
			logx.Infof("ingest: promoted alias to canonical for image id=%d (old path gone) %q", existingID, path)
			return img, ingestMoved, nil
		}

		_, aliasErr := database.Write.Exec(
			`INSERT OR IGNORE INTO image_paths (image_id, path, is_canonical, mtime_unix, mtime_nsec, created_unix, created_nsec) VALUES (?, ?, 0, ?, ?, ?, ?)`,
			existingID, path, mtime, mtimeNano, created, createdNano,
		)
		if aliasErr != nil {
			logx.Warnf("ingest alias: %v", aliasErr)
		}
		return img, ingestDuplicate, nil
	}
	if err != sql.ErrNoRows {
		return nil, ingestCreated, fmt.Errorf("checking sha256: %w", err)
	}

	// The walk trusts extensions, so the signature decides here whether
	// to add a row and which type it records.
	fileType, err := RegisteredMedium().Sniff(path)
	if err != nil {
		logx.Warnf("ingest: skip %q: contents are not a supported media type", path)
		return nil, ingestCreated, fmt.Errorf("ingest %q: %w", path, err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		return nil, ingestCreated, fmt.Errorf("stat file: %w", err)
	}
	created, createdNano, _ := BirthTime(path)

	folderPath := FolderPath(galleryPath, path)

	facts, err := RegisteredMedium().Probe(path, fileType, "ingest")
	if err != nil {
		what := probeWhat(err)
		logx.Warnf("ingest: skip %s %q: %v", what, path, err)
		return nil, ingestCreated, fmt.Errorf("ingest %s: %w", what, err)
	}
	prefilledSeries := facts.Series

	var imgID, racedID int64
	if err := db.InWriteTx(database.Write, func(tx *sql.Tx) error {
		if prefilledSeries != "" {
			var err error
			if prefilledSeries, err = collections.ExistingLabelTx(tx, prefilledSeries); err != nil {
				return err
			}
		}
		// ON CONFLICT DO NOTHING: a concurrent ingest may have written this
		// SHA since the read-pool check.
		err := tx.QueryRow(
			`INSERT INTO images (sha256, md5, canonical_path, folder_path, file_type, width, height, file_size, source_type, origin, page_count, series, duration_seconds)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(sha256) DO NOTHING
			 RETURNING id`,
			hash, sum, path, folderPath, fileType, facts.Width, facts.Height, fi.Size(), facts.SourceType, origin, facts.PageCount, prefilledSeries, facts.DurationSec,
		).Scan(&imgID)
		if err == sql.ErrNoRows {
			if racedID, err = ImageIDBySHA(tx, hash); err != nil {
				return fmt.Errorf("race: fetch existing sha: %w", err)
			}
			if _, err := tx.Exec(
				`INSERT OR IGNORE INTO image_paths (image_id, path, is_canonical, mtime_unix, mtime_nsec, created_unix, created_nsec) VALUES (?, ?, 0, ?, ?, ?, ?)`,
				racedID, path, fi.ModTime().Unix(), fi.ModTime().UnixNano(), created, createdNano,
			); err != nil {
				return fmt.Errorf("race: insert alias path: %w", err)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("inserting image: %w", err)
		}

		if _, err := tx.Exec(
			`INSERT INTO image_paths (image_id, path, is_canonical, mtime_unix, mtime_nsec, created_unix, created_nsec) VALUES (?, ?, 1, ?, ?, ?, ?)`,
			imgID, path, fi.ModTime().Unix(), fi.ModTime().UnixNano(), created, createdNano,
		); err != nil {
			return fmt.Errorf("inserting image_path: %w", err)
		}

		if err := RegisteredMedium().WriteFacts(tx, imgID, facts, true); err != nil {
			return err
		}
		if prefilledSeries == "" {
			return nil
		}
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO image_collections (image_id, name, position) VALUES (?, ?, NULL)`,
			imgID, prefilledSeries,
		); err != nil {
			return fmt.Errorf("inserting image_collection: %w", err)
		}
		return nil
	}); err != nil {
		return nil, ingestCreated, fmt.Errorf("recording the image: %w", err)
	}
	if racedID != 0 {
		img, err := loadDuplicateRow(database.Read, racedID)
		if err != nil {
			return nil, ingestDuplicate, fmt.Errorf("race: reload existing image %d: %w", racedID, err)
		}
		return img, ingestDuplicate, nil
	}

	derived := RegisteredMedium().Derive(h, path, imgID, fileType, "ingest", true)

	img := &item.Image{
		ID:            imgID,
		SHA256:        hash,
		CanonicalPath: path,
		FolderPath:    folderPath,
		FileType:      fileType,
		FileSize:      fi.Size(),
		Origin:        origin,
		PageCount:     facts.PageCount,
		DurationSec:   facts.DurationSec,
		Series:        prefilledSeries,
		IngestedAt:    time.Now().UTC(),
		Ext:           RegisteredMedium().ImageExt(facts, derived),
	}
	return img, ingestCreated, nil
}

var ErrRewritten = errors.New("was rewritten with the bytes of image")

// images.sha256 is UNIQUE, and nothing tells which row a file rewritten with
// another image's bytes stands for.
func ingestInPlaceEdit(h Handle, path, hash, sum string, id int64) (*item.Image, ingestOutcome, error) {
	var otherID int64
	var otherPath string
	switch err := h.DB.Read.QueryRow(
		`SELECT id, canonical_path FROM images WHERE sha256 = ?`, hash,
	).Scan(&otherID, &otherPath); {
	case err == nil:
		return nil, ingestCreated, fmt.Errorf("%q %w %d at %q; row left as it is", path, ErrRewritten, otherID, otherPath)
	case err != sql.ErrNoRows:
		return nil, ingestCreated, fmt.Errorf("checking sha256: %w", err)
	}
	fileType, err := RegisteredMedium().Sniff(path)
	if err != nil {
		logx.Warnf("ingest: skip %q: contents are not a supported media type", path)
		return nil, ingestCreated, fmt.Errorf("ingest %q: %w", path, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, ingestCreated, fmt.Errorf("stat file: %w", err)
	}
	derived, err := applyInPlaceEdit(h, path, hash, sum, fi.ModTime().Unix(), fi.ModTime().UnixNano(), fi.Size())
	if err != nil {
		return nil, ingestCreated, err
	}
	return &item.Image{
		ID: id, SHA256: hash, MD5: sum, CanonicalPath: path, FolderPath: FolderPath(h.GalleryPath, path),
		FileType: fileType, FileSize: fi.Size(), Ext: RegisteredMedium().ImageExt(Facts{}, derived),
	}, ingestEdited, nil
}

func loadDuplicateRow(q db.RowQuerier, id int64) (*item.Image, error) {
	var img item.Image
	var isMissing int
	if err := q.QueryRow(
		`SELECT id, sha256, canonical_path, folder_path, file_type, file_size, is_missing FROM images WHERE id = ?`, id,
	).Scan(&img.ID, &img.SHA256, &img.CanonicalPath, &img.FolderPath, &img.FileType, &img.FileSize, &isMissing); err != nil {
		return nil, err
	}
	img.IsMissing = isMissing == 1
	return &img, nil
}

// DropDuplicateCopy leaves the canonical path alone: an ingest of bytes
// rewritten there also reports a duplicate, and that file is the only copy.
func DropDuplicateCopy(database *db.DB, imageID int64, path, logCtx string) {
	var canonical string
	if err := database.Read.QueryRow(
		`SELECT canonical_path FROM images WHERE id = ?`, imageID,
	).Scan(&canonical); err != nil {
		logx.Warnf("%s: canonical path for image %d: %v", logCtx, imageID, err)
		return
	}
	if canonical == path {
		return
	}
	// Ingest promotes a copy whose canonical is gone; one gone since is the only copy left.
	if _, err := os.Stat(canonical); err != nil {
		return
	}
	if _, err := database.Write.Exec(
		`DELETE FROM image_paths WHERE image_id = ? AND path = ? AND is_canonical = 0`,
		imageID, path,
	); err != nil {
		logx.Warnf("%s: drop duplicate alias for %q: %v", logCtx, path, err)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		logx.Warnf("%s: remove duplicate copy %q: %v", logCtx, path, err)
	}
}
