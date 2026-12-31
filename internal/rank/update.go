package rank

import (
	"math"
)

// Update is Weng & Lin (2011), Algorithm 1, for Bradley-Terry with two teams
// of one image each.
func (m *Model) Update(left, right Estimate, outcome Outcome) (Estimate, Estimate, error) {
	score, err := outcome.LeftScore()
	if err != nil {
		return Estimate{}, Estimate{}, err
	}
	return m.updateOne(left, right, score), m.updateOne(right, left, 1-score), nil
}

// updateOne gives the paper's symbols in brackets.
func (m *Model) updateOne(me, opponent Estimate, score float64) Estimate {
	variance := me.Uncertainty * me.Uncertainty                                                           // [sigma_i^2]
	spread := math.Sqrt(variance + opponent.Uncertainty*opponent.Uncertainty + 2*m.settings.PerfVariance) // [c_iq], eq. (49)
	winChance := sigmoid((me.Strength - opponent.Strength) / spread)                                      // [p_iq], eq. (49)
	strength := me.Strength + variance/spread*(score-winChance)                                           // [delta_q], eq. (49)
	// [gamma_q]: Section 6 sets it to sigma_i / c_iq for Bradley-Terry.
	shrinkRate := me.Uncertainty / spread
	shrink := shrinkRate * variance / (spread * spread) * winChance * (1 - winChance) // [eta_q], eq. (50)
	variance *= 1 - shrink
	return Estimate{Strength: strength, Uncertainty: math.Sqrt(variance)}
}
