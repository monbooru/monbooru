package rank

import (
	"fmt"
	"math"
)

type Settings struct {
	// The standard deviation of a new image with the library's average number
	// of tags; 2 is close to Glicko-2's starting deviation of 350 points.
	StartUncertainty float64
	// How much of the starting variance comes from the tags, between 0 and 1.
	// Splitting an overall variance between a model's parts follows Zhang,
	// Naughton, Bondell & Reich (2022), "Bayesian Regression Using a Prior on
	// the Model Fit: The R2-D2 Shrinkage Prior".
	TagShare float64
	// Weng & Lin's beta squared; at 0.5 the quick update predicts like the
	// refit once both images are certain.
	PerfVariance float64
}

// DefaultSettings start an average image at uncertainty 2, and assume its
// tags explain three quarters of its appeal.
func DefaultSettings() Settings {
	return Settings{StartUncertainty: 2, TagShare: 0.75, PerfVariance: 0.5}
}

type Model struct {
	settings Settings
	// adjustmentUncertainty and tagUncertainty are how unsure we are, before
	// any votes, about an image's own adjustment (the part of its strength
	// its tags don't explain) and about one tag's weight.
	adjustmentUncertainty, tagUncertainty float64
}

// New spreads the tags' share of the starting variance evenly over
// averageTags, the library's average number of tags per image. At 0 a tag
// gets the whole share.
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

func positiveFinite(x float64) bool { return x > 0 && !math.IsInf(x, 1) }

func usable(e Estimate) bool {
	return !math.IsNaN(e.Strength) && !math.IsInf(e.Strength, 0) && positiveFinite(e.Uncertainty)
}

func (m *Model) Start(tags int) Estimate {
	a, t := m.adjustmentUncertainty, m.tagUncertainty
	return Estimate{Strength: 0, Uncertainty: math.Sqrt(a*a + float64(tags)*t*t)}
}

func sigmoid(x float64) float64 { return 1 / (1 + math.Exp(-x)) }

// logSigmoid stays finite where log(sigmoid(x)) would be log(0).
func logSigmoid(x float64) float64 {
	if x >= 0 {
		return -math.Log1p(math.Exp(-x))
	}
	return x - math.Log1p(math.Exp(x))
}