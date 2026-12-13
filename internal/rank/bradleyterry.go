package rank

import (
	"fmt"
	"math"
)

type Settings struct {
	// The standard deviation of a new image; 2 is close to Glicko-2's
	// starting deviation of 350 points.
	StartUncertainty float64
	// Weng & Lin's beta squared; at 0.5 the quick update predicts like the
	// refit once both images are certain.
	PerfVariance float64
}

func DefaultSettings() Settings {
	return Settings{StartUncertainty: 2, PerfVariance: 0.5}
}

type Model struct {
	settings Settings
}

func New(settings Settings) (*Model, error) {
	if !positiveFinite(settings.StartUncertainty) {
		return nil, fmt.Errorf("start uncertainty must be a positive number, got %v", settings.StartUncertainty)
	}
	if !positiveFinite(settings.PerfVariance) {
		return nil, fmt.Errorf("perf variance must be a positive number, got %v", settings.PerfVariance)
	}
	return &Model{settings: settings}, nil
}

func positiveFinite(x float64) bool { return x > 0 && !math.IsInf(x, 1) }

func usable(e Estimate) bool {
	return !math.IsNaN(e.Strength) && !math.IsInf(e.Strength, 0) && positiveFinite(e.Uncertainty)
}

func (m *Model) Start() Estimate {
	return Estimate{Strength: 0, Uncertainty: m.settings.StartUncertainty}
}

func sigmoid(x float64) float64 { return 1 / (1 + math.Exp(-x)) }

// logSigmoid stays finite where log(sigmoid(x)) would be log(0).
func logSigmoid(x float64) float64 {
	if x >= 0 {
		return -math.Log1p(math.Exp(-x))
	}
	return x - math.Log1p(math.Exp(x))
}
