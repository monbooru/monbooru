package files

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDetectFileType_Unknown(t *testing.T) {
	_, err := DetectFileType("file.xyz")
	if err != ErrUnsupportedType {
		t.Errorf("expected ErrUnsupportedType, got %v", err)
	}
}

func TestHashFileDigests_NonExistent(t *testing.T) {
	if _, _, err := HashFileDigests("/nonexistent/path/file.bin"); err == nil {
		t.Error("expected error for non-existent file")
	}
}

func TestHashFile_NonExistent(t *testing.T) {
	_, err := HashFile("/nonexistent/path/file.bin")
	if err == nil {
		t.Error("expected error for non-existent file")
	}
}

func TestCreateUnique_ReturnsTheErrorOfANameTheFilesystemRefuses(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("a", 5000) + ".txt"

	done := make(chan error, 1)
	go func() {
		_, err := CreateUnique(dir, long)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a name the filesystem refuses was reserved")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CreateUnique did not return: the numbering loop has no exit")
	}
}

func TestResolveSubdir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cases := []struct {
		folder string
		want   string
		errIs  string
	}{
		{folder: "", want: ""},
		{folder: "notes", want: "notes"},
		{folder: "notes/2024", want: "notes/2024"},
		{folder: "/notes", errIs: "must be relative"},
		{folder: "notes/", want: "notes"},
		{folder: "notes//2024", want: "notes/2024"},
		{folder: "./notes", want: "notes"},
		{folder: "ok/../ok2", want: "ok2"},
		{folder: "a/b/../../c", want: "c"},
		{folder: "..", errIs: "escapes the gallery root"},
		{folder: "../escape", errIs: "escapes the gallery root"},
		{folder: "a/../../escape", errIs: "escapes the gallery root"},
		{folder: "/abs/path", errIs: "must be relative"},
	}
	for _, tc := range cases {
		got, err := resolveSubdir(root, tc.folder)
		if tc.errIs != "" {
			if err == nil || !strings.Contains(err.Error(), tc.errIs) {
				t.Errorf("ResolveSubdir(%q) err = %v, want one carrying %q", tc.folder, err, tc.errIs)
			}
			continue
		}
		if err != nil {
			t.Errorf("ResolveSubdir(%q) unexpected error: %v", tc.folder, err)
			continue
		}
		want := root
		if tc.want != "" {
			want = filepath.Join(root, filepath.FromSlash(tc.want))
		}
		if got != want {
			t.Errorf("ResolveSubdir(%q) = %q, want %q", tc.folder, got, want)
		}
	}
}

func TestPathInside(t *testing.T) {
	cases := []struct {
		root, target string
		want         bool
	}{
		{"/data/gallery", "/data/gallery", true},
		{"/data/gallery", "/data/gallery/note.txt", true},
		{"/data/gallery", "/data/gallery/sub/note.txt", true},
		{"/data/gallery", "/data/gallery_backup/leak.txt", false},
		{"/data/gallery", "/data/gallery/../escape.txt", false},
		{"/data/gallery", "/etc/passwd", false},
		{"/data/gallery", "/data/galleryX/note.txt", false},

		{"/data/gallery", "/data/gallery/foo/../bar.txt", true},

		{"/data/gallery", "/data/gallery/..drafts/note.txt", true},
		{"/data/gallery", "/data/gallery/...", true},
		{"/data/gallery", "/data/gallery/..", false},
	}
	for _, tc := range cases {

		root := filepath.Clean(tc.root)
		target := filepath.Clean(tc.target)
		if got := PathInside(root, target); got != tc.want {
			t.Errorf("PathInside(%q, %q) = %v, want %v", root, target, got, tc.want)
		}
	}
}

func TestNamedInside_RefusesWhatEscapesTheRoot(t *testing.T) {
	cases := []struct {
		root, target string
		want         bool
	}{
		{"/data/gallery", "/data/gallery/note.txt", true},
		{"/data/gallery", "/data/gallery", true},
		{"/data/gallery", "/data/gallery_backup/leak.txt", false},
		{"/data/gallery", "/data/gallery/../escape.txt", false},
		{"/data/gallery", "/etc/passwd", false},
	}
	for _, tc := range cases {
		if got := NamedInside(tc.root, tc.target); got != tc.want {
			t.Errorf("NamedInside(%q, %q) = %v, want %v", tc.root, tc.target, got, tc.want)
		}
	}
}

func TestNamedInside_TakesARootThatIsNotAbsoluteYet(t *testing.T) {
	root := t.TempDir()
	t.Chdir(filepath.Dir(root))
	target := filepath.Join(root, "a.txt")

	if !NamedInside(filepath.Base(root), target) {
		t.Error("a relative root names the same directory and must answer the same")
	}
	if PathInside(filepath.Base(root), target) {
		t.Error("PathInside compares the two as given; that is what NamedInside is for")
	}
}

func TestContentDispositionFor(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path string
		want string
	}{
		{"space", "/gallery/vol 1.zip", `inline; filename="vol 1.zip"`},
		{"token", "/gallery/plain.txt", "inline; filename=plain.txt"},
		{"non_ascii", "/gallery/café.txt", "inline; filename*=utf-8''caf%C3%A9.txt"},
		{"quote", `/gallery/a".txt`, `inline; filename="a\".txt"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ContentDispositionFor(tt.path); got != tt.want {
				t.Errorf("ContentDispositionFor(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}
