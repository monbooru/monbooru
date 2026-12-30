package files

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCrossDevice_ReadsTheErrorOfARenameToAnotherDrive(t *testing.T) {
	rename := func(err error) error { return &os.LinkError{Op: "rename", Old: `D:\a`, New: `C:\a`, Err: err} }
	if !crossDevice(rename(windows.ERROR_NOT_SAME_DEVICE)) {
		t.Error("a rename to another drive is not taken as one")
	}
	if crossDevice(rename(windows.ERROR_SHARING_VIOLATION)) {
		t.Error("a file held open is taken as a rename to another drive")
	}
}
