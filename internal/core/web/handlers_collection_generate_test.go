package web

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeCollectionFilename(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "My Set", "My Set"},
		{"kept punctuation", "vol.2 - extras_final", "vol.2 - extras_final"},
		{"non-latin kept", "東方Project", "東方Project"},
		{"cyrillic kept", "Сказка", "Сказка"},
		{"path separators", "a/b\\c", "a_b_c"},
		{"windows reserved", `a<b>c:d"e|f?g*h`, "a_b_c_d_e_f_g_h"},
		{"control characters", "a\tb\nc", "a_b_c"},
		{"trailing dots and spaces", "  ..name..  ", "name"},
		{"traversal is not a path", "../../etc/passwd", "_.._etc_passwd"},
		{"empty falls back", "", "collection"},
		{"dots only falls back", "...", "collection"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SanitizeCollectionFilename(tt.in); got != tt.want {
				t.Errorf("sanitizeCollectionFilename(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestSanitizeCollectionFilenameNeverEscapes(t *testing.T) {
	for _, in := range []string{"../../etc/passwd", "/abs/path", `C:\Windows`, "..", ".", "a/../../b"} {
		got := SanitizeCollectionFilename(in)
		if got != filepath.Base(got) || got == "." || got == ".." {
			t.Errorf("sanitizeCollectionFilename(%q) = %q, want a single harmless component", in, got)
		}
	}
}

func TestSanitizeCollectionFilenameTruncation(t *testing.T) {
	for _, in := range []string{
		strings.Repeat("a", 400),
		strings.Repeat("東", 400),
		strings.Repeat("ab東", 200),
	} {
		got := SanitizeCollectionFilename(in)
		if len(got) > maxCBZStemBytes {
			t.Errorf("stem is %d bytes, want at most %d", len(got), maxCBZStemBytes)
		}
		if !utf8.ValidString(got) {
			t.Errorf("stem for %d-byte input is not valid UTF-8: %q", len(in), got)
		}
	}
}
