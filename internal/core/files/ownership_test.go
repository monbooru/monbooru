package files

import (
	"path/filepath"
	"testing"
)

func TestStoredInside_APathThatIsNotThere(t *testing.T) {
	root := t.TempDir()
	if StoredInside(root, filepath.Join(root, "gone.txt")) {
		t.Error("a question that cannot be answered counts as outside")
	}
}
