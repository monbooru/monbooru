package files

import (
	"strings"
	"testing"
)

func zipNames(z *ZipNamer, paths ...string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = z.Name(p)
	}
	return out
}

func assertNames(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("names = %q, want %q", got, want)
	}
}

func TestZipNamer_KeepsNamesAndNumbersClashesApart(t *testing.T) {
	got := zipNames(NewZipNamer("tags.json"),
		"/g/2024/07/IMG_0412.DOC",
		"/g/2024/07/IMG_0413.doc",
		"/g/phone/IMG_0413.doc",
		"/g/phone/copy/IMG_0413.doc",
		"/g/scans/img_0412.doc",
		"/g/odd/Tags.json",
	)
	assertNames(t, got, []string{
		"IMG_0412.DOC", "IMG_0413.doc", "IMG_0413_1.doc", "IMG_0413_2.doc", "img_0412_1.doc", "Tags_1.json",
	})
}

func TestZipNamer_FoldsWhatWindowsRefuses(t *testing.T) {
	got := zipNames(NewZipNamer(), "/g/edits/sunset:v2.txt", "/g/why?.txt", "/g/dots.txt.")
	assertNames(t, got, []string{"sunset_v2.txt", "why_.txt", "dots.txt"})
}

func TestZipNamer_CutsALongNameAndKeepsItsExtension(t *testing.T) {
	stem := strings.Repeat("é", 120)
	got := NewZipNamer().Name("/g/" + stem + ".doc")
	if !strings.HasSuffix(got, "é.doc") || len(got) > MaxNameBytes+len(".doc") {
		t.Errorf("long name = %q (%d bytes)", got, len(got))
	}
}
