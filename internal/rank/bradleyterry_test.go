package rank

import (
	"math"
	"testing"
)

// testAdjustment and testTag are the starting uncertainties the tests'
// worked numbers use: an untagged image starts at 2, as before tags existed.
// They're set directly, so neither DefaultSettings nor how New derives them
// can change the worked numbers.
const testAdjustment, testTag = 2.0, 0.5

// modelWith is Bradley–Terry with the given starting uncertainties for an
// image's own adjustment and for one tag's weight, and PerfVariance ½.
func modelWith(adjustment, tag float64) *Model {
	return &Model{settings: Settings{PerfVariance: 0.5}, adjustmentUncertainty: adjustment, tagUncertainty: tag}
}

// newTest is Bradley–Terry with testAdjustment and testTag.
func newTest(t testing.TB) *Model {
	t.Helper()
	return modelWith(testAdjustment, testTag)
}

func TestDefaultBradleyTerrySettings(t *testing.T) {
	got := DefaultSettings()
	want := Settings{StartUncertainty: 2, TagShare: 0.75, PerfVariance: 0.5}
	if got != want {
		t.Errorf("DefaultSettings() = %+v, want %+v", got, want)
	}
	// In a library averaging 40 tags, an image with 40 tags starts at
	// uncertainty 2 (variance 4): 3 from its tags and 1 from its own
	// adjustment, so 1 for the own adjustment and √(3/40) per tag.
	bt, err := New(got, 40)
	if err != nil {
		t.Fatal(err)
	}
	if !near(bt.adjustmentUncertainty, 1, 1e-12) || !near(bt.tagUncertainty, math.Sqrt(0.075), 1e-12) {
		t.Errorf("own adjustment and tag uncertainties = %v, %v; want 1 and √0.075", bt.adjustmentUncertainty, bt.tagUncertainty)
	}
	if u := bt.Start(40).Uncertainty; !near(u, 2, 1e-12) {
		t.Errorf("Start(40) uncertainty with the defaults = %v, want 2", u)
	}
}

// New splits the start uncertainty's variance between an image's own
// adjustment and its tags by TagShare, spreading the tags' part evenly over
// the library's average tag count.
func TestNewSplitsStartUncertainty(t *testing.T) {
	for _, start := range []float64{1, 2, 3} {
		for _, share := range []float64{0.2, 0.5, 0.8} {
			for _, average := range []float64{0.5, 1, 12.5, 40} {
				bt, err := New(Settings{StartUncertainty: start, TagShare: share, PerfVariance: 0.5}, average)
				if err != nil {
					t.Fatal(err)
				}
				a, tag := bt.adjustmentUncertainty, bt.tagUncertainty
				if !near(a*a, start*start*(1-share), 1e-12) || !near(average*tag*tag, start*start*share, 1e-12) {
					t.Errorf("start %v, share %v, average %v tags: own adjustment variance %v, tags' total %v; want %v and %v",
						start, share, average, a*a, average*tag*tag, start*start*(1-share), start*start*share)
				}
			}
		}
	}
	// Without tags in the library, the split still applies, and a tag's
	// uncertainty falls back to the whole share.
	bt, err := New(Settings{StartUncertainty: 2, TagShare: 0.5, PerfVariance: 0.5}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !near(bt.adjustmentUncertainty, math.Sqrt2, 1e-12) || !near(bt.tagUncertainty, math.Sqrt2, 1e-12) {
		t.Errorf("library without tags: own adjustment and tag uncertainties = %v, %v; want √2 and √2", bt.adjustmentUncertainty, bt.tagUncertainty)
	}
}

func TestNewRejectsBadSettings(t *testing.T) {
	inf, nan := math.Inf(1), math.NaN()
	cases := []struct {
		name     string
		settings Settings
		average  float64
	}{
		{"all zero", Settings{}, 0},
		{"zero start uncertainty", Settings{0, 0.5, 0.5}, 40},
		{"negative start uncertainty", Settings{-2, 0.5, 0.5}, 40},
		{"infinite start uncertainty", Settings{inf, 0.5, 0.5}, 40},
		{"NaN start uncertainty", Settings{nan, 0.5, 0.5}, 40},
		{"zero tag share", Settings{2, 0, 0.5}, 40},
		{"tag share 1", Settings{2, 1, 0.5}, 40},
		{"negative tag share", Settings{2, -0.5, 0.5}, 40},
		{"tag share over 1", Settings{2, 1.5, 0.5}, 40},
		{"infinite tag share", Settings{2, inf, 0.5}, 40},
		{"NaN tag share", Settings{2, nan, 0.5}, 40},
		{"zero perf variance", Settings{2, 0.5, 0}, 40},
		{"negative perf variance", Settings{2, 0.5, -0.5}, 40},
		{"infinite perf variance", Settings{2, 0.5, inf}, 40},
		{"NaN perf variance", Settings{2, 0.5, nan}, 40},
		{"negative average tags", Settings{2, 0.5, 0.5}, -1},
		{"infinite average tags", Settings{2, 0.5, 0.5}, inf},
		{"NaN average tags", Settings{2, 0.5, 0.5}, nan},
	}
	for _, c := range cases {
		if _, err := New(c.settings, c.average); err == nil {
			t.Errorf("%s: New(%+v, %v) succeeded, want an error", c.name, c.settings, c.average)
		}
	}
}

// A brand-new image's variance is the sum of its parts' variances: its own
// adjustment's, plus one tag's for each tag.
func TestStart(t *testing.T) {
	bt := newTest(t)
	cases := []struct {
		tags int
		want float64
	}{
		{0, 2},                       // no tags: just the own adjustment
		{1, math.Sqrt(4 + 0.25)},     // plus one tag
		{16, math.Sqrt(4 + 16*0.25)}, // √8
		{60, math.Sqrt(4 + 60*0.25)}, // grows like √(tags), not like tags
	}
	for _, c := range cases {
		if got := bt.Start(c.tags); got.Strength != 0 || !near(got.Uncertainty, c.want, 1e-12) {
			t.Errorf("Start(%d) = %+v, want strength 0 and uncertainty %v", c.tags, got, c.want)
		}
	}
}

func TestSigmoid(t *testing.T) {
	cases := []struct{ x, want float64 }{
		{0, 0.5},
		{1, 0.7310585786300049}, // "a gap of 1 is 73% to 27% odds" (Estimate.Strength)
		{-1, 0.2689414213699951},
		{2, 0.8807970779778823},
		{3, 0.9525741268224334},
		// Huge gaps must give 0 or 1, not NaN.
		{1000, 1},
		{-1000, 0},
	}
	for _, c := range cases {
		if got := sigmoid(c.x); !near(got, c.want, 1e-15) {
			t.Errorf("sigmoid(%v) = %v, want %v", c.x, got, c.want)
		}
	}
}

func TestLogSigmoid(t *testing.T) {
	// Where sigmoid is comfortably inside 0–1, it's just log(sigmoid).
	for _, x := range []float64{-30, -5, -1, -0.5, 0, 0.5, 1, 5, 30} {
		if got, want := logSigmoid(x), math.Log(sigmoid(x)); !near(got, want, 1e-12) {
			t.Errorf("logSigmoid(%v) = %v, want log(sigmoid(%v)) = %v", x, got, x, want)
		}
	}
	// At huge gaps, log(sigmoid) would be log(0) = −∞; logSigmoid stays exact.
	if got := logSigmoid(-1000); !near(got, -1000, 1e-9) {
		t.Errorf("logSigmoid(-1000) = %v, want -1000", got)
	}
	if got := logSigmoid(1000); got != 0 {
		t.Errorf("logSigmoid(1000) = %v, want 0", got)
	}
}

func TestUsable(t *testing.T) {
	inf, nan := math.Inf(1), math.NaN()
	for _, e := range []Estimate{
		{Strength: 0, Uncertainty: 2}, {Strength: -3.25, Uncertainty: 0.1}, {Strength: 1e300, Uncertainty: 1e-300},
	} {
		if !usable(e) {
			t.Errorf("usable(%+v) = false, want true", e)
		}
	}
	for _, e := range []Estimate{
		{Strength: nan, Uncertainty: 1}, {Strength: inf, Uncertainty: 1}, {Strength: -inf, Uncertainty: 1},
		{Strength: 0, Uncertainty: 0}, {Strength: 0, Uncertainty: -1}, {Strength: 0, Uncertainty: inf}, {Strength: 0, Uncertainty: nan},
	} {
		if usable(e) {
			t.Errorf("usable(%+v) = true, want false", e)
		}
	}
}
