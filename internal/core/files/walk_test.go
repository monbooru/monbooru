package files

import (
	"io/fs"
	"path/filepath"
	"testing"
)

func TestWalkTree_AnUnreadableRootIsReportedToTheCallback(t *testing.T) {
	var got error
	err := WalkTree(NewBoundary(filepath.Join(t.TempDir(), "absent"), nil, nil), func(path string, d fs.DirEntry, err error) error {
		got = err
		return nil
	})
	if err != nil {
		t.Fatalf("WalkTree = %v, want nil: the callback swallowed the error", err)
	}
	if got == nil {
		t.Error("a root that is not there should reach the callback as an error")
	}
}
