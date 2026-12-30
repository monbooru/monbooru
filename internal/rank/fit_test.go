package rank

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
)

func vote(left, right int64, o Outcome) Vote {
	return Vote{Left: left, Right: right, Outcome: o}
}

// exactTolerance is the stopping tolerance for tests that check worked
// values to 1e-8 or closer: far tighter than Fit's fitTolerance, so the fit
// itself can't be what makes them miss. The solver usually stops first, at
// the limits of floating-point precision.
const exactTolerance = 1e-12

// onePoint is one rank point in strength units: how close Fit, stopping at
// fitTolerance, must stay to the exact fit.
const onePoint = 1 / pointsPerStrength

// noPrior is a starting uncertainty so wide that the fit is maximum
// likelihood, as if there were no starting assumption, to well within these
// tests' tolerances. The refit itself always needs one.
const noPrior = 1e4

// fitStrengths runs the refit without tags, with the given starting
// uncertainty, and returns its estimates.
func fitStrengths(t *testing.T, votes []Vote, startUncertainty float64) map[int64]Estimate {
	t.Helper()
	got, err := fitVotes(context.Background(), Fitted{}, votes, nil, 1/(startUncertainty*startUncertainty), 1, exactTolerance)
	if err != nil {
		t.Fatalf("fitVotes: %v", err)
	}
	return got.Adjustments
}

func strengthsOf(estimates map[int64]Estimate) map[int64]float64 {
	out := make(map[int64]float64, len(estimates))
	for id, s := range estimates {
		out[id] = s.Strength
	}
	return out
}

func sameFit(t *testing.T, name string, got, want map[int64]Estimate, tolerance float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: %d images, want %d", name, len(got), len(want))
	}
	for id, w := range want {
		g, ok := got[id]
		if !ok || !near(g.Strength, w.Strength, tolerance) || !near(g.Uncertainty, w.Uncertainty, tolerance) {
			t.Errorf("%s: image %d = %+v, want %+v", name, id, g, w)
		}
	}
}

func metricGateVotes() []Vote {
	wins := [4][4]int{
		{0, 2, 3, 1},
		{1, 0, 2, 2},
		{0, 1, 0, 3},
		{2, 1, 0, 0},
	}
	var votes []Vote
	for i := range wins {
		for j := range wins[i] {
			for range wins[i][j] {
				votes = append(votes, vote(int64(i+1), int64(j+1), LeftWins))
			}
		}
	}
	return votes
}

func mixedVotes() []Vote {
	return []Vote{
		vote(1, 2, LeftWins), vote(2, 1, RightWins), vote(1, 3, Tie),
		vote(3, 2, LeftWins), vote(2, 4, RightWins), vote(4, 1, LeftWins),
		vote(5, 1, RightWins), vote(5, 4, Tie), vote(3, 5, LeftWins),
		vote(2, 3, Tie), vote(4, 3, RightWins), vote(1, 5, LeftWins),
	}
}

func balances(t *testing.T, votes []Vote, strengths map[int64]float64) map[int64]float64 {
	t.Helper()
	out := map[int64]float64{}
	for _, v := range votes {
		score, err := v.Outcome.LeftScore()
		if err != nil {
			t.Fatal(err)
		}
		p := sigmoid(strengths[v.Left] - strengths[v.Right])
		out[v.Left] += score - p
		out[v.Right] += (1 - score) - (1 - p)
	}
	return out
}

func TestFitWithoutPriorMatchesMetricGate(t *testing.T) {
	votes := metricGateVotes()
	fit := fitStrengths(t, votes, noPrior)
	want := map[int64]float64{1: 0.530181, 2: 0.173512, 3: -0.173511, 4: -0.530182}
	for id, w := range want {
		if got := fit[id].Strength; !near(got, w, 2e-5) {
			t.Errorf("image %d strength = %v, want %v", id, got, w)
		}
	}
	strengths := strengthsOf(fit)

	if got := sigmoid(strengths[1] - strengths[2]); !near(got, 0.5882, 5e-5) {
		t.Errorf("P(Alpha beats Bravo) = %v, want 0.5882", got)
	}
	if got := sigmoid(strengths[1] - strengths[4]); !near(got, 0.7428, 5e-5) {
		t.Errorf("P(Alpha beats Delta) = %v, want 0.7428", got)
	}

	ll, err := logLikelihood(votes, strengths)
	if err != nil {
		t.Fatal(err)
	}
	if !near(ll, -11.6197, 5e-5) {
		t.Errorf("log-likelihood = %v, want -11.6197", ll)
	}
	if !near(-2*ll, 23.2393, 1e-4) {
		t.Errorf("deviance = %v, want 23.2393", -2*ll)
	}
}

func TestFitWithoutPriorObservedEqualsExpected(t *testing.T) {
	for name, votes := range map[string][]Vote{"MetricGate": metricGateVotes(), "mixed": mixedVotes()} {
		strengths := strengthsOf(fitStrengths(t, votes, noPrior))
		for id, b := range balances(t, votes, strengths) {
			if !near(b, 0, 1e-7) {
				t.Errorf("%s: image %d observed - expected = %v, want 0", name, id, b)
			}
		}
	}
}

func TestFitWithPriorBalancesVotesAndAssumption(t *testing.T) {
	sets := map[string][]Vote{
		"MetricGate": metricGateVotes(),
		"mixed":      mixedVotes(),
		"one vote":   {vote(1, 2, LeftWins)},
		"undefeated": {vote(1, 2, LeftWins), vote(1, 3, LeftWins), vote(2, 3, Tie)},
	}
	for name, votes := range sets {
		for _, startUncertainty := range []float64{0.5, 1, 2, 5} {
			strengths := strengthsOf(fitStrengths(t, votes, startUncertainty))
			for id, b := range balances(t, votes, strengths) {
				if want := strengths[id] / (startUncertainty * startUncertainty); !near(b, want, 1e-7) {
					t.Errorf("%s, start uncertainty %v: image %d observed - expected = %v, want strength/StartUncertainty^2 = %v",
						name, startUncertainty, id, b, want)
				}
			}
		}
	}
}

func TestFitWithPriorAveragesZero(t *testing.T) {
	for name, votes := range map[string][]Vote{"MetricGate": metricGateVotes(), "mixed": mixedVotes()} {
		fit := fitStrengths(t, votes, 2)
		total := 0.0
		for _, s := range fit {
			total += s.Strength
		}
		if mean := total / float64(len(fit)); !near(mean, 0, 1e-9) {
			t.Errorf("%s: mean strength = %v, want 0", name, mean)
		}
	}
}

func TestFitOneVote(t *testing.T) {
	fit := fitStrengths(t, []Vote{vote(7, 9, RightWins)}, 2)
	sameFit(t, "one vote", fit, map[int64]Estimate{
		9: {Strength: 0.7407743930623084, Uncertainty: 1.5793690933393363},
		7: {Strength: -0.7407743930623084, Uncertainty: 1.5793690933393363},
	}, 1e-8)

	if got := math.Round(RankFromStrength(fit[9].Strength)); got != 1629 {
		t.Errorf("winner's rank = %v, want 1629", got)
	}
}

func TestFitWideningPriorApproachesNoPrior(t *testing.T) {
	votes := metricGateVotes()
	widest := fitStrengths(t, votes, noPrior)
	previous := math.Inf(1)
	for _, startUncertainty := range []float64{0.5, 1, 2, 10, 100, 1000} {
		fit := fitStrengths(t, votes, startUncertainty)
		largest := 0.0
		for id, s := range fit {
			largest = math.Max(largest, math.Abs(s.Strength-widest[id].Strength))
		}
		if largest >= previous {
			t.Errorf("start uncertainty %v: %v from the no-prior fit, not closer than before (%v)", startUncertainty, largest, previous)
		}
		previous = largest
	}
	if previous > 1e-5 {
		t.Errorf("start uncertainty 1000 is %v from the no-prior fit, want almost 0", previous)
	}
}

func TestFitIgnoresVoteOrderAndSides(t *testing.T) {
	votes := append(metricGateVotes(), mixedVotes()...)
	want := fitStrengths(t, votes, 2)

	rng := rand.New(rand.NewPCG(502, 754))
	for round := range 5 {
		shuffled := append([]Vote(nil), votes...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		for i, v := range shuffled {
			if rng.IntN(2) == 0 {
				shuffled[i] = flipSides(v)
			}
		}
		sameFit(t, fmt.Sprintf("shuffle %d", round), fitStrengths(t, shuffled, 2), want, 1e-8)
	}
}

func flipSides(v Vote) Vote {
	switch v.Outcome {
	case LeftWins:
		v.Outcome = RightWins
	case RightWins:
		v.Outcome = LeftWins
	}
	v.Left, v.Right = v.Right, v.Left
	return v
}

func TestFitTiesAreHalfWins(t *testing.T) {
	cases := []struct {
		name       string
		ties, wins []Vote
	}{
		{"two ties = a win and a loss",
			[]Vote{vote(1, 2, Tie), vote(1, 2, Tie)},
			[]Vote{vote(1, 2, LeftWins), vote(1, 2, RightWins)}},
		{"a win and two ties = two wins and a loss",
			[]Vote{vote(1, 2, LeftWins), vote(1, 2, Tie), vote(2, 1, Tie)},
			[]Vote{vote(1, 2, LeftWins), vote(1, 2, LeftWins), vote(1, 2, RightWins)}},
	}
	for _, c := range cases {
		sameFit(t, c.name, fitStrengths(t, c.ties, 2), fitStrengths(t, c.wins, 2), 1e-9)
	}

	for id, s := range fitStrengths(t, []Vote{vote(1, 2, Tie), vote(2, 3, Tie), vote(3, 1, Tie)}, 2) {
		if !near(s.Strength, 0, 1e-12) {
			t.Errorf("only ties: image %d strength = %v, want 0", id, s.Strength)
		}
	}
}

func TestFitSeparateGroups(t *testing.T) {
	groupA := metricGateVotes()
	groupB := []Vote{vote(11, 12, LeftWins), vote(12, 13, LeftWins), vote(11, 13, Tie)}
	together := fitStrengths(t, append(append([]Vote{}, groupA...), groupB...), 2)
	want := fitStrengths(t, groupA, 2)
	for id, s := range fitStrengths(t, groupB, 2) {
		want[id] = s
	}
	sameFit(t, "groups fitted together", together, want, 1e-8)
}

// Each group's strengths add up to the sum of their gradient entries ÷ the
// prior precision (the votes' pushes cancel within a group), so to 0 at the
// exact answer; the fit stops near the limits of floating-point precision, a
// little short of it.
func TestFitEachGroupAveragesZero(t *testing.T) {
	groupA := []Vote{vote(1, 2, LeftWins), vote(1, 2, LeftWins), vote(2, 3, LeftWins)}
	groupB := []Vote{vote(11, 12, LeftWins), vote(13, 12, Tie)}
	fit := fitStrengths(t, append(groupA, groupB...), 2)
	for name, ids := range map[string][]int64{"A": {1, 2, 3}, "B": {11, 12, 13}} {
		total := 0.0
		for _, id := range ids {
			total += fit[id].Strength
		}
		if !near(total, 0, 1e-7) {
			t.Errorf("group %s strengths add up to %v, want 0", name, total)
		}
	}
}

func TestFitUndefeatedImage(t *testing.T) {
	votes := []Vote{vote(1, 2, LeftWins), vote(3, 1, RightWins), vote(2, 3, LeftWins), vote(3, 2, LeftWins)}
	fit := fitStrengths(t, votes, 2)
	if s := fit[1].Strength; math.IsInf(s, 0) || s <= fit[2].Strength || s <= fit[3].Strength {
		t.Errorf("undefeated image = %v, want finite and above %v and %v", s, fit[2].Strength, fit[3].Strength)
	}
}

func TestFitUncertainty(t *testing.T) {
	votes := mixedVotes()
	fit := fitStrengths(t, votes, 2)
	certainty := map[int64]float64{}
	for _, v := range votes {
		p := sigmoid(fit[v.Left].Strength - fit[v.Right].Strength)
		certainty[v.Left] += p * (1 - p)
		certainty[v.Right] += p * (1 - p)
	}
	for id, c := range certainty {
		if want := 1 / math.Sqrt(c+0.25); !near(fit[id].Uncertainty, want, 1e-9) {
			t.Errorf("image %d uncertainty = %v, want %v", id, fit[id].Uncertainty, want)
		}
		if fit[id].Uncertainty >= 2 {
			t.Errorf("image %d uncertainty = %v, want less than the starting 2", id, fit[id].Uncertainty)
		}
	}

	doubled := fitStrengths(t, append(append([]Vote{}, votes...), votes...), 2)
	for id := range certainty {
		if doubled[id].Uncertainty >= fit[id].Uncertainty {
			t.Errorf("image %d: twice the votes gave uncertainty %v, not less than %v", id, doubled[id].Uncertainty, fit[id].Uncertainty)
		}
	}
}

func TestFitAnswersWhenTwoBusyGroupsBarelyMeet(t *testing.T) {
	rng := rand.New(rand.NewPCG(502, 754))
	truth := make([]float64, 30)
	for i := range truth {
		truth[i] = rng.NormFloat64()
	}

	votes := simulateVotes(rng, truth, 3750, sidesOnly)
	for _, v := range simulateVotes(rng, truth, 3750, sidesOnly) {
		votes = append(votes, vote(v.Left+30, v.Right+30, v.Outcome))
	}
	votes = append(votes, vote(1, 31, LeftWins))

	const startUncertainty = 2
	strengths := strengthsOf(fitStrengths(t, votes, startUncertainty))
	if len(strengths) != 60 {
		t.Fatalf("%d images ranked, want 60", len(strengths))
	}
	for id, b := range balances(t, votes, strengths) {
		if want := strengths[id] / (startUncertainty * startUncertainty); !near(b, want, 1e-4) {
			t.Errorf("image %d observed - expected = %v, want %v", id, b, want)
		}
	}
}

func TestFitReturnsOnlyVotedImages(t *testing.T) {
	bt := newTest(t)
	fitted, err := bt.Fit(context.Background(), []Vote{vote(5, 8, LeftWins), vote(8, 13, Tie)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := fitted.Adjustments
	_, has5 := got[5]
	_, has8 := got[8]
	_, has13 := got[13]
	if len(got) != 3 || !has5 || !has8 || !has13 {
		t.Errorf("Fit returned %v, want exactly images 5, 8 and 13", got)
	}

	if _, _, err := bt.Update(got[5], got[8], LeftWins); err != nil {
		t.Errorf("Update(Fit results): %v", err)
	}

	empty, err := bt.Fit(context.Background(), nil, nil)
	if err != nil || len(empty.Adjustments) != 0 || len(empty.Tags) != 0 {
		t.Errorf("Fit(no votes) = %+v, %v; want nothing fitted and no error", empty, err)
	}
}

func TestFitUsesSettings(t *testing.T) {
	for _, startUncertainty := range []float64{1, 2, 3} {
		bt, err := New(Settings{StartUncertainty: startUncertainty, TagShare: 0.5, PerfVariance: 0.5}, 0)
		if err != nil {
			t.Fatal(err)
		}
		fitted, err := bt.Fit(context.Background(), mixedVotes(), nil)
		if err != nil {
			t.Fatal(err)
		}
		// Half the variance is the own adjustment's: uncertainty start × √½.
		// Fit stops at fitTolerance, so it matches the exact fit closely
		// rather than exactly (see TestFitStopsCloseToExact).
		want := fitStrengths(t, mixedVotes(), startUncertainty*math.Sqrt(0.5))
		sameFit(t, fmt.Sprintf("start uncertainty %v", startUncertainty), fitted.Adjustments, want, onePoint)
	}
}

func TestFitRejectsBadVotes(t *testing.T) {
	bt := newTest(t)
	cases := map[string][]Vote{
		"image against itself": {vote(1, 2, LeftWins), vote(3, 3, LeftWins)},
		"no outcome":           {vote(1, 2, 0)},
		"unknown outcome":      {vote(1, 2, 4)},
	}
	for name, votes := range cases {
		if _, err := bt.Fit(context.Background(), votes, nil); err == nil {
			t.Errorf("%s: Fit succeeded, want an error", name)
		}
	}
}

func TestFitStopsWhenCancelled(t *testing.T) {
	bt := newTest(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := bt.Fit(ctx, metricGateVotes(), nil); !errors.Is(err, context.Canceled) {
		t.Errorf("Fit with a cancelled context: err = %v, want context.Canceled", err)
	}
}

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

func TestLogLikelihood(t *testing.T) {
	cases := []struct {
		name      string
		votes     []Vote
		strengths map[int64]float64
		want      float64
	}{
		{"coin flip", []Vote{vote(1, 2, LeftWins)}, nil, math.Log(0.5)},
		{"tie between equals", []Vote{vote(1, 2, Tie)}, nil, math.Log(0.5)},
		{"expected win", []Vote{vote(1, 2, LeftWins)}, map[int64]float64{1: 1}, math.Log(sigmoid(1))},
		{"upset", []Vote{vote(1, 2, RightWins)}, map[int64]float64{1: 1}, math.Log(sigmoid(-1))},

		{"tie", []Vote{vote(1, 2, Tie)}, map[int64]float64{1: 1}, 0.5*math.Log(sigmoid(1)) + 0.5*math.Log(sigmoid(-1))},

		{"huge upset", []Vote{vote(1, 2, RightWins)}, map[int64]float64{1: 1000}, -1000},
		{"several votes add up", []Vote{vote(1, 2, LeftWins), vote(2, 1, LeftWins)}, nil, 2 * math.Log(0.5)},
	}
	for _, c := range cases {
		got, err := logLikelihood(c.votes, c.strengths)
		if err != nil || !near(got, c.want, 1e-9) {
			t.Errorf("%s: logLikelihood = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
	if _, err := logLikelihood([]Vote{vote(1, 2, 0)}, nil); err == nil {
		t.Errorf("logLikelihood with an invalid outcome succeeded, want an error")
	}
}

func TestFitWithoutPriorMaximizesLikelihood(t *testing.T) {
	votes := mixedVotes()
	best := strengthsOf(fitStrengths(t, votes, noPrior))
	bestLL, err := logLikelihood(votes, best)
	if err != nil {
		t.Fatal(err)
	}
	for id := range best {
		for _, nudge := range []float64{-0.1, -0.01, 0.01, 0.1} {
			moved := make(map[int64]float64, len(best))
			for k, v := range best {
				moved[k] = v
			}
			moved[id] += nudge
			if ll, _ := logLikelihood(votes, moved); ll >= bestLL {
				t.Errorf("moving image %d by %v gave log-likelihood %v, not less than the fit's %v", id, nudge, ll, bestLL)
			}
		}
	}
}
