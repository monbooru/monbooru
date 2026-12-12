package rank

import (
	"context"
	"math"
	"testing"
)

// fitTags fits with m's starting assumptions, to exactTolerance.
func fitTags(t *testing.T, m *Model, votes []Vote, tagsOf map[int64][]int64) Fitted {
	t.Helper()
	a, tag := m.adjustmentUncertainty, m.tagUncertainty
	f, err := fitVotes(context.Background(), votes, tagsOf, 1/(a*a), 1/(tag*tag), exactTolerance)
	if err != nil {
		t.Fatalf("fitVotes: %v", err)
	}
	return f
}

// Fit stops at fitTolerance, looser than exactTolerance. Its result must
// still be within a tiny fraction of a rank point of the exact fit: here
// 1e-5 in strength, under 0.002 points (it was about 0.00005 points on a 1M
// library).
func TestFitStopsCloseToExact(t *testing.T) {
	votes, tagsOf := taggedVotes()
	votes = append(votes, metricGateVotes()...)
	defaults, err := New(DefaultSettings(), 1.8) // taggedVotes' images average 1.8 tags
	if err != nil {
		t.Fatal(err)
	}
	for _, bt := range []*Model{newTest(t), defaults, tagSimModel} {
		got, err := bt.Fit(context.Background(), votes, tagsOf)
		if err != nil {
			t.Fatal(err)
		}
		exact := fitTags(t, bt, votes, tagsOf)
		sameFit(t, "own adjustments", got.Adjustments, exact.Adjustments, 1e-5)
		sameFit(t, "tag weights", got.Tags, exact.Tags, 1e-5)
	}
}

// Tag ids for the small examples.
const (
	tagA = 10
	tagB = 20
	tagC = 30
)

// A small case solved separately in Python by full Newton's method (the
// whole Hessian at once, not one number at a time). Image 1 has tag A, 2 has
// B, 3 has A and B, 4 has none; 1 beats 2, 3 beats 2, 1 ties 3, 4 beats 1.
// Image adjustment uncertainty 1, tag uncertainty 0.5.
func TestFitTagsMatchesReference(t *testing.T) {
	bt := modelWith(1, 0.5)
	tagsOf := map[int64][]int64{1: {tagA}, 2: {tagB}, 3: {tagA, tagB}}
	votes := []Vote{vote(1, 2, LeftWins), vote(3, 2, LeftWins), vote(1, 3, Tie), vote(4, 1, LeftWins)}
	f := fitTags(t, bt, votes, tagsOf)

	wantAdj := map[int64]Estimate{
		1: {Strength: -0.033150371041056365, Uncertainty: 0.765022125189975},
		2: {Strength: -0.6136105012354374, Uncertainty: 0.8378248664224176},
		3: {Strength: 0.24200593819837907, Uncertainty: 0.8296668926077774},
		4: {Strength: 0.4047549340781147, Uncertainty: 0.8976905263911494},
	}
	wantTags := map[int64]Estimate{
		tagA: {Strength: 0.05221389178933067, Uncertainty: 0.4629664240694869},
		tagB: {Strength: -0.09290114075926457, Uncertainty: 0.4731045863917977},
	}
	sameFit(t, "own adjustments", f.Adjustments, wantAdj, 1e-9)
	sameFit(t, "tag weights", f.Tags, wantTags, 1e-9)

	// Each image's estimate: strengths add, and so do variances.
	wantImage := map[int64]Estimate{
		1: {Strength: 0.019063520748274304, Uncertainty: 0.8942017456065906},
		2: {Strength: -0.706511641994702, Uncertainty: 0.9621738182161765},
		3: {Strength: 0.20131868922844515, Uncertainty: 1.0613731729086084},
		4: {Strength: 0.4047549340781147, Uncertainty: 0.8976905263911494},
	}
	for id, want := range wantImage {
		got := bt.Estimate(f, id, tagsOf[id])
		if !near(got.Strength, want.Strength, 1e-9) || !near(got.Uncertainty, want.Uncertainty, 1e-9) {
			t.Errorf("image %d estimate = %+v, want %+v", id, got, want)
		}
	}
	// An image without votes, with tag A: A's weight, and A's variance plus
	// an unknown own adjustment's.
	if got := bt.Estimate(f, 99, []int64{tagA}); !near(got.Strength, 0.05221389178933067, 1e-9) || !near(got.Uncertainty, 1.1019700131199976, 1e-9) {
		t.Errorf("unvoted image with tag A = %+v, want strength 0.0522, uncertainty 1.1020", got)
	}
}

// taggedVotes has ties, upsets, repeat pairs, both sides used, tags shared
// in different combinations, and one untagged image.
func taggedVotes() ([]Vote, map[int64][]int64) {
	tagsOf := map[int64][]int64{
		1: {tagA, tagB}, 2: {tagB}, 3: {tagA, tagC}, 4: {tagC}, 5: {tagA, tagB, tagC},
	}
	return mixedVotes(), tagsOf
}

// At the best fit, every number's votes balance its starting assumption:
// for an own adjustment, Σ (score − win chance) over the image's votes =
// adjustment / its starting uncertainty²; for a tag weight, the same over
// the votes where only one side has the tag, = weight / its starting
// uncertainty².
func TestFitWithTagsBalances(t *testing.T) {
	bt := modelWith(1.5, 0.4)
	votes, tagsOf := taggedVotes()
	f := fitTags(t, bt, votes, tagsOf)
	strength := func(id int64) float64 { return bt.Estimate(f, id, tagsOf[id]).Strength }
	has := func(id, tag int64) bool {
		for _, x := range tagsOf[id] {
			if x == tag {
				return true
			}
		}
		return false
	}

	adjBalance := map[int64]float64{}
	tagBalance := map[int64]float64{}
	for _, v := range votes {
		score, _ := v.Outcome.LeftScore()
		surprise := score - sigmoid(strength(v.Left)-strength(v.Right)) // left's score − win chance
		adjBalance[v.Left] += surprise
		adjBalance[v.Right] -= surprise
		for _, tag := range []int64{tagA, tagB, tagC} {
			switch {
			case has(v.Left, tag) && !has(v.Right, tag):
				tagBalance[tag] += surprise
			case has(v.Right, tag) && !has(v.Left, tag):
				tagBalance[tag] -= surprise
			}
		}
	}
	for id, b := range adjBalance {
		want := f.Adjustments[id].Strength / (1.5 * 1.5)
		if !near(b, want, 1e-8) {
			t.Errorf("image %d: votes' balance %v, want adjustment / 1.5² = %v", id, b, want)
		}
	}
	for tag, b := range tagBalance {
		want := f.Tags[tag].Strength / (0.4 * 0.4)
		if !near(b, want, 1e-8) {
			t.Errorf("tag %d: votes' balance %v, want weight / 0.4² = %v", tag, b, want)
		}
	}
}

// The own adjustments of each group of linked images average 0 at the best
// fit, with tags too, as shiftToAverageZero relies on.
func TestFitWithTagsOwnAdjustmentsAverageZero(t *testing.T) {
	groupA := []Vote{vote(1, 2, LeftWins), vote(1, 2, LeftWins), vote(2, 3, LeftWins)}
	groupB := []Vote{vote(11, 12, LeftWins), vote(13, 12, Tie)}
	tagsOf := map[int64][]int64{1: {tagA}, 2: {tagA, tagB}, 3: {tagC}, 11: {tagB}, 13: {tagA, tagC}}
	f := fitTags(t, newTest(t), append(groupA, groupB...), tagsOf)
	for name, ids := range map[string][]int64{"A": {1, 2, 3}, "B": {11, 12, 13}} {
		total := 0.0
		for _, id := range ids {
			total += f.Adjustments[id].Strength
		}
		if !near(total, 0, 1e-9) {
			t.Errorf("group %s own adjustments add up to %v, want 0", name, total)
		}
	}
}

// A tag on every image is never on just one side of a vote, so the votes
// can't tell anything about it: it isn't fitted, and the images' strengths
// are exactly what they'd be without it.
func TestFitTagOnEveryImageTeachesNothing(t *testing.T) {
	votes := mixedVotes()
	everywhere := map[int64][]int64{}
	for id := int64(1); id <= 5; id++ {
		everywhere[id] = []int64{tagA}
	}
	f := fitTags(t, newTest(t), votes, everywhere)
	if _, ok := f.Tags[tagA]; ok {
		t.Errorf("a tag on every image was fitted: %+v", f.Tags[tagA])
	}
	sameFit(t, "with a tag on every image", f.Adjustments, fitTags(t, newTest(t), votes, nil).Adjustments, 1e-12)
}

// An image tagsOf doesn't list has no tags, the same as an empty list.
func TestFitMissingTagsMeansUntagged(t *testing.T) {
	votes, tagsOf := taggedVotes()
	withEmpty := map[int64][]int64{}
	for id, tags := range tagsOf {
		withEmpty[id] = tags
	}
	delete(tagsOf, 2)
	withEmpty[2] = []int64{}
	a, b := fitTags(t, newTest(t), votes, tagsOf), fitTags(t, newTest(t), votes, withEmpty)
	sameFit(t, "adjustments", a.Adjustments, b.Adjustments, 1e-12)
	sameFit(t, "tags", a.Tags, b.Tags, 1e-12)
}

// The order of an image's tags, and a tag listed twice, don't change the fit.
func TestFitTagOrderAndRepeatsDontMatter(t *testing.T) {
	votes, tagsOf := taggedVotes()
	shuffled := map[int64][]int64{}
	for id, tags := range tagsOf {
		var s []int64
		for i := len(tags) - 1; i >= 0; i-- {
			s = append(s, tags[i], tags[i]) // reversed, each twice
		}
		shuffled[id] = s
	}
	a, b := fitTags(t, newTest(t), votes, tagsOf), fitTags(t, newTest(t), votes, shuffled)
	sameFit(t, "adjustments", a.Adjustments, b.Adjustments, 1e-12)
	sameFit(t, "tags", a.Tags, b.Tags, 1e-12)
}

// What the votes say about a tag carries over to images nobody has voted on:
// images with tag A keep winning and images with tag B keep losing, so a new
// image with A comes out above average and one with B below.
func TestFitTagsCarryOverToUnvotedImages(t *testing.T) {
	tagsOf := map[int64][]int64{}
	var votes []Vote
	for i := int64(0); i < 10; i++ {
		good, bad := 100+i, 200+i
		tagsOf[good], tagsOf[bad] = []int64{tagA}, []int64{tagB}
		votes = append(votes, vote(good, bad, LeftWins))
	}
	f := fitTags(t, newTest(t), votes, tagsOf)
	bt := newTest(t)
	withA, withB := bt.Estimate(f, 1, []int64{tagA}), bt.Estimate(f, 2, []int64{tagB})
	if withA.Strength <= 0 || withB.Strength >= 0 {
		t.Errorf("unvoted images: with A %+v, with B %+v; want A above 0 and B below", withA, withB)
	}
	// They know more than a brand-new image with an unknown tag, but less
	// than the voted images, whose own adjustments are known too.
	unknownTag := bt.Estimate(f, 3, []int64{tagC})
	voted := bt.Estimate(f, 100, []int64{tagA})
	if !(voted.Uncertainty < withA.Uncertainty && withA.Uncertainty < unknownTag.Uncertainty) {
		t.Errorf("uncertainties: voted %v, unvoted with A %v, unvoted with an unknown tag %v; want increasing",
			voted.Uncertainty, withA.Uncertainty, unknownTag.Uncertainty)
	}
}

// Estimate adds up strengths and variances, using the starting assumption
// for anything the fit doesn't have.
func TestEstimate(t *testing.T) {
	bt := newTest(t) // image adjustment uncertainty 2, tag uncertainty 0.5
	f := Fitted{
		Tags:        map[int64]Estimate{tagA: {Strength: 0.3, Uncertainty: 0.1}, tagB: {Strength: -0.5, Uncertainty: 0.2}},
		Adjustments: map[int64]Estimate{7: {Strength: 1, Uncertainty: 0.5}},
	}
	cases := []struct {
		name  string
		image int64
		tags  []int64
		want  Estimate
	}{
		{"nothing known", 1, nil, Estimate{0, 2}},
		{"nothing known, two tags", 1, []int64{tagC, 40}, Estimate{0, math.Sqrt(4 + 0.25 + 0.25)}},
		{"known tags, unvoted", 1, []int64{tagA, tagB}, Estimate{-0.2, math.Sqrt(0.01 + 0.04 + 4)}},
		{"known and unknown tags", 1, []int64{tagA, tagC}, Estimate{0.3, math.Sqrt(0.01 + 0.25 + 4)}},
		{"voted, untagged", 7, nil, Estimate{1, 0.5}},
		{"voted, with tags", 7, []int64{tagA, tagB, tagC}, Estimate{0.8, math.Sqrt(0.01 + 0.04 + 0.25 + 0.25)}},
	}
	for _, c := range cases {
		got := bt.Estimate(f, c.image, c.tags)
		if !near(got.Strength, c.want.Strength, 1e-12) || !near(got.Uncertainty, c.want.Uncertainty, 1e-12) {
			t.Errorf("%s: Estimate = %+v, want %+v", c.name, got, c.want)
		}
	}
	// With nothing fitted, Estimate is Start.
	for _, n := range []int{0, 1, 5, 40} {
		tags := make([]int64, n)
		for i := range tags {
			tags[i] = int64(i + 1)
		}
		if got, want := bt.Estimate(Fitted{}, 1, tags), bt.Start(n); !near(got.Uncertainty, want.Uncertainty, 1e-12) || got.Strength != 0 {
			t.Errorf("%d tags, nothing fitted: Estimate = %+v, want Start(%d) = %+v", n, got, n, want)
		}
	}
}

// The tag settings matter only when there are tags: without them, the fit is
// the untagged one whatever the tag uncertainty.
func TestFitWithoutTagsIgnoresTagUncertainty(t *testing.T) {
	votes := mixedVotes()
	a := fitTags(t, modelWith(2, 0.1), votes, nil)
	b := fitTags(t, modelWith(2, 5), votes, nil)
	sameFit(t, "untagged", a.Adjustments, b.Adjustments, 0)
	if len(a.Tags) != 0 {
		t.Errorf("untagged fit has tags: %v", a.Tags)
	}
}
