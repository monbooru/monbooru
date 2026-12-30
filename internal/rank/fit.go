package rank

import (
	"context"
	"fmt"
	"math"
)

// Fitted is what a refit learned: each tag's weight and each voted image's
// own adjustment, with how unsure each one is. A tag that's never on just
// one side of a vote can't be told apart from its absence, so it isn't
// listed and keeps its starting assumption.
type Fitted struct {
	Tags        map[int64]Estimate // by tag id
	Adjustments map[int64]Estimate // by image id; only voted images
}

// Fit recomputes everything from all votes at once: the tag weights and own
// adjustments that best explain the votes together with the bell-curve
// starting assumptions (the MAP estimate), and how unsure each one is. Vote
// order doesn't matter. tagsOf lists the tags of the voted images; an image
// it doesn't list has none.
func (m *Model) Fit(ctx context.Context, votes []Vote, tagsOf map[int64][]int64) (Fitted, error) {
	return m.FitFrom(ctx, Fitted{}, votes, tagsOf)
}

// FitFrom is Fit starting from a previous refit's answer instead of from 0,
// which is faster when the votes and tags have changed little since. The
// answer is the same, to within the refit's precision. Weights and
// adjustments previous doesn't have start at 0.
func (m *Model) FitFrom(ctx context.Context, previous Fitted, votes []Vote, tagsOf map[int64][]int64) (Fitted, error) {
	a, t := m.adjustmentUncertainty, m.tagUncertainty
	return fitVotes(ctx, previous, votes, tagsOf, 1/(a*a), 1/(t*t), fitTolerance)
}

// Estimate is an image's strength, the sum of its tags' weights and its own
// adjustment, and its uncertainty, the square root of the sum of their
// variances. Weights and adjustments f doesn't have keep their starting
// assumption. Each tag must be listed once.
func (m *Model) Estimate(f Fitted, imageID int64, tags []int64) Estimate {
	t := m.tagUncertainty
	var strength, variance float64
	for _, id := range tags {
		if w, ok := f.Tags[id]; ok {
			strength += w.Strength
			variance += w.Uncertainty * w.Uncertainty
		} else {
			variance += t * t
		}
	}
	if adj, ok := f.Adjustments[imageID]; ok {
		strength += adj.Strength
		variance += adj.Uncertainty * adj.Uncertainty
	} else {
		a := m.adjustmentUncertainty
		variance += a * a
	}
	return Estimate{Strength: strength, Uncertainty: math.Sqrt(variance)}
}

// fitVotes is FitFrom with the starting assumptions given as precisions (1 ÷
// uncertainty²) and the solver's tolerance.
func fitVotes(ctx context.Context, previous Fitted, votes []Vote, tagsOf map[int64][]int64, adjustmentPrecision, tagPrecision, tolerance float64) (Fitted, error) {
	p, err := newProblem(votes, tagsOf, adjustmentPrecision, tagPrecision)
	if err != nil {
		return Fitted{}, err
	}
	x, _, err := solve(ctx, p, p.startFrom(previous), tolerance, fitMaxIterations)
	if err != nil {
		return Fitted{}, err
	}
	return p.fitted(x)
}
