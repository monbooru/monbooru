package rank

import (
	"fmt"
	"math"
)

// Settings are Bradley–Terry's tunable values.
type Settings struct {
	// StartUncertainty is a brand-new image's uncertainty, for an image with
	// the library's average number of tags, in strength units. There's no
	// standard value; 2 (RD ≈ 347) is close to Glicko-2's starting RD of 350.
	StartUncertainty float64
	// TagShare is how much of that starting variance comes from the image's
	// tags, between 0 and 1: how much of an image's appeal its tags are
	// assumed to explain. The rest is the image's own adjustment. Starting
	// from an overall variance and splitting it between a model's parts
	// follows Zhang, Naughton, Bondell & Reich (2022), "Bayesian Regression
	// Using a Prior on the Model Fit: The R2-D2 Shrinkage Prior".
	TagShare float64
	// PerfVariance is how much a single vote varies around the true
	// strengths, for the quick update (Weng & Lin's β²). At ½, the quick
	// update predicts like the refit once both images are certain.
	PerfVariance float64
}

// DefaultSettings start an average image at uncertainty 2, and assume its
// tags explain three quarters of its appeal.
func DefaultSettings() Settings {
	return Settings{StartUncertainty: 2, TagShare: 0.75, PerfVariance: 0.5}
}

// Model is Bradley–Terry with a given set of settings, for one library.
type Model struct {
	settings Settings
	// adjustmentUncertainty and tagUncertainty are how unsure we are, before
	// any votes, about an image's own adjustment (the part of its strength
	// its tags don't explain) and about one tag's weight.
	adjustmentUncertainty, tagUncertainty float64
}

// New returns Bradley–Terry with the given settings, for a library whose
// images have averageTags tags on average, or an error if they aren't
// usable. The tags' share of the starting variance is spread evenly over the
// average image's tags, so every tag starts equally unsure.
//
// In a library without tags, there's no average to spread the tags' share
// over, so a tag's uncertainty falls back to the whole share, as if images
// averaged one tag.
func New(settings Settings, averageTags float64) (*Model, error) {
	if !positiveFinite(settings.StartUncertainty) {
		return nil, fmt.Errorf("start uncertainty must be a positive number, got %v", settings.StartUncertainty)
	}
	if !(settings.TagShare > 0 && settings.TagShare < 1) {
		return nil, fmt.Errorf("tag share must be between 0 and 1, got %v", settings.TagShare)
	}
	if !positiveFinite(settings.PerfVariance) {
		return nil, fmt.Errorf("perf variance must be a positive number, got %v", settings.PerfVariance)
	}
	if !(averageTags >= 0) || math.IsInf(averageTags, 1) {
		return nil, fmt.Errorf("average tag count must be 0 or more, got %v", averageTags)
	}
	variance := settings.StartUncertainty * settings.StartUncertainty
	tagsVariance := variance * settings.TagShare
	if averageTags > 0 {
		tagsVariance /= averageTags
	}
	return &Model{
		settings:              settings,
		adjustmentUncertainty: math.Sqrt(variance * (1 - settings.TagShare)),
		tagUncertainty:        math.Sqrt(tagsVariance),
	}, nil
}

// positiveFinite is false for NaN too, since NaN > 0 is false.
func positiveFinite(x float64) bool { return x > 0 && !math.IsInf(x, 1) }

// usable reports whether e is a real estimate: a finite strength and a
// positive, finite uncertainty.
func usable(e Estimate) bool {
	return !math.IsNaN(e.Strength) && !math.IsInf(e.Strength, 0) && positiveFinite(e.Uncertainty)
}

// Start is a brand-new image with the given number of tags, before any
// votes: "probably average", strength 0. Its variance is the sum of its
// parts' variances.
func (m *Model) Start(tags int) Estimate {
	a, t := m.adjustmentUncertainty, m.tagUncertainty
	return Estimate{Strength: 0, Uncertainty: math.Sqrt(a*a + float64(tags)*t*t)}
}

// sigmoid is 1 / (1 + e^(−x)): the chance that an image beats one x weaker.
func sigmoid(x float64) float64 { return 1 / (1 + math.Exp(-x)) }

// logSigmoid is log(sigmoid(x)), written so a huge gap gives a finite answer
// instead of log(0).
func logSigmoid(x float64) float64 {
	if x >= 0 {
		return -math.Log1p(math.Exp(-x))
	}
	return x - math.Log1p(math.Exp(x))
}
