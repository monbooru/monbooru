package web

import "testing"

func TestLeftOutNote_AgreesWithItsCount(t *testing.T) {
	for n, want := range map[int]string{
		0: "",
		1: " 1 file in the archive sits in a folder this gallery leaves out and was not extracted.",
		3: " 3 files in the archive sit in folders this gallery leaves out and were not extracted.",
	} {
		if got := leftOutNote(n); got != want {
			t.Errorf("leftOutNote(%d) = %q, want %q", n, got, want)
		}
	}
}
