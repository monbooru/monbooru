package files

import "testing"

func TestNumberedFrom(t *testing.T) {
	for _, tc := range []struct {
		base, want string
		ok         bool
	}{
		{"same01.txt", "same.txt", true},
		{"same123.txt", "same.txt", true},
		{"same_1.txt", "same.txt", true},
		{"same.txt", "same.txt", false},
		{"same1.txt", "same.txt", false},
		{"same_.txt", "same.txt", false},
		{"same01.doc", "same.txt", false},
		{"samex1.txt", "same.txt", false},
		{"other01.txt", "same.txt", false},
	} {
		if got := numberedFrom(tc.base, tc.want); got != tc.ok {
			t.Errorf("numberedFrom(%q, %q) = %v, want %v", tc.base, tc.want, got, tc.ok)
		}
	}
}
