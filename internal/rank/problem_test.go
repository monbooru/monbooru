package rank

import (
	"math"
	"slices"
	"testing"
)

// problemVotes has ties, images on both sides, an image with no tags (4), a
// tag listed twice (image 2) and an unvoted image (99) whose tag (50) must
// not become an unknown.
func problemVotes() ([]Vote, map[int64][]int64) {
	votes := []Vote{
		vote(1, 2, LeftWins), vote(2, 3, Tie), vote(3, 1, RightWins), vote(4, 1, LeftWins),
		vote(5, 2, RightWins), vote(4, 5, Tie), vote(6, 3, LeftWins), vote(1, 6, LeftWins), vote(5, 6, RightWins),
	}
	tagsOf := map[int64][]int64{
		1: {30, 10}, 2: {10, 20, 10}, 3: {20, 30}, 5: {40, 10, 20}, 6: {30}, 99: {50},
	}
	return votes, tagsOf
}

func newTestProblem(t *testing.T) (*problem, []Vote, map[int64][]int64) {
	t.Helper()
	votes, tagsOf := problemVotes()
	p, err := newProblem(votes, tagsOf, 0.5, 4)
	if err != nil {
		t.Fatal(err)
	}
	return p, votes, tagsOf
}

// somePoint is an arbitrary solution to evaluate at.
func somePoint(p *problem) []float64 {
	x := make([]float64, p.unknowns())
	for j := range x {
		x[j] = 0.7 * math.Sin(float64(3*j+1))
	}
	return x
}

// objective is computed independently of problem: the votes' negative log
// likelihood from logLikelihood, plus the starting assumptions' penalty.
func objective(t *testing.T, p *problem, votes []Vote, tagsOf map[int64][]int64, x []float64) float64 {
	t.Helper()
	strengths := map[int64]float64{}
	for i, id := range p.imageIDs {
		s := x[i]
		seen := map[int64]bool{}
		for _, tag := range tagsOf[id] {
			if !seen[tag] {
				seen[tag] = true
				n, _ := slices.BinarySearch(p.tagIDs, tag)
				s += x[p.images()+n]
			}
		}
		strengths[id] = s
	}
	ll, err := logLikelihood(votes, strengths)
	if err != nil {
		t.Fatal(err)
	}
	penalty := 0.0
	for j, v := range x {
		penalty += p.priorPrecision[j] * v * v / 2
	}
	return -ll + penalty
}

func TestProblemLayout(t *testing.T) {
	p, votes, tagsOf := newTestProblem(t)
	if want := []int64{1, 2, 3, 4, 5, 6}; !slices.Equal(p.imageIDs, want) {
		t.Errorf("images = %v, want %v", p.imageIDs, want)
	}
	if want := []int64{10, 20, 30, 40}; !slices.Equal(p.tagIDs, want) {
		t.Errorf("tags = %v, want %v (only the voted images' tags)", p.tagIDs, want)
	}
	if p.unknowns() != 10 {
		t.Errorf("unknowns = %d, want 6 adjustments + 4 tags", p.unknowns())
	}
	has := func(id, tag int64) bool { return slices.Contains(tagsOf[id], tag) }
	for i, id := range p.imageIDs {
		var got []int64
		for _, n := range p.tagsOf(int32(i)) {
			got = append(got, p.tagIDs[n])
		}
		want := slices.Clone(tagsOf[id])
		slices.Sort(want)
		want = slices.Compact(want)
		if !slices.Equal(got, want) {
			t.Errorf("image %d tags = %v, want %v, sorted and once each", id, got, want)
		}
	}
	oneSide := p.votesOnOneSide()
	for k, v := range votes {
		if p.imageIDs[p.left[k]] != v.Left || p.imageIDs[p.right[k]] != v.Right {
			t.Errorf("vote %d is between %d and %d, want %d and %d", k, p.imageIDs[p.left[k]], p.imageIDs[p.right[k]], v.Left, v.Right)
		}
		var shared []int64
		for _, n := range p.sharedTags(k) {
			shared = append(shared, p.tagIDs[n])
		}
		var want []int64
		for _, tag := range p.tagIDs {
			if has(v.Left, tag) && has(v.Right, tag) {
				want = append(want, tag)
			}
		}
		if !slices.Equal(shared, want) {
			t.Errorf("vote %d shares %v, want %v", k, shared, want)
		}
	}
	for n, tag := range p.tagIDs {
		want := 0
		for _, v := range votes {
			if has(v.Left, tag) != has(v.Right, tag) {
				want++
			}
		}
		if oneSide[n] != want {
			t.Errorf("tag %d is on one side of %d votes, want %d", tag, oneSide[n], want)
		}
	}
}

func TestProblemRejectsBadInput(t *testing.T) {
	good := []Vote{vote(1, 2, LeftWins)}
	cases := []struct {
		name            string
		votes           []Vote
		adjustment, tag float64
	}{
		{"self-comparison", []Vote{vote(1, 1, LeftWins)}, 1, 1},
		{"invalid outcome", []Vote{vote(1, 2, 0)}, 1, 1},
		{"no adjustment prior", good, 0, 1},
		{"no tag prior", good, 1, 0},
		{"infinite prior", good, math.Inf(1), 1},
		{"NaN prior", good, 1, math.NaN()},
	}
	for _, c := range cases {
		if _, err := newProblem(c.votes, nil, c.adjustment, c.tag); err == nil {
			t.Errorf("%s: newProblem succeeded, want an error", c.name)
		}
	}
}

func TestProblemGapsCancelSharedTags(t *testing.T) {
	p, _, _ := newTestProblem(t)
	x := somePoint(p)
	gap := make([]float64, len(p.left))
	p.gaps(x, gap)
	// Vote 0: image 1 (tags 10, 30) against image 2 (tags 10, 20). Tag 10
	// is on both, so the gap is adjustment 1 + weight 30 − adjustment 2 −
	// weight 20.
	tags := p.images()
	want := x[0] + x[tags+2] - x[1] - x[tags+1]
	if !near(gap[0], want, 1e-12) {
		t.Errorf("gap of image 1 against image 2 = %v, want %v", gap[0], want)
	}
}

func TestProblemGradientMatchesFiniteDifferences(t *testing.T) {
	p, votes, tagsOf := newTestProblem(t)
	x := somePoint(p)
	gap, curvature, g := make([]float64, len(votes)), make([]float64, len(votes)), make([]float64, p.unknowns())
	p.gaps(x, gap)
	p.gradient(x, gap, g, curvature)
	const h = 1e-6
	for j := range x {
		up, down := slices.Clone(x), slices.Clone(x)
		up[j] += h
		down[j] -= h
		want := (objective(t, p, votes, tagsOf, up) - objective(t, p, votes, tagsOf, down)) / (2 * h)
		if !near(g[j], want, 1e-6) {
			t.Errorf("gradient[%d] = %v, want %v", j, g[j], want)
		}
	}
	for k, d := range gap {
		if want := sigmoid(d) * sigmoid(-d); !near(curvature[k], want, 1e-15) {
			t.Errorf("curvature[%d] = %v, want %v", k, curvature[k], want)
		}
	}
}

func TestProblemHessianTimesMatchesFiniteDifferences(t *testing.T) {
	p, votes, _ := newTestProblem(t)
	x := somePoint(p)
	n := p.unknowns()
	gradientAt := func(at []float64) ([]float64, []float64) {
		gap, curvature, g := make([]float64, len(votes)), make([]float64, len(votes)), make([]float64, n)
		p.gaps(at, gap)
		p.gradient(at, gap, g, curvature)
		return g, curvature
	}
	_, curvature := gradientAt(x)
	v := make([]float64, n)
	for j := range v {
		v[j] = math.Cos(float64(2*j + 1))
	}
	got := make([]float64, n)
	p.hessianTimes(curvature, v, got)
	const h = 1e-5
	up, down := slices.Clone(x), slices.Clone(x)
	for j := range x {
		up[j] += h * v[j]
		down[j] -= h * v[j]
	}
	gUp, _ := gradientAt(up)
	gDown, _ := gradientAt(down)
	for j := range got {
		if want := (gUp[j] - gDown[j]) / (2 * h); !near(got[j], want, 1e-7) {
			t.Errorf("(Hessian × v)[%d] = %v, want %v", j, got[j], want)
		}
	}
}

func TestProblemHessianDiagonal(t *testing.T) {
	p, votes, _ := newTestProblem(t)
	x := somePoint(p)
	n := p.unknowns()
	gap, curvature, g := make([]float64, len(votes)), make([]float64, len(votes)), make([]float64, n)
	p.gaps(x, gap)
	p.gradient(x, gap, g, curvature)
	diagonal := make([]float64, n)
	p.hessianDiagonal(curvature, diagonal)
	unit, column := make([]float64, n), make([]float64, n)
	for j := range unit {
		clear(unit)
		unit[j] = 1
		p.hessianTimes(curvature, unit, column)
		if !near(diagonal[j], column[j], 1e-12) {
			t.Errorf("diagonal[%d] = %v, want %v", j, diagonal[j], column[j])
		}
	}
}

func TestProblemLossChange(t *testing.T) {
	p, votes, tagsOf := newTestProblem(t)
	x := somePoint(p)
	direction := make([]float64, p.unknowns())
	for j := range direction {
		direction[j] = math.Cos(float64(5*j + 2))
	}
	gap, gapChange, trial := make([]float64, len(votes)), make([]float64, len(votes)), make([]float64, len(votes))
	p.gaps(x, gap)
	p.gaps(direction, gapChange) // the gaps are linear in the solution
	penalty := func(at []float64) float64 {
		total := 0.0
		for j, v := range at {
			total += p.priorPrecision[j] * v * v / 2
		}
		return total
	}
	for _, step := range []float64{1, 0.5, 1e-3} {
		moved := slices.Clone(x)
		for j := range moved {
			moved[j] += step * direction[j]
		}
		got := p.lossChange(gap, gapChange, trial, step)
		want := (objective(t, p, votes, tagsOf, moved) - penalty(moved)) - (objective(t, p, votes, tagsOf, x) - penalty(x))
		if !near(got, want, 1e-12) {
			t.Errorf("step %v: loss change = %v, want %v", step, got, want)
		}
		movedGap := make([]float64, len(votes))
		p.gaps(moved, movedGap)
		for k := range trial {
			if !near(trial[k], movedGap[k], 1e-12) {
				t.Errorf("step %v: trial gap %d = %v, want %v", step, k, trial[k], movedGap[k])
			}
		}
	}
}

func TestLogSigmoidChange(t *testing.T) {
	for _, before := range []float64{-30, -3, -0.2, 0, 0.7, 4, 30} {
		// Far apart, it's the plain difference.
		for _, d := range []float64{-5, -1.5, 2, 8} {
			after := before + d
			if got, want := logSigmoidChange(after, before), logSigmoid(after)-logSigmoid(before); !near(got, want, 1e-12) {
				t.Errorf("change from %v to %v = %v, want %v", before, after, got, want)
			}
		}
		// Close together, it keeps its digits: compare with the Taylor
		// series, d σ(−b) − d²/2 σ(b) σ(−b) + O(d³), for the difference
		// the two numbers actually have after rounding.
		for _, step := range []float64{1e-9, -1e-7, 1e-5} {
			after := before + step
			d := after - before
			got := logSigmoidChange(after, before)
			want := d*sigmoid(-before) - d*d/2*sigmoid(before)*sigmoid(-before)
			if math.Abs(got-want) > 1e-10*math.Abs(want)+math.Abs(d*d*d) {
				t.Errorf("change from %v by %v = %v, want %v", before, d, got, want)
			}
		}
	}
}
