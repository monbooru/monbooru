package files

import (
	"path/filepath"
	"testing"
)

func TestScanEmptyDirs_RefusesAnUnreadableRoot(t *testing.T) {
	if _, err := ScanEmptyDirs(NewBoundary(filepath.Join(t.TempDir(), "absent"), nil, nil)); err == nil {
		t.Error("scanning a root that is not there should surface the error")
	}
}
