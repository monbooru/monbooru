package galleryio

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestPickValidSHA256(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855", ""},
		{"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b85", ""},
		{"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b8550", ""},
		{"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b85g", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := PickValidSHA256(c.in); got != c.want {
			t.Errorf("PickValidSHA256(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCappedReader_RefusesTheByteAfterTheCap(t *testing.T) {
	for _, tc := range []struct {
		left    int64
		refused bool
	}{{5, false}, {4, true}} {
		got, err := io.ReadAll(&cappedReader{r: strings.NewReader("12345"), left: tc.left, name: "doc"})
		if refused := errors.Is(err, ErrDocumentTooLarge); refused != tc.refused {
			t.Errorf("cap %d: read %q, err %v, want refused %t", tc.left, got, err, tc.refused)
		}
	}
}
