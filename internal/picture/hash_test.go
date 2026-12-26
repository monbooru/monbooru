package picture

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/monbooru/monbooru/internal/core/files"
)

func TestHashFile(t *testing.T) {
	t.Parallel()
	content := []byte("hello monbooru")
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")
	mustWriteFile(t, path, content, 0644)

	want := sha256.Sum256(content)
	wantHex := hex.EncodeToString(want[:])

	got, err := files.HashFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != wantHex {
		t.Errorf("hash = %q, want %q", got, wantHex)
	}
}

func TestDetectMagic(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		buf        []byte
	}{
		{"png", "png", []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0}},
		{"jpeg", "jpeg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0, 0, 0, 0, 0, 0, 0}},
		{"gif", "gif", []byte{0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0, 0, 0, 0, 0, 0}},
		{"webp", "webp", []byte{0x52, 0x49, 0x46, 0x46, 0x00, 0x00, 0x00, 0x00, 0x57, 0x45, 0x42, 0x50}},

		{"mp4", "mp4", []byte{0x00, 0x00, 0x00, 0x20, 0x66, 0x74, 0x79, 0x70, 'm', 'p', '4', '2', 0, 0, 0, 0}},

		{"webm", "webm", []byte{0x1A, 0x45, 0xDF, 0xA3, 0x00, 0x00, 0x00, 0x00, 0, 0, 0, 0}},
		{"avif", "avif", []byte{0x00, 0x00, 0x00, 0x1C, 0x66, 0x74, 0x79, 0x70, 'a', 'v', 'i', 'f', 0, 0, 0, 0}},

		{"jxl", "jxl", []byte{0xFF, 0x0A, 0xFA, 0x18, 0x1C, 0x00, 0x14, 0x48, 0, 0, 0, 0}},
		{"jxl", "jxl", []byte{0x00, 0x00, 0x00, 0x0C, 'J', 'X', 'L', ' ', 0x0D, 0x0A, 0x87, 0x0A}},
		{"RejectsMOVHeader", "", []byte{0x00, 0x00, 0x00, 0x20, 0x66, 0x74, 0x79, 0x70, 'q', 't', ' ', ' ', 0, 0, 0, 0}},
		{"AVIFBrands/avis", "avif", []byte{0x00, 0x00, 0x00, 0x1C, 0x66, 0x74, 0x79, 0x70, 'a', 'v', 'i', 's', 0, 0, 0, 0}},
		{"AVIFBrands/mif1", "avif", []byte{0x00, 0x00, 0x00, 0x18, 0x66, 0x74, 0x79, 0x70, 'm', 'i', 'f', '1', 0, 0, 0, 0, 'm', 'i', 'a', 'f', 'a', 'v', 'i', 'f'}},
		{"RejectsHEICHeader", "", []byte{0x00, 0x00, 0x00, 0x20, 0x66, 0x74, 0x79, 0x70, 'h', 'e', 'i', 'c', 0, 0, 0, 0}},
		{"MP4CompatibleBrand", "mp4", []byte{
			0x00, 0x00, 0x00, 0x18, 0x66, 0x74, 0x79, 0x70, 'i', 's', 'o', '5', 0x00, 0x00, 0x02, 0x00,
			'i', 's', 'o', '6', 'm', 'p', '4', '1',
		}},
		{"M4VBrandOnly", "mp4", []byte{
			0x00, 0x00, 0x00, 0x18, 0x66, 0x74, 0x79, 0x70, 'M', '4', 'V', ' ', 0x00, 0x00, 0x00, 0x01,
			'M', '4', 'V', ' ', 'M', '4', 'A', ' ',
		}},
		{"RejectsMP4WithNoServableBrand", "", []byte{
			0x00, 0x00, 0x00, 0x18, 0x66, 0x74, 0x79, 0x70, '3', 'g', 'p', '4', 0x00, 0x00, 0x03, 0x00,
			'3', 'g', 'p', '4', '3', 'g', 'p', '5',
		}},
		{"MP4BrandScanStopsAtBoxEnd", "", []byte{
			0x00, 0x00, 0x00, 0x10, 0x66, 0x74, 0x79, 0x70, 'q', 't', ' ', ' ', 0x00, 0x00, 0x00, 0x00,
			'm', 'p', '4', '1',
		}},
		{"Unknown", "", []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0, 0, 0, 0}},
		{"TooShort", "", []byte{0xFF, 0xD8}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := detectMagic(tc.buf)
			if tc.want == "" {
				if err != files.ErrUnsupportedType {
					t.Errorf("got %q, %v; want ErrUnsupportedType", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHashFileDigests(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, content := range [][]byte{[]byte("hello monbooru"), {}} {
		path := filepath.Join(dir, fmt.Sprintf("f%d.bin", len(content)))
		mustWriteFile(t, path, content, 0644)
		sha, sum, err := files.HashFileDigests(path)
		if err != nil {
			t.Fatal(err)
		}
		wantSHA, _ := files.HashFile(path)
		wantMD5, _ := files.Md5File(path)
		if sha != wantSHA || sum != wantMD5 {
			t.Errorf("hashFileDigests(%d bytes) = %q/%q, want %q/%q", len(content), sha, sum, wantSHA, wantMD5)
		}
	}
}

func TestDetectFileType_MagicFallback(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/noext"
	mustWriteFile(t, path, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0, 0, 0, 0, 0, 0, 0}, 0644)
	got, err := files.DetectFileType(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != "jpeg" {
		t.Errorf("magic fallback: got %q, want jpeg", got)
	}
}

func TestIsVideoType(t *testing.T) {
	if !IsVideoType("mp4") {
		t.Error("mp4 should be video")
	}
	if !IsVideoType("webm") {
		t.Error("webm should be video")
	}
	if IsVideoType("png") {
		t.Error("png should not be video")
	}
}

func mustCreateUnique(t *testing.T, dir, filename string) string {
	t.Helper()
	got, err := files.CreateUnique(dir, filename)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestCreateUnique_NoCollision(t *testing.T) {
	dir := t.TempDir()
	got := mustCreateUnique(t, dir, "fresh.png")
	want := filepath.Join(dir, "fresh.png")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := os.Stat(got); err != nil {
		t.Errorf("the name was not reserved: %v", err)
	}
}

func TestCreateUnique_SuffixesOnCollision(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"image.png", "image_1.png", "image_2.png"} {
		mustWriteFile(t, filepath.Join(dir, name), []byte(name), 0o644)
	}
	got := mustCreateUnique(t, dir, "image.png")
	want := filepath.Join(dir, "image_3.png")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "image.png")); err != nil || string(b) != "image.png" {
		t.Errorf("the taken name was touched (err=%v)", err)
	}
}

func TestCreateUnique_TwoReservationsOfOneNameDiffer(t *testing.T) {
	dir := t.TempDir()
	first, second := mustCreateUnique(t, dir, "a.png"), mustCreateUnique(t, dir, "a.png")
	if first == second {
		t.Errorf("both reservations got %q", first)
	}
}

func TestCreateUnique_PreservesExtension(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "shot.tar.gz"), nil, 0o644)
	got := mustCreateUnique(t, dir, "shot.tar.gz")
	want := filepath.Join(dir, "shot.tar_1.gz")
	if got != want {
		t.Errorf("got %q, want %q (only the last extension is preserved)", got, want)
	}
}

func TestNamedInside_AFileBehindALinkedFolderIsInside(t *testing.T) {
	root := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "photos")
	mustMkdirAll(t, elsewhere, 0o755)
	mustWriteFile(t, filepath.Join(elsewhere, "a.png"), []byte("a"), 0o644)
	mustSymlink(t, elsewhere, filepath.Join(root, "linked"))

	if !files.NamedInside(root, filepath.Join(root, "linked", "a.png")) {
		t.Error("a file the gallery reaches through a link is inside it")
	}
	if files.StoredInside(root, filepath.Join(root, "linked", "a.png")) {
		t.Error("the same file is not stored inside it - the two checks must not agree here")
	}
}

func TestDetectFileType_Extensions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		wantType string
	}{
		{"image.jpg", "jpeg"},
		{"image.jpeg", "jpeg"},
		{"IMAGE.JPG", "jpeg"},
		{"image.png", "png"},
		{"image.webp", "webp"},
		{"image.avif", "avif"},
		{"image.JXL", "jxl"},
		{"image.gif", "gif"},
		{"video.mp4", "mp4"},
		{"video.M4V", "mp4"},
		{"video.webm", "webm"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := files.DetectFileType(tt.name)
			if err != nil {
				t.Fatalf("files.DetectFileType error: %v", err)
			}
			if got != tt.wantType {
				t.Errorf("files.DetectFileType(%q) = %q, want %q", tt.name, got, tt.wantType)
			}
		})
	}
}
