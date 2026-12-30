package rank

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// problem is the refit's problem laid out for solvers that move every
// number at once. It's L2-regularised logistic regression: each vote's gap
// is its left image's strength minus its right image's, and the starting
// assumptions are the L2 penalty.
//
// The unknowns are the voted images' own adjustments, then the tag weights.
// Each voted image's tags are listed once, in compressed sparse rows; a
// tag on both images of a vote cancels out of its gap, so no vote lists its
// tags.
type problem struct {
	imageIDs, tagIDs []int64 // sorted; image i is unknown i, tag t is unknown len(imageIDs)+t
	priorPrecision   []float64

	tagStart []int32 // image i's tags are tagList[tagStart[i]:tagStart[i+1]]
	tagList  []int32 // tag numbers, sorted within each image

	left, right []int32 // image numbers
	score       []float64

	sharedStart []int32 // vote k's shared tags are sharedList[sharedStart[k]:sharedStart[k+1]]
	sharedList  []int32

	imageSum, imagePush []float64 // one per image, reused
}

func newProblem(votes []Vote, tagsOf map[int64][]int64, adjustmentPrecision, tagPrecision float64) (*problem, error) {
	if !positiveFinite(adjustmentPrecision) || !positiveFinite(tagPrecision) {
		return nil, fmt.Errorf("prior precisions must be positive numbers, got %v and %v", adjustmentPrecision, tagPrecision)
	}
	if len(votes) > math.MaxInt32 {
		return nil, errors.New("too many votes")
	}
	p := &problem{
		left:  make([]int32, len(votes)),
		right: make([]int32, len(votes)),
		score: make([]float64, len(votes)),
	}

	imageIDs := make([]int64, 0, 2*len(votes))
	for k, v := range votes {
		if v.Left == v.Right {
			return nil, fmt.Errorf("image %d is compared with itself", v.Left)
		}
		score, err := v.Outcome.LeftScore()
		if err != nil {
			return nil, fmt.Errorf("vote between images %d and %d: %w", v.Left, v.Right, err)
		}
		p.score[k] = score
		imageIDs = append(imageIDs, v.Left, v.Right)
	}
	slices.Sort(imageIDs)
	p.imageIDs = slices.Clone(slices.Compact(imageIDs)) // a copy, so the larger list can be freed
	for k, v := range votes {
		p.left[k], p.right[k] = p.imageNumber(v.Left), p.imageNumber(v.Right)
	}

	listed := 0
	for _, id := range p.imageIDs {
		listed += len(tagsOf[id])
	}
	if listed > math.MaxInt32 {
		return nil, errors.New("too many tags on the voted images")
	}
	// A tag is listed on many images, so it's numbered through a map of the
	// distinct tags rather than by sorting every listing.
	tagNumber := make(map[int64]int32)
	for _, id := range p.imageIDs {
		for _, t := range tagsOf[id] {
			tagNumber[t] = 0
		}
	}
	p.tagIDs = make([]int64, 0, len(tagNumber))
	for t := range tagNumber {
		p.tagIDs = append(p.tagIDs, t)
	}
	slices.Sort(p.tagIDs)
	for n, t := range p.tagIDs {
		tagNumber[t] = int32(n)
	}

	p.tagStart = make([]int32, len(p.imageIDs)+1)
	p.tagList = make([]int32, 0, listed)
	for i, id := range p.imageIDs {
		start := len(p.tagList)
		for _, t := range tagsOf[id] {
			p.tagList = append(p.tagList, tagNumber[t])
		}
		mine := p.tagList[start:]
		slices.Sort(mine)
		p.tagList = p.tagList[:start+len(slices.Compact(mine))]
		p.tagStart[i+1] = int32(len(p.tagList))
	}

	// Counted first, then filled, so the list is allocated once.
	p.sharedStart = make([]int32, len(votes)+1)
	shared := 0
	for k := range votes {
		shared += countShared(p.tagsOf(p.left[k]), p.tagsOf(p.right[k]))
		if shared > math.MaxInt32 {
			return nil, errors.New("too many shared tags")
		}
		p.sharedStart[k+1] = int32(shared)
	}
	p.sharedList = make([]int32, 0, p.sharedStart[len(votes)])
	for k := range votes {
		p.sharedList = appendShared(p.sharedList, p.tagsOf(p.left[k]), p.tagsOf(p.right[k]))
	}

	images := len(p.imageIDs)
	p.priorPrecision = make([]float64, images+len(p.tagIDs))
	for j := range p.priorPrecision {
		if j < images {
			p.priorPrecision[j] = adjustmentPrecision
		} else {
			p.priorPrecision[j] = tagPrecision
		}
	}
	p.imageSum = make([]float64, images)
	p.imagePush = make([]float64, images)
	return p, nil
}

// imageNumber is a voted image's position; the image must be voted.
func (p *problem) imageNumber(id int64) int32 {
	n, _ := slices.BinarySearch(p.imageIDs, id)
	return int32(n)
}

func (p *problem) images() int   { return len(p.imageIDs) }
func (p *problem) unknowns() int { return len(p.priorPrecision) }

func (p *problem) tagsOf(image int32) []int32 {
	return p.tagList[p.tagStart[image]:p.tagStart[image+1]]
}

func (p *problem) sharedTags(vote int) []int32 {
	return p.sharedList[p.sharedStart[vote]:p.sharedStart[vote+1]]
}

func countShared(a, b []int32) int {
	n := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] < b[j]:
			i++
		case a[i] > b[j]:
			j++
		default:
			n++
			i++
			j++
		}
	}
	return n
}

func appendShared(out, a, b []int32) []int32 {
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] < b[j]:
			i++
		case a[i] > b[j]:
			j++
		default:
			out = append(out, a[i])
			i++
			j++
		}
	}
	return out
}

// sumPerImage sets p.imageSum[i] to v's own adjustment for image i plus v's
// weights for its tags: image i's strength when v is the solution.
func (p *problem) sumPerImage(v []float64) {
	weights := v[p.images():]
	for i := range p.imageSum {
		sum := v[i]
		for _, t := range p.tagsOf(int32(i)) {
			sum += weights[t]
		}
		p.imageSum[i] = sum
	}
}

// addPerImage adds p.imagePush[i] to image i's own adjustment in out and to
// each of its tags' weights.
func (p *problem) addPerImage(out []float64) {
	weights := out[p.images():]
	for i, push := range p.imagePush {
		if push == 0 {
			continue
		}
		out[i] += push
		for _, t := range p.tagsOf(int32(i)) {
			weights[t] += push
		}
	}
}

// gaps sets gap[k] to vote k's strength gap when x is the solution.
func (p *problem) gaps(x, gap []float64) {
	p.sumPerImage(x)
	for k := range gap {
		gap[k] = p.imageSum[p.left[k]] - p.imageSum[p.right[k]]
	}
}

// gradient sets g to the gradient of the objective (the votes' negative log
// likelihood plus the starting assumptions' penalty) at x, whose gaps are
// gap, and curvature[k] to each vote's win chance × lose chance.
func (p *problem) gradient(x, gap, g, curvature []float64) {
	clear(p.imagePush)
	for k, d := range gap {
		// Each computed directly, so that neither rounds to 0 while the
		// other is close to 1.
		win, lose := sigmoid(d), sigmoid(-d)
		residual := win - p.score[k]
		curvature[k] = win * lose
		p.imagePush[p.left[k]] += residual
		p.imagePush[p.right[k]] -= residual
	}
	for j := range g {
		g[j] = p.priorPrecision[j] * x[j]
	}
	p.addPerImage(g)
}

// hessianTimes sets out to the objective's Hessian times v, without forming
// the Hessian (Lin, Weng & Keerthi 2008, eq. 7). curvature is from gradient.
func (p *problem) hessianTimes(curvature, v, out []float64) {
	p.sumPerImage(v)
	clear(p.imagePush)
	for k, c := range curvature {
		push := c * (p.imageSum[p.left[k]] - p.imageSum[p.right[k]])
		p.imagePush[p.left[k]] += push
		p.imagePush[p.right[k]] -= push
	}
	for j := range out {
		out[j] = p.priorPrecision[j] * v[j]
	}
	p.addPerImage(out)
}

// hessianDiagonal sets out to the Hessian's diagonal: each unknown's
// certainty. A tag's counts only the votes where one image has it and the
// other doesn't.
func (p *problem) hessianDiagonal(curvature, out []float64) {
	clear(p.imagePush)
	for k, c := range curvature {
		p.imagePush[p.left[k]] += c
		p.imagePush[p.right[k]] += c
	}
	copy(out, p.priorPrecision)
	p.addPerImage(out)
	weights := out[p.images():]
	for k, c := range curvature {
		for _, t := range p.sharedTags(k) {
			weights[t] -= 2 * c
		}
	}
}

// votesOnOneSide counts, for each tag, the votes where one image has it and
// the other doesn't: the votes that say anything about its weight.
func (p *problem) votesOnOneSide() []int {
	perImage := make([]int, p.images())
	for k := range p.left {
		perImage[p.left[k]]++
		perImage[p.right[k]]++
	}
	out := make([]int, len(p.tagIDs))
	for i, n := range perImage {
		for _, t := range p.tagsOf(int32(i)) {
			out[t] += n
		}
	}
	for k := range p.left {
		for _, t := range p.sharedTags(k) {
			out[t] -= 2
		}
	}
	return out
}

// lossChange returns how much the votes' negative log likelihood changes
// when each gap moves from gap[k] to gap[k] + step × gapChange[k], and sets
// trial to the moved gaps. It sums each vote's own change: near the answer
// the change is far smaller than the rounding error in a total over many
// votes, so subtracting two totals would lose it.
func (p *problem) lossChange(gap, gapChange, trial []float64, step float64) float64 {
	change := 0.0
	for k, before := range gap {
		after := before + step*gapChange[k]
		trial[k] = after
		s := p.score[k]
		change -= s*logSigmoidChange(after, before) + (1-s)*logSigmoidChange(-after, -before)
	}
	return change
}

// logSigmoidChange is logSigmoid(after) − logSigmoid(before), accurate even
// when the two are nearly equal, where subtracting them would lose most of
// the digits: log σ(a) − log σ(b) = log1p(σ(−a) · expm1(a − b)).
func logSigmoidChange(after, before float64) float64 {
	d := after - before
	if math.Abs(d) > 1 {
		return logSigmoid(after) - logSigmoid(before)
	}
	return math.Log1p(sigmoid(-after) * math.Expm1(d))
}
