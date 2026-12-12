package rank

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
)

// How the refit searches. These only control how precisely the best guess
// is found, not what it is, so they aren't settings.
const (
	// fitMaxStep caps how far one image moves in one step (a gap of 1 is
	// 73% to 27% odds). A guard: Newton's method can overshoot wildly when
	// it starts far from the answer. Starting everyone at 0 keeps the
	// steps small, so no test case has needed it yet.
	fitMaxStep = 1.0
	// fitTolerance: stop once a whole pass moves no number further than
	// this. At 1e-7, about 10 in a million images show a rank 1 point off
	// from an exact fit (ones sitting on a rounding boundary), and no RD;
	// 1e-10 took about half again as many passes.
	fitTolerance = 1e-7
	// fitMaxPasses: give up rather than loop forever. Fits seen so far took
	// 12 to 128 passes, even for a chain of 500,000 images, so this leaves
	// plenty of room while capping a fit that never settles at seconds.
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

// match is one vote, seen from one of its images.
type match struct {
	opponent int     // the opponent's position in the fit
	score    float64 // this image's result: 1 won, ½ tie, 0 lost
}

// fitVotes is Fit with the starting assumptions given as their certainties,
// 1 / adjustmentUncertainty² and 1 / tagUncertainty², and the stopping
// tolerance given (Fit uses fitTolerance). An image
// adjustment certainty of 0, with no tags, means no starting assumption:
// plain textbook Bradley–Terry (maximum likelihood), which the tests compare
// with published examples.
//
// An image's strength is its own adjustment plus its tags' weights. It uses
// Newton's method one number at a time: each own adjustment, then each tag
// weight, moves to where its votes and its starting assumption balance,
// given everything else. For an own adjustment:
//
//	balance    = Σ (score − win chance) − adjustment / adjustmentUncertainty²
//	certainty  = Σ win chance × (1 − win chance) + 1 / adjustmentUncertainty²
//	adjustment += balance / certainty   (at most fitMaxStep either way)
//
// The sums are over the image's votes, where score is 1 for a win, ½ for a
// tie and 0 for a loss. A tag weight is the same over the votes where only
// one side has the tag, with tagUncertainty; a tag on both sides cancels out.
// After each pass, the own adjustments of each group of linked images are
// shifted to average 0 (see shiftToAverageZero), and passes repeat until
// nothing moves. At the best guess every balance is 0, and each number's
// uncertainty is 1/√certainty (a per-number approximation, known as
// "diagonal Laplace").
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
	// Number the images and tags in id order, so vote order can't change the
	// result.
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
	adjustment := make([]float64, len(ids)) // everyone starts average
	weight := make([]float64, len(tagIDs))
	strength := make([]float64, len(ids)) // adjustment + tag weights
	for pass := 0; ; pass++ {
		if pass == fitMaxPasses {
			return Fitted{}, fmt.Errorf("refit did not settle after %d passes", fitMaxPasses)
		}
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
		e := Estimate{Strength: adjustment[i], Uncertainty: 1 / math.Sqrt(certainty)}
		if !usable(e) {
			// Only possible without a starting assumption, e.g. for an image
			// that never lost, whose strength runs off to infinity.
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

// imageBalance is image i's balance and certainty for its own adjustment, at
// the current strengths (see fitVotes).
func imageBalance(strength, adjustment []float64, i int, matches []match, priorPrecision float64) (balance, certainty float64) {
	balance = -adjustment[i] * priorPrecision
	certainty = priorPrecision
	for _, m := range matches {
		gap := strength[i] - strength[m.opponent]
		// The win chance and 1 − win chance, each computed directly so
		// neither rounds to 0 while the other is close to 1.
		win, lose := sigmoid(gap), sigmoid(-gap)
		balance += m.score*lose - (1-m.score)*win // = score − win chance
		certainty += win * lose
	}
	return balance, certainty
}

// connectedGroups numbers the groups of images linked by chains of votes:
// group[i] is image i's group, from 0 to count − 1.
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

// shiftToAverageZero moves the own adjustments of each group of linked
// images, all by the same amount, so they average 0, and their strengths
// with them.
//
// Why that's always a step towards the best guess: moving a whole group
// changes no gap that any vote sees, so the votes are explained exactly as
// well; and at the best guess the group's own adjustments average 0 (their
// balances add up to Σ adjustment / adjustmentUncertainty², and each
// vote adds equal and opposite amounts to its two images, so that sum is 0).
// Tag weights don't move. Without a starting assumption only gaps matter at
// all, and average 0 is just the convention. The one-at-a-time steps are
// slowest in exactly this direction, so this saves many passes.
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

// logLikelihood is how well the strengths explain the votes: the log of the
// chance the model gave each result, added up, with a tie as half a win and
// half a loss (Weng & Lin 2011, eq. 51). 0 is a perfect fit; more negative
// is worse. Images missing from strengths count as 0. MetricGate's
// "deviance" is −2 times this.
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
