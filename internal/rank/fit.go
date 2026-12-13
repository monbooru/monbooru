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
	fitTolerance = 1e-4
	// Two heavily voted groups with few votes between them settle slowly:
	// the fit stops here, by then well under a rank point from the answer.
	fitMaxPasses = 1_000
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
	a, t := m.adjustmentUncertainty, m.tagUncertainty
	return fitVotes(ctx, votes, tagsOf, 1/(a*a), 1/(t*t), fitTolerance)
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

type match struct {
	opponent int
	score    float64
}

// fitVotes runs Newton's method one number at a time, each own adjustment
// then each tag weight, then shifts the adjustments of each group of linked
// images to average 0. An adjPrecision of 0 with no tags is maximum
// likelihood, with no starting assumption.
func fitVotes(ctx context.Context, votes []Vote, tagsOf map[int64][]int64, adjPrecision, tagPrecision, tolerance float64) (Fitted, error) {
	scores := make([]float64, len(votes))
	position := map[int64]int{}
	for k, v := range votes {
		if v.Left == v.Right {
			return Fitted{}, fmt.Errorf("image %d is compared with itself", v.Left)
		}
		score, err := v.Outcome.LeftScore()
		if err != nil {
			return Fitted{}, fmt.Errorf("vote between images %d and %d: %w", v.Left, v.Right, err)
		}
		scores[k] = score
		position[v.Left], position[v.Right] = 0, 0
	}
	// In id order, so that vote order cannot change the result.
	ids := slices.Sorted(maps.Keys(position))
	for i, id := range ids {
		position[id] = i
	}
	tagPosition := map[int64]int{}
	for _, id := range ids {
		for _, t := range tagsOf[id] {
			tagPosition[t] = 0
		}
	}
	tagIDs := slices.Sorted(maps.Keys(tagPosition))
	for i, id := range tagIDs {
		tagPosition[id] = i
	}
	imageTags := make([][]int, len(ids)) // tag positions, sorted, each once
	tagImages := make([][]int, len(tagIDs))
	for i, id := range ids {
		for _, t := range tagsOf[id] {
			imageTags[i] = append(imageTags[i], tagPosition[t])
		}
		slices.Sort(imageTags[i])
		imageTags[i] = slices.Compact(imageTags[i])
		for _, t := range imageTags[i] {
			tagImages[t] = append(tagImages[t], i)
		}
	}

	matches := make([][]match, len(ids))
	// tagVotes[t] lists the votes where only one side has tag t, as k when
	// it's the left image and ^k (that is, −k−1) when it's the right.
	tagVotes := make([][]int32, len(tagIDs))
	left, right := make([]int, len(votes)), make([]int, len(votes))
	for k, v := range votes {
		l, r := position[v.Left], position[v.Right]
		left[k], right[k] = l, r
		matches[l] = append(matches[l], match{opponent: r, score: scores[k]})
		matches[r] = append(matches[r], match{opponent: l, score: 1 - scores[k]})
		lt, rt := imageTags[l], imageTags[r]
		for a, b := 0, 0; a < len(lt) || b < len(rt); {
			switch {
			case b == len(rt) || (a < len(lt) && lt[a] < rt[b]):
				tagVotes[lt[a]] = append(tagVotes[lt[a]], int32(k))
				a++
			case a == len(lt) || rt[b] < lt[a]:
				tagVotes[rt[b]] = append(tagVotes[rt[b]], ^int32(k))
				b++
			default:
				a++
				b++
			}
		}
	}
	tagBalance := func(strength, weight []float64, t int) (balance, certainty float64) {
		balance = -weight[t] * tagPrecision
		certainty = tagPrecision
		for _, code := range tagVotes[t] {
			k, mine := code, true
			if code < 0 {
				k, mine = ^code, false
			}
			gap, score := strength[left[k]]-strength[right[k]], scores[k]
			if !mine {
				gap, score = -gap, 1-score
			}
			win, lose := sigmoid(gap), sigmoid(-gap)
			balance += score*lose - (1-score)*win
			certainty += win * lose
		}
		return balance, certainty
	}

	group, groupCount := connectedGroups(matches)
	adjustment := make([]float64, len(ids))
	weight := make([]float64, len(tagIDs))
	strength := make([]float64, len(ids)) // adjustment + tag weights
	for range fitMaxPasses {
		if err := ctx.Err(); err != nil {
			return Fitted{}, err
		}
		largest := 0.0
		for i := range adjustment {
			balance, certainty := imageBalance(strength, adjustment, i, matches[i], adjPrecision)
			step := 0.0
			if certainty > 0 {
				step = max(-fitMaxStep, min(fitMaxStep, balance/certainty))
			}
			adjustment[i] += step
			strength[i] += step
			largest = max(largest, math.Abs(step))
		}
		for t := range weight {
			if len(tagVotes[t]) == 0 {
				continue
			}
			balance, certainty := tagBalance(strength, weight, t)
			step := 0.0
			if certainty > 0 {
				step = max(-fitMaxStep, min(fitMaxStep, balance/certainty))
			}
			weight[t] += step
			for _, i := range tagImages[t] {
				strength[i] += step
			}
			largest = max(largest, math.Abs(step))
		}
		shiftToAverageZero(adjustment, strength, group, groupCount)
		if largest < tolerance {
			break
		}
	}

	out := Fitted{Tags: map[int64]Estimate{}, Adjustments: make(map[int64]Estimate, len(ids))}
	for i, id := range ids {
		_, certainty := imageBalance(strength, adjustment, i, matches[i], adjPrecision)
		// The diagonal Laplace approximation.
		e := Estimate{Strength: adjustment[i], Uncertainty: 1 / math.Sqrt(certainty)}
		if !usable(e) {
			// Without a starting assumption, an image that never lost runs
			// off to infinity.
			return Fitted{}, fmt.Errorf("the votes can't pin down image %d's strength", id)
		}
		out.Adjustments[id] = e
	}
	for t, id := range tagIDs {
		if len(tagVotes[t]) == 0 {
			continue
		}
		_, certainty := tagBalance(strength, weight, t)
		e := Estimate{Strength: weight[t], Uncertainty: 1 / math.Sqrt(certainty)}
		if !usable(e) {
			return Fitted{}, fmt.Errorf("the votes can't pin down tag %d's weight", id)
		}
		out.Tags[id] = e
	}
	return out, nil
}

func imageBalance(strength, adjustment []float64, i int, matches []match, priorPrecision float64) (balance, certainty float64) {
	balance = -adjustment[i] * priorPrecision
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
func shiftToAverageZero(adjustment, strength []float64, group []int, groupCount int) {
	sum := make([]float64, groupCount)
	size := make([]float64, groupCount)
	for i, a := range adjustment {
		sum[group[i]] += a
		size[group[i]]++
	}
	for i := range adjustment {
		shift := sum[group[i]] / size[group[i]]
		adjustment[i] -= shift
		strength[i] -= shift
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