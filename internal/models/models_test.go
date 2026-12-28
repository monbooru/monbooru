package models

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monwire/booru"
)

type fakeRow struct {
	vals []any
	err  error
}

func (f fakeRow) Scan(dest ...any) error {
	if f.err != nil {
		return f.err
	}
	if len(dest) != len(f.vals) {
		return errors.New("column count mismatch")
	}
	for i, d := range dest {
		switch p := d.(type) {
		case *int64:
			*p = f.vals[i].(int64)
		case *string:
			*p = f.vals[i].(string)
		case *int:
			*p = f.vals[i].(int)
		case **int:
			*p, _ = f.vals[i].(*int)
		case **int64:
			*p, _ = f.vals[i].(*int64)
		case **float64:
			*p, _ = f.vals[i].(*float64)
		case **string:
			*p, _ = f.vals[i].(*string)
		default:
			return errors.New("unhandled dest type")
		}
	}
	return nil
}

func TestScanImageRow(t *testing.T) {
	w, h := 800, 600
	tagged := "2026-07-01T10:00:00Z"
	row := fakeRow{vals: []any{
		int64(7), "abc", "def", "/g/a.png", "sub", FileTypePNG,
		int64(1234), 1, 0, 1, item.OriginIngest, "note",
		(*int)(nil), (*int)(nil), (*float64)(nil), "vol1", (*int)(nil), "2026-07-02T11:00:00Z", (*int64)(nil),
		&w, &h, &tagged, SourceTypeNone, "danbooru", "https://e/1", "", (*int64)(nil),
	}}
	img, err := item.ScanImageRow(row)
	if err != nil {
		t.Fatalf("ScanImageRow: %v", err)
	}
	if img.ID != 7 || img.SHA256 != "abc" || img.MD5 != "def" || img.FileType != FileTypePNG {
		t.Errorf("identity fields wrong: %+v", img)
	}
	if !img.IsMissing || img.IsFavorited || !img.IsInbox {
		t.Errorf("int-as-bool folding wrong: missing=%v fav=%v inbox=%v", img.IsMissing, img.IsFavorited, img.IsInbox)
	}
	p := PictureOf(img)
	if p.Width == nil || *p.Width != 800 {
		t.Errorf("Width = %v, want 800", p.Width)
	}
	if p.AutoTaggedAt == nil || !p.AutoTaggedAt.Equal(time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("AutoTaggedAt = %v", p.AutoTaggedAt)
	}
	if !img.IngestedAt.Equal(time.Date(2026, 7, 2, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("IngestedAt = %v", img.IngestedAt)
	}
}

func TestScanImageRowError(t *testing.T) {
	want := errors.New("boom")
	img, err := item.ScanImageRow(fakeRow{err: want})
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
	if img != (item.Image{}) {
		t.Errorf("expected the zero Image on error, got %+v", img)
	}
}

func TestMediaKind(t *testing.T) {
	for fileType, want := range map[string]string{
		FileTypeJPEG: "image", FileTypeAVIF: "image", FileTypeJXL: "image",
		FileTypeCBZ: "archive", FileTypeGIF: "animated", FileTypeMP4: "animated",
		"heic": "",
	} {
		if got := item.MediaKind(fileType); got != want {
			t.Errorf("MediaKind(%q) = %q, want %q", fileType, got, want)
		}
	}
}

func TestEveryFileTypeHasAMediaKind(t *testing.T) {
	for _, ft := range FileTypes {
		if !slices.Contains(MediaKinds, ft.Kind) || len(ft.Exts) == 0 || ft.MIME == "" {
			t.Errorf("file type %+v needs a MediaKinds kind, an extension and a MIME type", ft)
		}
	}
}

func TestFileTypesMatchIngestExtensions(t *testing.T) {
	var exts []string
	for _, ft := range FileTypes {
		exts = append(exts, ft.Exts...)
	}
	slices.Sort(exts)
	want := slices.Sorted(slices.Values(booru.IngestExtensions))
	if !slices.Equal(exts, want) {
		t.Errorf("FileTypes extensions = %v, booru.IngestExtensions = %v", exts, want)
	}
}

func TestMIMEForFileType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		fileType string
		want     string
	}{
		{"jpeg", "image/jpeg"},
		{"png", "image/png"},
		{"webp", "image/webp"},
		{"avif", "image/avif"},
		{"jxl", "image/jxl"},
		{"gif", "image/gif"},
		{"mp4", "video/mp4"},
		{"webm", "video/webm"},
		{"cbz", "application/zip"},
		{"", ""},
		{"heic", ""},
	}
	for _, tt := range tests {
		t.Run(tt.fileType, func(t *testing.T) {
			t.Parallel()
			if got := item.MIMEForFileType(tt.fileType); got != tt.want {
				t.Errorf("item.MIMEForFileType(%q) = %q, want %q", tt.fileType, got, tt.want)
			}
		})
	}
}

func TestExtFileType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		path string
		want string
	}{
		{"a.jpg", "jpeg"},
		{"a.JPEG", "jpeg"},
		{"a.png", "png"},
		{"a.avif", "avif"},
		{"a.JXL", "jxl"},
		{"a.zip", "cbz"},
		{"a.cbz", "cbz"},
		{"a.heic", ""},
		{"noext", ""},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			if got := item.ExtFileType(tt.path); got != tt.want {
				t.Errorf("item.ExtFileType(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}
