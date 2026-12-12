package rank

import (
	"math"
	"testing"
)

func TestNeedsRewrite(t *testing.T) {
	cases := []struct {
		name   string
		stored float64
		refit  Estimate
		want   bool
	}{
		{"nothing stored", math.NaN(), Estimate{0.3, 2}, true},
		{"unchanged", 0.5, Estimate{0.5, 2}, false},
		{"moved under an eighth of the uncertainty", 0.5, Estimate{0.5 + 0.24, 2}, false},
		{"moved exactly an eighth", 0.5, Estimate{0.75, 2}, false},
		{"moved over an eighth", 0.5, Estimate{0.5 + 0.26, 2}, true},
		{"moved over an eighth, downwards", 0.5, Estimate{0.5 - 0.26, 2}, true},
		// The same move is small for an uncertain image and large for a
		// certain one.
		{"0.1 with uncertainty 1", 0, Estimate{0.1, 1}, false},
		{"0.1 with uncertainty 0.5", 0, Estimate{0.1, 0.5}, true},
	}
	for _, c := range cases {
		if got := NeedsRewrite(c.stored, c.refit); got != c.want {
			t.Errorf("%s: NeedsRewrite(%v, %+v) = %v, want %v", c.name, c.stored, c.refit, got, c.want)
		}
	}
}
