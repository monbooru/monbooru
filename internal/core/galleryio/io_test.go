package galleryio

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
)

func TestIsDiskFull(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "full.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	_, full := d.Write.Exec(`CREATE TABLE t (b); PRAGMA max_page_count = 1; INSERT INTO t VALUES (zeroblob(100000))`)
	if full == nil || !isDiskFull(fmt.Errorf("insert: %w", full)) {
		t.Errorf("a full database file is not read as a full disk: %v", full)
	}
	if _, refused := d.Write.Exec(`INSERT INTO nowhere VALUES (1)`); refused == nil || isDiskFull(refused) {
		t.Errorf("another SQLite error is read as a full disk: %v", refused)
	}
	if !isDiskFull(fmt.Errorf("write: %w", &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC})) {
		t.Error("a wrapped ENOSPC is not read as a full disk")
	}
	if isDiskFull(os.ErrPermission) {
		t.Error("a refused write is read as a full disk")
	}
}
