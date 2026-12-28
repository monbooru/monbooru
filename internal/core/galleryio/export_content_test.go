package galleryio

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeArchiveDest(t *testing.T) {
	root := t.TempDir()

	cases := []struct {
		rel     string
		wantErr bool
	}{
		{"a.txt", false},
		{"sub/a.txt", false},
		{"deeper/nested/note.html", false},
		{"foo..bar.txt", false},
		{"a/b/c.txt", false},
		{"/etc/passwd", true},
		{"../escape.txt", true},
		{"a/../../escape.txt", true},
		{"a/../b/../../escape.txt", true},
	}
	for _, tc := range cases {
		dst, err := SafeArchiveDest(root, tc.rel)
		gotErr := err != nil
		if gotErr != tc.wantErr {
			t.Errorf("SafeArchiveDest(root, %q) err=%v want err=%v (dst=%q)",
				tc.rel, err, tc.wantErr, dst)
			continue
		}
		if !tc.wantErr {
			rootAbs, _ := filepath.Abs(root)
			if !strings.HasPrefix(dst, rootAbs) {
				t.Errorf("SafeArchiveDest(root, %q) returned %q, expected under %q",
					tc.rel, dst, rootAbs)
			}
		}
	}
}
