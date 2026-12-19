package rank

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// tagSimModel's starting uncertainties are both the model's assumptions and
// what the simulated truth is drawn from, so a well-calibrated fit puts about
// 95% of true strengths within 2 standard deviations.
var tagSimModel = modelWith(1, 0.25)

// With tags, the fit should rank images nobody voted on (from their tags
// alone), rank voted images better than without tags, and keep its
// uncertainty honest whatever an image's tag count.
//
// 3,000 images with 8 to 24 of 300 Zipf-distributed tags, 3,000 pairs shown
// (about 2 votes per image; about 500 images get none). Measured over seeds
// 1–10 (truth and votes from different seeds): images without votes
// correlated 0.475–0.579 with the truth; voted images 0.698–0.744, against
// 0.580–0.619 without tags; and 94.7–95.6% of images were within 2 standard
// deviations, 94.2–96.4% in each tag-count group.
func TestFitTagsSimulated(t *testing.T) {
	bt := tagSimModel
	lib := newTaggedLibrary(rand.New(rand.NewPCG(502, 754)), 3000, 300, 8, 24, bt)
	votes := simulateVotes(rand.New(rand.NewPCG(754, 502)), lib.truth, 3000, tiesAndSkips)
	f, err := bt.Fit(context.Background(), votes, lib.tagsOfVoted(votes))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := bt.Fit(context.Background(), votes, nil)
	if err != nil {
		t.Fatal(err)
	}

	var unvotedEst, unvotedTruth, votedEst, votedTruth, votedPlain []float64
	groupOf := func(tags int) int { return min(2, (tags-8)/6) } // 8–13, 14–19, 20–24 tags
	var within, count [3]int
	for i, truth := range lib.truth {
		id := int64(i + 1)
		e := bt.Estimate(f, id, lib.tags[i])
		if _, voted := f.Adjustments[id]; voted {
			votedEst, votedTruth = append(votedEst, e.Strength), append(votedTruth, truth)
			votedPlain = append(votedPlain, plain.Adjustments[id].Strength)
		} else {
			unvotedEst, unvotedTruth = append(unvotedEst, e.Strength), append(unvotedTruth, truth)
		}
		g := groupOf(len(lib.tags[i]))
		count[g]++
		if math.Abs(e.Strength-truth) <= 2*e.Uncertainty {
			within[g]++
		}
	}
	if len(unvotedEst) < 100 {
		t.Fatalf("only %d images without votes, want a few hundred to check", len(unvotedEst))
	}
	if c := correlation(unvotedEst, unvotedTruth); c < 0.4 {
		t.Errorf("images without votes: correlation with the truth = %v, want at least 0.4", c)
	}
	tagged, untagged := correlation(votedEst, votedTruth), correlation(votedPlain, votedTruth)
	if tagged < untagged+0.05 {
		t.Errorf("voted images: correlation %v with tags, %v without; want tags to add at least 0.05", tagged, untagged)
	}
	allWithin, all := 0, 0
	for g := range within {
		allWithin += within[g]
		all += count[g]
		if share := float64(within[g]) / float64(count[g]); share < 0.92 {
			t.Errorf("tag-count group %d: %.1f%% within 2 standard deviations, want about 95%%", g, 100*share)
		}
	}
	if share := float64(allWithin) / float64(all); share < 0.93 {
		t.Errorf("%.1f%% of images within 2 standard deviations, want about 95%%", 100*share)
	}
}

// BenchmarkFitTags times the refit with tags in a 1M-image library with 10k
// tags (20 to 60 per image, Zipf-distributed, so 40 on average; the truth is
// drawn assuming 40 and the fit uses the measured average), and then
// estimating every
// image from the result, as storing the ranks would need. It reports how
// many tags and images got fitted and the time to estimate all 1M images.
// Run with:
//
//	go test -run '^$' -bench BenchmarkFitTags -benchmem ./internal/rank/
func BenchmarkFitTags(b *testing.B) {
	const library = 1_000_000
	truthModel, err := New(DefaultSettings(), 40)
	if err != nil {
		b.Fatal(err)
	}
	lib := newTaggedLibrary(rand.New(rand.NewPCG(502, 754)), library, 10_000, 20, 60, truthModel)
	bt, err := New(DefaultSettings(), lib.averageTags())
	if err != nil {
		b.Fatal(err)
	}
	for _, shown := range []int{1_000, 10_000, 100_000} {
		b.Run(fmt.Sprintf("%d_pairs_shown", shown), func(b *testing.B) {
			votes := simulateVotes(rand.New(rand.NewPCG(754, 502)), lib.truth, shown, tiesAndSkips)
			tagsOf := lib.tagsOfVoted(votes)
			var f Fitted
			for b.Loop() {
				if f, err = bt.Fit(context.Background(), votes, tagsOf); err != nil {
					b.Fatal(err)
				}
			}
			start := time.Now()
			estimates := make([]float64, library)
			for i := range estimates {
				estimates[i] = bt.Estimate(f, int64(i+1), lib.tags[i]).Strength
			}
			b.ReportMetric(time.Since(start).Seconds(), "estimate_all_s")
			b.ReportMetric(float64(len(f.Tags)), "tags_fitted")
			b.ReportMetric(float64(len(f.Adjustments)), "images_fitted")
			sample := slices.Clone(estimates[:100_000])
			b.ReportMetric(correlation(sample, lib.truth[:100_000]), "corr_first_100k")
		})
	}
}
