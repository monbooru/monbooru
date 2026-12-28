package web

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestElideMiddle_CutsOnRunes(t *testing.T) {
	for _, in := range []string{
		strings.Repeat("é", 80) + ".png",
		strings.Repeat("日本語", 40) + ".png",
		"plain/ascii/" + strings.Repeat("a", 80) + ".png",
	} {
		got := elideMiddle(in, namePreviewFrom)
		if !utf8.ValidString(got) {
			t.Errorf("elideMiddle(%.20q...) = invalid utf8 %q", in, got)
		}
		if n := utf8.RuneCountInString(got); n != namePreviewFrom {
			t.Errorf("elideMiddle(%.20q...) = %d runes, want %d", in, n, namePreviewFrom)
		}
	}
	if got := elideMiddle("short.png", namePreviewFrom); got != "short.png" {
		t.Errorf("a path under the budget was elided: %q", got)
	}
}
