package galleryio

import (
	"fmt"
	"os"
	"syscall"
	"testing"
)

type codedError int

func (e codedError) Error() string { return "coded" }

func (e codedError) Code() int { return int(e) }

func TestIsDiskFull(t *testing.T) {
	if !isDiskFull(fmt.Errorf("insert: %w", codedError(sqliteFull))) {
		t.Error("a full database file is not read as a full disk")
	}
	if isDiskFull(codedError(5)) {
		t.Error("a busy database is read as a full disk")
	}
	if !isDiskFull(fmt.Errorf("write: %w", &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC})) {
		t.Error("a wrapped ENOSPC is not read as a full disk")
	}
	if isDiskFull(os.ErrPermission) {
		t.Error("a refused write is read as a full disk")
	}
}
