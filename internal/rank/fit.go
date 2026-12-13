package rank

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
)

const (
	// Newton's method can overshoot when it starts far from the answer.
	fitMaxStep   = 1.0
	fitTolerance = 1e-10
	// Two heavily voted groups with few votes between them settle slowly:
	// the fit stops here, by then well under a rank point from the answer.
	fitMaxPasses = 1_000
)

// Fit is the MAP estimate from all votes at once; an image without votes is
// not in the result.
func (m *Model) Fit(ctx context.Context, votes []Vote) (map[int64]Estimate, error) {
	u := m.settings.StartUncertainty
	return fitVotes(ctx, votes, 1/(u*u))
}

type match struct {
	opponent int
	score    float64
}

// fitVotes runs Newton's method one image at a time, then shifts each group
// of linked images to average 0. A priorPrecision of 0 is maximum
// likelihood, with no starting assumption.
func fitVotes(ctx context.Context, votes []Vote, priorPrecision float64) (map[int64]Estimate, error) {
	scores := make([]float64, len(votes))
	position := map[int64]int{}
	for k, v := range votes {
		if v.Left == v.Right {
			return nil, fmt.Errorf("image %d is compared with itself", v.Left)
		}
		score, err := v.Outcome.LeftScore()
		if err != nil {
			return nil, fmt.Errorf("vote between images %d and %d: %w", v.Left, v.Right, err)
		}
		scores[k] = score
		position[v.Left], position[v.Right] = 0, 0
	}
	// In id order, so that vote order cannot change the result.
	ids := slices.Sorted(maps.Keys(position))
	for i, id := range ids {
		position[id] = i
	}
	matches := make([][]match, len(ids))
	for k, v := range votes {
		l, r := position[v.Left], position[v.Right]
		matches[l] = append(matches[l], match{opponent: r, score: scores[k]})
		matches[r] = append(matches[r], match{opponent: l, score: 1 - scores[k]})
	}

	group, groupCount := connectedGroups(matches)
	strength := make([]float64, len(ids))
	for range fitMaxPasses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		largest := 0.0
		for i := range strength {
			balance, certainty := imageBalance(strength, i, matches[i], priorPrecision)
			step := 0.0
			if certainty > 0 {
				step = max(-fitMaxStep, min(fitMaxStep, balance/certainty))
			}
			strength[i] += step
			largest = max(largest, math.Abs(step))
		}
		shiftToAverageZero(strength, group, groupCount)
		if largest < fitTolerance {
			break
		}
	}

	out := make(map[int64]Estimate, len(ids))
	for i, id := range ids {
		_, certainty := imageBalance(strength, i, matches[i], priorPrecision)
		// The diagonal Laplace approximation.
		e := Estimate{Strength: strength[i], Uncertainty: 1 / math.Sqrt(certainty)}
		if !usable(e) {
			// Without a starting assumption, an image that never lost runs
			// off to infinity.
			return nil, fmt.Errorf("the votes can't pin down image %d's strength", id)
		}
		out[id] = e
	}
	return out, nil
}

func imageBalance(strength []float64, i int, matches []match, priorPrecision float64) (balance, certainty float64) {
	balance = -strength[i] * priorPrecision
	certainty = priorPrecision
	for _, m := range matches {
		gap := strength[i] - strength[m.opponent]
		// Each computed directly, so that neither rounds to 0 while the
		// other is close to 1.
		win, lose := sigmoid(gap), sigmoid(-gap)
		balance += m.score*lose - (1-m.score)*win
		certainty += win * lose
	}
	return balance, certainty
}

// connectedGroups numbers the groups of images linked by chains of votes.
func connectedGroups(matches [][]match) (group []int, count int) {
	group = make([]int, len(matches))
	for i := range group {
		group[i] = -1
	}
	var stack []int
	for start := range matches {
		if group[start] >= 0 {
			continue
		}
		group[start] = count
		stack = append(stack[:0], start)
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, m := range matches[i] {
				if group[m.opponent] < 0 {
					group[m.opponent] = count
					stack = append(stack, m.opponent)
				}
			}
		}
		count++
	}
	return group, count
}

// shiftToAverageZero changes no gap a vote sees, and the best guess averages
// 0 in each group: the direction the image-by-image steps are slowest in.
// It relies on every image having the same starting assumption.
func shiftToAverageZero(strength []float64, group []int, groupCount int) {
	sum := make([]float64, groupCount)
	size := make([]float64, groupCount)
	for i, s := range strength {
		sum[group[i]] += s
		size[group[i]]++
	}
	for i := range strength {
		strength[i] -= sum[group[i]] / size[group[i]]
	}
}

// logLikelihood counts a tie as half a win and half a loss (Weng & Lin 2011,
// eq. 51).
func logLikelihood(votes []Vote, strengths map[int64]float64) (float64, error) {
	total := 0.0
	for _, v := range votes {
		score, err := v.Outcome.LeftScore()
		if err != nil {
			return 0, fmt.Errorf("vote between images %d and %d: %w", v.Left, v.Right, err)
		}
		gap := strengths[v.Left] - strengths[v.Right]
		total += score*logSigmoid(gap) + (1-score)*logSigmoid(-gap)
	}
	return total, nil
}
