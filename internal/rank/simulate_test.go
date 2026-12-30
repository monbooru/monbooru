package rank

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestFitRecoversSimulatedStrengths(t *testing.T) {
	truth := spacedTruth(40)
	votes := simulateVotes(rand.New(rand.NewPCG(502, 754)), truth, 4000, sidesOnly)
	fit := fitStrengths(t, votes, testAdjustment)

	fitted := make([]float64, len(truth))
	withinTwo := 0
	for i, want := range truth {
		got := fit[int64(i+1)]
		fitted[i] = got.Strength
		miss := math.Abs(got.Strength - want)
		if miss > 4*got.Uncertainty {
			t.Errorf("image %d: fitted %v +- %v, truth %v: more than 4 standard deviations off", i+1, got.Strength, got.Uncertainty, want)
		}
		if miss <= 2*got.Uncertainty {
			withinTwo++
		}
	}
	if c := correlation(truth, fitted); c < 0.98 {
		t.Errorf("correlation with the truth = %v, want at least 0.98", c)
	}

	if share := float64(withinTwo) / float64(len(truth)); share < 0.85 {
		t.Errorf("%.0f%% of images within 2 standard deviations of the truth, want about 95%%", 100*share)
	}
}

func TestFitWithTiesAndSkips(t *testing.T) {
	truth := spacedTruth(40)
	votes := simulateVotes(rand.New(rand.NewPCG(502, 754)), truth, 4000, tiesAndSkips)
	fit := fitStrengths(t, votes, testAdjustment)

	fitted := make([]float64, len(truth))
	withinTwo := 0
	for i, want := range truth {
		got := fit[int64(i+1)]
		fitted[i] = got.Strength
		if math.Abs(got.Strength-want) <= 2*got.Uncertainty {
			withinTwo++
		}
	}
	if c := correlation(truth, fitted); c < 0.98 {
		t.Errorf("correlation with the truth = %v, want at least 0.98", c)
	}
	if got := slope(truth, fitted); got < 0.95 || got > 1.15 {
		t.Errorf("fitted / true strength = %v, want about 1.06 (0.95 to 1.15)", got)
	}
	if share := float64(withinTwo) / float64(len(truth)); share < 0.85 {
		t.Errorf("%.0f%% of images within 2 standard deviations of the truth, want about 95%%", 100*share)
	}
}

func TestQuickUpdateTracksSimulatedStrengths(t *testing.T) {
	bt := newTest(t)
	truth := spacedTruth(40)
	votes := simulateVotes(rand.New(rand.NewPCG(502, 754)), truth, 4000, tiesAndSkips)

	estimates := map[int64]Estimate{}
	get := func(id int64) Estimate {
		if e, ok := estimates[id]; ok {
			return e
		}
		return bt.Start(0)
	}
	for _, v := range votes {
		l, r, err := bt.Update(get(v.Left), get(v.Right), v.Outcome)
		if err != nil {
			t.Fatal(err)
		}
		estimates[v.Left], estimates[v.Right] = l, r
	}

	fit := fitStrengths(t, votes, testAdjustment)
	quick := make([]float64, len(truth))
	refit := make([]float64, len(truth))
	for i := range truth {
		quick[i] = estimates[int64(i+1)].Strength
		refit[i] = fit[int64(i+1)].Strength
	}
	if c := correlation(truth, quick); c < 0.95 {
		t.Errorf("quick update's correlation with the truth = %v, want at least 0.95", c)
	}
	if c := correlation(refit, quick); c < 0.95 {
		t.Errorf("quick update's correlation with the refit = %v, want at least 0.95", c)
	}
}

func TestFitSparseVotes(t *testing.T) {
	rng := rand.New(rand.NewPCG(502, 754))
	truth := make([]float64, 2000)
	for i := range truth {
		truth[i] = rng.NormFloat64()
	}
	votes := simulateVotes(rng, truth, 2000, tiesAndSkips)
	fit := fitStrengths(t, votes, 2)

	var trueOnes, fitted []float64
	withinTwo := 0
	for id, s := range fit {
		if math.IsNaN(s.Strength) || math.IsInf(s.Strength, 0) || !(s.Uncertainty > 0) || s.Uncertainty > 2 {
			t.Fatalf("image %d = %+v, want a finite strength and 0 < uncertainty <= 2", id, s)
		}
		if math.Abs(s.Strength) > 3 {
			t.Errorf("image %d strength = %v from a handful of votes, want it held near average", id, s.Strength)
		}
		want := truth[id-1]
		trueOnes, fitted = append(trueOnes, want), append(fitted, s.Strength)
		if math.Abs(s.Strength-want) <= 2*s.Uncertainty {
			withinTwo++
		}
	}

	if c := correlation(trueOnes, fitted); c < 0.3 {
		t.Errorf("correlation with the truth = %v, want at least 0.3", c)
	}

	if share := float64(withinTwo) / float64(len(fit)); share < 0.95 {
		t.Errorf("%.1f%% of images within 2 standard deviations of the truth, want at least 95%%", 100*share)
	}
}

func TestFitOneVoteEach(t *testing.T) {
	rng := rand.New(rand.NewPCG(502, 754))
	truth := make([]float64, 2000)
	for i := range truth {
		truth[i] = rng.NormFloat64()
	}
	votes := simulateOneVoteEach(rng, truth, tiesAndSkips)
	fit := fitStrengths(t, votes, testAdjustment)
	if len(fit) != 1000 {
		t.Errorf("%d images ranked, want the 1000 that got a vote", len(fit))
	}

	const winner, winnerUncertainty = 0.7407743930623084, 1.5793690933393363
	tieUncertainty := 1 / math.Sqrt(0.5)
	for _, v := range votes {
		l, r := fit[v.Left], fit[v.Right]
		var want [2]Estimate
		switch v.Outcome {
		case LeftWins:
			want = [2]Estimate{{Strength: winner, Uncertainty: winnerUncertainty}, {Strength: -winner, Uncertainty: winnerUncertainty}}
		case RightWins:
			want = [2]Estimate{{Strength: -winner, Uncertainty: winnerUncertainty}, {Strength: winner, Uncertainty: winnerUncertainty}}
		default:
			want = [2]Estimate{{Strength: 0, Uncertainty: tieUncertainty}, {Strength: 0, Uncertainty: tieUncertainty}}
		}
		for k, got := range [2]Estimate{l, r} {
			if !near(got.Strength, want[k].Strength, 1e-8) || !near(got.Uncertainty, want[k].Uncertainty, 1e-8) {
				t.Errorf("vote %+v: image %d = %+v, want %+v", v, [2]int64{v.Left, v.Right}[k], got, want[k])
			}
		}
	}

	var trueOnes, fitted []float64
	withinTwo := 0
	for id, s := range fit {
		trueOnes, fitted = append(trueOnes, truth[id-1]), append(fitted, s.Strength)
		if math.Abs(s.Strength-truth[id-1]) <= 2*s.Uncertainty {
			withinTwo++
		}
	}
	if c := correlation(trueOnes, fitted); c < 0.25 {
		t.Errorf("correlation with the truth = %v, want at least 0.25", c)
	}
	if share := float64(withinTwo) / float64(len(fit)); share < 0.95 {
		t.Errorf("%.1f%% of images within 2 standard deviations of the truth, want at least 95%%", 100*share)
	}
}

func simulatePicked(rng *rand.Rand, truth []float64, n int, a answerer, bt *Model, candidates int) ([]Vote, error) {
	estimates := map[int]Estimate{}
	get := func(i int) Estimate {
		if e, ok := estimates[i]; ok {
			return e
		}
		return bt.Start(0)
	}
	votes := make([]Vote, 0, n)
	pairs := make([][2]int, candidates)
	scores := make([]float64, candidates)
	for range n {
		for c := range pairs {
			i := rng.IntN(len(truth))
			j := rng.IntN(len(truth) - 1)
			if j >= i {
				j++
			}
			pairs[c] = [2]int{i, j}
			scores[c] = PairInformation(get(i), get(j))
		}
		picked := pairs[PickBest(scores, rng)]
		i, j := picked[0], picked[1]
		o, skipped := a.Answer(rng, truth[i]-truth[j])
		if skipped {
			continue
		}
		l, r, err := bt.Update(get(i), get(j), o)
		if err != nil {
			return nil, err
		}
		estimates[i], estimates[j] = l, r
		votes = append(votes, Vote{Left: int64(i + 1), Right: int64(j + 1), Outcome: o})
	}
	return votes, nil
}

func TestSimulatePicked(t *testing.T) {
	bt := newTest(t)
	truth := spacedTruth(300)
	votes, err := simulatePicked(rand.New(rand.NewPCG(502, 754)), truth, 1000, sidesOnly, bt, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(votes) != 1000 {
		t.Fatalf("%d votes from 1000 pairs shown with no skips, want 1000", len(votes))
	}
	for _, v := range votes {
		if v.Left == v.Right || v.Left < 1 || v.Left > 300 || v.Right < 1 || v.Right > 300 {
			t.Fatalf("vote %+v: want two different images with ids 1 to 300", v)
		}
	}
	votes, err = simulatePicked(rand.New(rand.NewPCG(502, 754)), truth, 1000, tiesAndSkips, bt, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(votes) >= 1000 || len(votes) == 0 {
		t.Fatalf("%d votes from 1000 pairs shown with skips, want some but fewer than 1000", len(votes))
	}
}

func TestPickedPairsBeatRandomPairs(t *testing.T) {
	rng := rand.New(rand.NewPCG(502, 754))
	truth := make([]float64, 500)
	for i := range truth {
		truth[i] = rng.NormFloat64()
	}
	const shown = 2000
	bt := newTest(t)

	picked, err := simulatePicked(rand.New(rand.NewPCG(754, 502)), truth, shown, tiesAndSkips, bt, 100)
	if err != nil {
		t.Fatal(err)
	}
	random := simulateVotes(rand.New(rand.NewPCG(754, 502)), truth, shown, tiesAndSkips)

	score := func(name string, votes []Vote) float64 {
		fitted, err := bt.Fit(context.Background(), votes, nil)
		if err != nil {
			t.Fatalf("%s: Fit: %v", name, err)
		}
		fit := fitted.Adjustments
		all := make([]float64, len(truth))
		withinTwo := 0
		for id, e := range fit {
			all[id-1] = e.Strength
			if math.Abs(e.Strength-truth[id-1]) <= 2*e.Uncertainty {
				withinTwo++
			}
		}
		if share := float64(withinTwo) / float64(len(fit)); share < 0.9 {
			t.Errorf("%s: %.1f%% of images within 2 standard deviations of the truth, want about 95%%", name, 100*share)
		}
		return correlation(truth, all)
	}
	r, p := score("random pairs", random), score("picked pairs", picked)
	if p <= r {
		t.Errorf("correlation with the truth: picked pairs %v, random pairs %v; want picked to do better", p, r)
	}
}

func BenchmarkFit(b *testing.B) {
	const library = 1_000_000
	rng := rand.New(rand.NewPCG(502, 754))
	truth := make([]float64, library)
	for i := range truth {
		truth[i] = rng.NormFloat64()
	}
	pools := []struct {
		name   string
		images int
	}{
		{"whole_library", library},
		{"one_5k_search", 5_000},
	}
	for _, shown := range []int{100, 1_000, 10_000, 100_000} {
		for _, pool := range pools {
			b.Run(fmt.Sprintf("%d_pairs_shown/%s", shown, pool.name), func(b *testing.B) {
				poolTruth := truth[:pool.images]
				sortedTruth := slices.Sorted(slices.Values(poolTruth))
				vs := simulateVotes(rand.New(rand.NewPCG(754, 502)), poolTruth, shown, tiesAndSkips)
				bt := newTest(b)
				var fitted Fitted
				for b.Loop() {
					var err error
					if fitted, err = bt.Fit(context.Background(), vs, nil); err != nil {
						b.Fatal(err)
					}
				}
				fit := fitted.Adjustments // no tags: an image's estimate is its own adjustment
				avgUncertainty, impliedRange, withinRange := accuracy(fit, poolTruth, sortedTruth)
				b.ReportMetric(float64(len(fit)), "ranked_images")
				b.ReportMetric(avgUncertainty, "avg_uncertainty")
				b.ReportMetric(RDFromUncertainty(avgUncertainty), "avg_RD")
				b.ReportMetric(100*impliedRange, "implied_range_%")
				b.ReportMetric(100*withinRange, "truth_in_range_%")
			})
		}
	}
}
