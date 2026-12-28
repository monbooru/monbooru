package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/tags"
)

func newTestWatcher(t *testing.T) (*Watcher, *db.DB, string, *jobs.Manager) {
	t.Helper()
	tmp := t.TempDir()
	galleryDir := filepath.Join(tmp, "gallery")
	thumbDir := filepath.Join(tmp, "thumbs")
	for _, d := range []string{galleryDir, thumbDir} {
		mustMkdirAll(t, d, 0o755)
	}
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := db.Bootstrap(database); err != nil {
		t.Fatal(err)
	}
	jm := jobs.NewManager()
	w, err := NewWatcher(Handle{Name: "default", GalleryPath: galleryDir, ThumbnailsPath: thumbDir, DB: database, TagSvc: tags.New(database, nil)}, jm)
	if err != nil {
		t.Fatal(err)
	}
	return w, database, galleryDir, jm
}

func startWatcher(t *testing.T) (*Watcher, *db.DB, string) {
	t.Helper()
	w, database, galleryDir, _ := newTestWatcher(t)
	runWatcher(t, w)
	return w, database, galleryDir
}

func runWatcher(t *testing.T, w *Watcher) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go w.Run(ctx) //nolint:errcheck
}

func pollForRow(t *testing.T, database *db.DB, predicate string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var n int
		if err := database.Read.QueryRow(`SELECT COUNT(*) FROM images WHERE ` + predicate).Scan(&n); err == nil && n == 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("row matching %s never appeared", predicate)
}

func countRows(t *testing.T, database *db.DB, from string) int {
	t.Helper()
	var n int
	if err := database.Read.QueryRow(`SELECT COUNT(*) FROM ` + from).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", from, err)
	}
	return n
}

func textBody(s string) []byte { return []byte("Text " + s + "\nby someone\n") }

func mustWriteFile(t *testing.T, path string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatal(err)
	}
}

func mustMkdirAll(t *testing.T, path string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(path, perm); err != nil {
		t.Fatal(err)
	}
}

func mustRename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func TestWatcher_IngestsFilesInNewSubdir(t *testing.T) {
	t.Parallel()
	_, database, galleryDir := startWatcher(t)

	sub := filepath.Join(galleryDir, "batch", "deep")
	mustMkdirAll(t, sub, 0o755)
	for i, name := range []string{"a.txt", "b.txt"} {
		p := filepath.Join(sub, name)
		mustWriteFile(t, p, textBody(fmt.Sprint(uint8(30+i*40), 10, 10)), 0o644)
	}

	pollForRow(t, database, `canonical_path LIKE '%batch/deep/a.txt'`, 5*time.Second)
	pollForRow(t, database, `canonical_path LIKE '%batch/deep/b.txt'`, 5*time.Second)
}

func TestWatcher_SeesTheSubfoldersOfARenamedFolder(t *testing.T) {
	t.Parallel()
	_, database, galleryDir := startWatcher(t)
	mustMkdirAll(t, filepath.Join(galleryDir, "a", "sub"), 0o755)
	mustWriteFile(t, filepath.Join(galleryDir, "a", "sub", "old.txt"), textBody(fmt.Sprint(60, 10, 90)), 0o644)
	pollForRow(t, database, `canonical_path LIKE '%/a/sub/old.txt'`, 5*time.Second)

	mustRename(t, filepath.Join(galleryDir, "a"), filepath.Join(galleryDir, "b"))
	pollForRow(t, database, `canonical_path LIKE '%/b/sub/old.txt' AND is_missing = 0`, 5*time.Second)

	mustWriteFile(t, filepath.Join(galleryDir, "b", "sub", "new.txt"), textBody(fmt.Sprint(90, 60, 10)), 0o644)
	pollForRow(t, database, `canonical_path LIKE '%/b/sub/new.txt'`, 5*time.Second)
	mustRemove(t, filepath.Join(galleryDir, "b", "sub", "old.txt"))
	pollForRow(t, database, `canonical_path LIKE '%/b/sub/old.txt' AND is_missing = 1`, 6*time.Second)
}

func TestWatcher_PicksUpAFolderLinkedIntoTheGallery(t *testing.T) {
	t.Parallel()
	_, database, galleryDir := startWatcher(t)

	elsewhere := filepath.Join(t.TempDir(), "notes")
	mustMkdirAll(t, elsewhere, 0o755)
	mustWriteFile(t, filepath.Join(elsewhere, "already.txt"), textBody(fmt.Sprint(70, 10, 10)), 0o644)
	mustSymlink(t, elsewhere, filepath.Join(galleryDir, "linked"))
	pollForRow(t, database, `canonical_path LIKE '%/linked/already.txt'`, 5*time.Second)

	mustWriteFile(t, filepath.Join(elsewhere, "later.txt"), textBody(fmt.Sprint(10, 70, 10)), 0o644)
	pollForRow(t, database, `canonical_path LIKE '%/linked/later.txt'`, 5*time.Second)
}

func TestWatcher_RefusesALinkToATreeTheGallerySitsIn(t *testing.T) {
	t.Parallel()
	_, database, galleryDir := startWatcher(t)

	parent := filepath.Dir(galleryDir)
	outside := filepath.Join(parent, "thumbs", "not_ours.txt")
	mustWriteFile(t, outside, textBody(fmt.Sprint(90, 20, 20)), 0o644)
	mustSymlink(t, parent, filepath.Join(galleryDir, "up"))

	time.Sleep(2 * time.Second)
	if n := countRows(t, database, "images"); n != 0 {
		t.Fatalf("images = %d, want 0: the walk left the gallery", n)
	}
}

func TestWatcher_JobSuppressesTimerIngest(t *testing.T) {
	t.Parallel()
	w, database, galleryDir, jm := newTestWatcher(t)
	runWatcher(t, w)

	p := filepath.Join(galleryDir, "suppressed.txt")
	mustWriteFile(t, p, textBody(fmt.Sprint(90, 20, 20)), 0o644)

	time.Sleep(150 * time.Millisecond)
	if err := jm.Start("sync"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if n := countRows(t, database, "images"); n != 0 {
		t.Fatalf("ingest ran during a suppressing job: %d image(s)", n)
	}
}

func TestWatcher_WaitIngestsReturnsOnceTheRunningIngestEnds(t *testing.T) {
	t.Parallel()
	w, _, _, _ := newTestWatcher(t)
	t.Cleanup(w.Shutdown)
	w.mu.Lock()
	w.ingesting = 1
	w.mu.Unlock()

	done := make(chan error, 1)
	go func() { done <- w.WaitIngests(context.Background()) }()
	select {
	case err := <-done:
		t.Fatalf("WaitIngests returned while an ingest was running: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	w.mu.Lock()
	w.ingesting = 0
	w.mu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WaitIngests still waiting after the ingest ended")
	}

	w.mu.Lock()
	w.ingesting = 1
	w.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.WaitIngests(ctx); err == nil {
		t.Error("WaitIngests ignored a cancelled context")
	}
	w.mu.Lock()
	w.ingesting = 0
	w.mu.Unlock()
}

func TestWatcher_AnotherGallerysJobDoesNotHoldItsEvents(t *testing.T) {
	t.Parallel()
	w, database, galleryDir, jm := newTestWatcher(t)
	runWatcher(t, w)
	if err := jm.Start("sync", "other"); err != nil {
		t.Fatal(err)
	}

	mustWriteFile(t, filepath.Join(galleryDir, "during.txt"), textBody(fmt.Sprint(20, 90, 20)), 0o644)

	pollForRow(t, database, `canonical_path LIKE '%during.txt' AND is_missing = 0`, 5*time.Second)
}

func TestWatcher_WatchesAFolderCreatedDuringAJob(t *testing.T) {
	t.Parallel()
	w, database, galleryDir, jm := newTestWatcher(t)
	runWatcher(t, w)
	if err := jm.Start("sync", "default"); err != nil {
		t.Fatal(err)
	}
	mustMkdirAll(t, filepath.Join(galleryDir, "made_during"), 0o755)
	time.Sleep(300 * time.Millisecond)
	jm.Complete("done")

	mustWriteFile(t, filepath.Join(galleryDir, "made_during", "after.txt"), textBody(fmt.Sprint(20, 20, 90)), 0o644)

	pollForRow(t, database, `canonical_path LIKE '%after.txt' AND is_missing = 0`, 5*time.Second)
}

func takeWatcherSlots(t *testing.T) func() {
	t.Helper()
	for range cap(watcherSlots) {
		watcherSlots <- struct{}{}
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			for range cap(watcherSlots) {
				<-watcherSlots
			}
		})
	}
	t.Cleanup(release)
	return release
}

func TestWatcher_IngestsWaitForAFreeSlot(t *testing.T) {
	_, database, galleryDir := startWatcher(t)
	release := takeWatcherSlots(t)

	mustWriteFile(t, filepath.Join(galleryDir, "waited.txt"), textBody(fmt.Sprint(70, 70, 20)), 0o644)

	time.Sleep(1200 * time.Millisecond)
	if n := countRows(t, database, "images"); n != 0 {
		t.Fatalf("ingested with every slot taken: %d image(s)", n)
	}
	release()
	pollForRow(t, database, `canonical_path LIKE '%waited.txt' AND is_missing = 0`, 5*time.Second)
}

func TestWatcher_AWaitingDropParksNoGoroutinePerFile(t *testing.T) {
	_, database, galleryDir := startWatcher(t)
	release := takeWatcherSlots(t)
	before := runtime.NumGoroutine()

	const files = 300
	for i := range files {
		mustWriteFile(t, filepath.Join(galleryDir, fmt.Sprintf("q%03d.txt", i)), textBody(fmt.Sprint(uint8(i), uint8(i>>8), 7)), 0o644)
	}
	time.Sleep(DebounceDelay + time.Second)
	if grew := runtime.NumGoroutine() - before; grew >= 20 {
		t.Errorf("goroutines grew by %d for %d waiting files", grew, files)
	}

	release()
	deadline := time.Now().Add(30 * time.Second)
	for countRows(t, database, "images") < files && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if n := countRows(t, database, "images"); n != files {
		t.Errorf("images = %d, want every queued file ingested (%d)", n, files)
	}
}

func TestWatcher_ShutdownDoesNotWaitForASlot(t *testing.T) {
	w, _, galleryDir, _ := newTestWatcher(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan struct{})
	go func() {
		_ = w.Run(ctx)
		close(done)
	}()
	takeWatcherSlots(t)
	mustWriteFile(t, filepath.Join(galleryDir, "parked.txt"), textBody(fmt.Sprint(20, 70, 70)), 0o644)

	time.Sleep(900 * time.Millisecond)

	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the shutdown waited for a slot")
	}
}

func TestWatcher_MarksMovedOutFileMissing(t *testing.T) {
	t.Parallel()
	_, database, galleryDir := startWatcher(t)

	p := filepath.Join(galleryDir, "leaving.txt")
	mustWriteFile(t, p, textBody(fmt.Sprint(40, 40, 120)), 0o644)
	pollForRow(t, database, `canonical_path LIKE '%leaving.txt' AND is_missing = 0`, 5*time.Second)

	mustRename(t, p, filepath.Join(t.TempDir(), "leaving.txt"))
	pollForRow(t, database, `canonical_path LIKE '%leaving.txt' AND is_missing = 1`, 6*time.Second)
}

func TestWatcher_MoveInsideTreeKeepsOneRow(t *testing.T) {
	t.Parallel()
	_, database, galleryDir := startWatcher(t)

	src := filepath.Join(galleryDir, "before.txt")
	mustWriteFile(t, src, textBody(fmt.Sprint(120, 40, 40)), 0o644)
	pollForRow(t, database, `canonical_path LIKE '%before.txt' AND is_missing = 0`, 5*time.Second)

	mustRename(t, src, filepath.Join(galleryDir, "after.txt"))
	pollForRow(t, database, `canonical_path LIKE '%after.txt' AND is_missing = 0`, 5*time.Second)

	time.Sleep(MovedOutGrace + time.Second)
	if n := countRows(t, database, "images"); n != 1 {
		t.Fatalf("images = %d, want 1", n)
	}
	var missing, stale int
	if err := database.Read.QueryRow(`SELECT is_missing FROM images`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if missing != 0 {
		t.Error("the repointed row was marked missing")
	}
	stale = countRows(t, database, "image_paths WHERE path LIKE '%before.txt'")
	if stale != 0 {
		t.Errorf("old path rows = %d, want 0", stale)
	}
}

func TestWatcher_ReplacedFileStaysPresent(t *testing.T) {
	t.Parallel()
	_, database, galleryDir := startWatcher(t)

	p := filepath.Join(galleryDir, "swapped.txt")
	img := textBody(fmt.Sprint(40, 120, 40))
	mustWriteFile(t, p, img, 0o644)
	pollForRow(t, database, `canonical_path LIKE '%swapped.txt' AND is_missing = 0`, 5*time.Second)

	mustRemove(t, p)
	mustWriteFile(t, p, img, 0o644)

	deadline := time.Now().Add(MovedOutGrace + time.Second)
	for time.Now().Before(deadline) {
		var missing int
		if err := database.Read.QueryRow(`SELECT is_missing FROM images`).Scan(&missing); err != nil {
			t.Fatal(err)
		}
		if missing != 0 {
			t.Fatal("the replaced row was marked missing")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWatcher_ShutdownDropsPendingIngest(t *testing.T) {
	t.Parallel()
	w, database, galleryDir, _ := newTestWatcher(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.Run(ctx)
	}()

	p := filepath.Join(galleryDir, "pending.txt")
	mustWriteFile(t, p, textBody(fmt.Sprint(20, 90, 20)), 0o644)
	time.Sleep(150 * time.Millisecond)
	cancel()
	<-done
	time.Sleep(700 * time.Millisecond)
	if n := countRows(t, database, "images"); n != 0 {
		t.Fatalf("ingest ran after shutdown: %d image(s)", n)
	}
}
