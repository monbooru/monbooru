package picture

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
)

func creationAt(t *testing.T, database *db.DB, path string) (int64, int64) {
	t.Helper()
	var sec, nsec int64
	if err := database.Read.QueryRow(
		`SELECT created_unix, created_nsec FROM image_paths WHERE path = ?`, path,
	).Scan(&sec, &nsec); err != nil {
		t.Fatalf("creation time of %s: %v", path, err)
	}
	return sec, nsec
}

func wantBirthTime(t *testing.T, path string) (int64, int64) {
	t.Helper()
	sec, nsec, ok := files.BirthTime(path)
	if !ok {
		t.Skipf("%s does not report a file creation time", path)
	}
	return sec, nsec
}

func TestFileCreation_IngestAliasAndMove(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	original := createTestPNGFile(t, galleryDir, "original.png")
	wantSec, wantNsec := wantBirthTime(t, original)

	rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, original, "")
	if sec, nsec := creationAt(t, database, original); sec != wantSec || nsec != wantNsec {
		t.Errorf("ingest created %d.%09d, want %d.%09d", sec, nsec, wantSec, wantNsec)
	}

	copyPath := filepath.Join(galleryDir, "copy.png")
	mustWriteFile(t, copyPath, mustReadFile(t, original), 0o644)
	aliasSec, aliasNsec := wantBirthTime(t, copyPath)
	mustIngest(t, database, galleryDir, env.thumbnailsPath, copyPath, "")
	if sec, nsec := creationAt(t, database, copyPath); sec != aliasSec || nsec != aliasNsec {
		t.Errorf("alias created %d.%09d, want %d.%09d", sec, nsec, aliasSec, aliasNsec)
	}

	folder := "moved"
	res, err := files.PlaceImage(database, env.boundary(), rec.ID, &folder, nil)
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	moveSec, moveNsec := wantBirthTime(t, res.NewCanonicalPath)
	if sec, nsec := creationAt(t, database, res.NewCanonicalPath); sec != moveSec || nsec != moveNsec {
		t.Errorf("move created %d.%09d, want the moved file's %d.%09d", sec, nsec, moveSec, moveNsec)
	}
}

func TestFileCreation_SyncRefreshesOnAChangedFile(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	path := createTestPNGFile(t, galleryDir, "changed.png")
	_, _ = wantBirthTime(t, path)
	rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, path, "")
	mustExec(t, database.Write, `UPDATE image_paths SET created_unix = 0, created_nsec = 0 WHERE image_id = ?`, rec.ID)
	stamp := time.Now().Add(time.Minute)
	mustChtimes(t, path, stamp, stamp)

	env.sync(t, database)

	wantSec, wantNsec := wantBirthTime(t, path)
	if sec, nsec := creationAt(t, database, path); sec != wantSec || nsec != wantNsec {
		t.Errorf("sync created %d.%09d, want %d.%09d", sec, nsec, wantSec, wantNsec)
	}
}

func TestFileCreation_SyncFillsWhenAMissingFileReturns(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	path := createTestPNGFile(t, galleryDir, "returned.png")
	_, _ = wantBirthTime(t, path)
	rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, path, "")
	mustExec(t, database.Write, `UPDATE image_paths SET created_unix = 0, created_nsec = 0 WHERE image_id = ?`, rec.ID)
	mustExec(t, database.Write, `UPDATE images SET is_missing = 1 WHERE id = ?`, rec.ID)

	env.sync(t, database)

	wantSec, wantNsec := wantBirthTime(t, path)
	if sec, nsec := creationAt(t, database, path); sec != wantSec || nsec != wantNsec {
		t.Errorf("reactivated file creation %d.%09d, want %d.%09d", sec, nsec, wantSec, wantNsec)
	}
}

func TestFileCreation_ReplaceStoresTheNewFile(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	original := createTestPNGFileSize(t, galleryDir, "original.png", 20, 20)
	rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, original, "")
	staged := createTestPNGFileSize(t, t.TempDir(), "replacement.png", 30, 30)
	_, _ = wantBirthTime(t, staged)
	sha, sum := mustDigests(t, staged)

	if _, err := files.ApplyReplacedFile(boundHandle(database, env.boundary(), env.thumbnailsPath), rec.ID, staged, sha, sum, "png"); err != nil {
		t.Fatalf("replace: %v", err)
	}

	wantSec, wantNsec := wantBirthTime(t, original)
	if sec, nsec := creationAt(t, database, original); sec != wantSec || nsec != wantNsec {
		t.Errorf("replace created %d.%09d, want %d.%09d", sec, nsec, wantSec, wantNsec)
	}
}

func TestFileCreation_BackfillReadsFilesAndNeverFallsBackToMtime(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	path := createTestPNGFile(t, galleryDir, "known.png")
	_, _ = wantBirthTime(t, path)
	rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, path, "")
	mustExec(t, database.Write, `UPDATE image_paths SET created_unix = 0, created_nsec = 0 WHERE image_id = ?`, rec.ID)

	absent := filepath.Join(galleryDir, "gone.png")
	mustExec(t, database.Write,
		`INSERT INTO images (sha256, canonical_path, folder_path, file_type, file_size) VALUES ('gone', ?, '', 'png', 1)`,
		absent,
	)
	mustExec(t, database.Write,
		`INSERT INTO image_paths (image_id, path, is_canonical, mtime_unix, mtime_nsec, created_unix, created_nsec)
		 SELECT id, ?, 1, 12345, 678, 0, 0 FROM images WHERE sha256 = 'gone'`,
		absent,
	)

	processed, updated, err := files.BackfillBirthTimes(context.Background(), database, nil)
	if err != nil {
		t.Fatal(err)
	}
	if processed != 2 || updated != 1 {
		t.Errorf("backfill processed/updated = %d/%d, want 2/1", processed, updated)
	}
	wantSec, wantNsec := wantBirthTime(t, path)
	if sec, nsec := creationAt(t, database, path); sec != wantSec || nsec != wantNsec {
		t.Errorf("backfill created %d.%09d, want %d.%09d", sec, nsec, wantSec, wantNsec)
	}
	if sec, nsec := creationAt(t, database, absent); sec != 0 || nsec != 0 {
		t.Errorf("missing file creation = %d.%09d, want unknown, not its mtime", sec, nsec)
	}
}

func TestFileCreation_BackfillCountsPendingCanonicalFiles(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	path := createTestPNGFile(t, galleryDir, "pending.png")
	_, _ = wantBirthTime(t, path)
	rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, path, "")
	mustExec(t, database.Write, `UPDATE image_paths SET created_unix = 0, created_nsec = 0 WHERE image_id = ?`, rec.ID)

	pending, err := files.BirthTimesPending(database)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Errorf("pending creation times = %d, want 1", pending)
	}
	if _, _, err := files.BackfillBirthTimes(context.Background(), database, nil); err != nil {
		t.Fatal(err)
	}
	pending, err = files.BirthTimesPending(database)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Errorf("pending creation times after the backfill = %d, want 0", pending)
	}
}

func TestFileCreation_BirthTimeIsReal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stamp.png")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sec, nsec := wantBirthTime(t, path)
	at := time.Unix(sec, nsec)
	if at.Before(time.Now().Add(-time.Hour)) || at.After(time.Now().Add(time.Hour)) {
		t.Errorf("file creation time = %v, want near now", at)
	}
}
