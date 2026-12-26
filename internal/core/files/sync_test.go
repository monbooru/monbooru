package files

import "testing"

func TestFolderPath(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		galleryPath string
		filePath    string
		want        string
	}{
		{"root", "/gallery", "/gallery/image.txt", ""},
		{"nested", "/gallery", "/gallery/2024/jan/x.txt", "2024/jan"},
		{"one level", "/gallery", "/gallery/sub/image.txt", "sub"},
		{"trailing separator on the root", "/gallery/", "/gallery/sub/image.txt", "sub"},
		{"outside the root", "/gallery", "/elsewhere/image.txt", ""},
		{"unset root", "", "/gallery/sub/image.txt", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := FolderPath(tt.galleryPath, tt.filePath)
			if got != tt.want {
				t.Errorf("FolderPath(%q, %q) = %q, want %q", tt.galleryPath, tt.filePath, got, tt.want)
			}
		})
	}
}
