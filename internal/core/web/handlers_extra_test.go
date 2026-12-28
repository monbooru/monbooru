package web

import (
	"errors"
	"testing"
)

func TestSkipReasons_MarksATruncatedList(t *testing.T) {
	var r skipReasons
	for _, msg := range []string{"one", "two", "three", "four", "five"} {
		r.add(errors.New(msg))
	}
	if got, want := r.String(), "one; two; three; and 2 more"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}
