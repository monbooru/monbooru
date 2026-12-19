package rank

import (
	"math"
	"math/rand/v2"
	"slices"
	"sort"
)

type answerer struct{ Threshold float64 }

var (
	tiesAndSkips = answerer{Threshold: 0.56}

	sidesOnly = answerer{}
)

func (a answerer) Answer(rng *rand.Rand, gap float64) (o Outcome, skipped bool) {
	u := rng.Float64()
	felt := gap + math.Log(u/(1-u))
	switch {
	case felt > a.Threshold:
		return LeftWins, false
	case felt < -a.Threshold:
		return RightWins, false
	case rng.IntN(2) == 0:
		return Tie, false
	default:
		return 0, true
	}
}

func simulateVotes(rng *rand.Rand, truth []float64, n int, a answerer) []Vote {
	votes := make([]Vote, 0, n)
	for range n {
		i := rng.IntN(len(truth))
		j := rng.IntN(len(truth) - 1)
		if j >= i {
			j++
		}
		if o, skipped := a.Answer(rng, truth[i]-truth[j]); !skipped {
			votes = append(votes, Vote{Left: int64(i + 1), Right: int64(j + 1), Outcome: o})
		}
	}
	return votes
}

func simulateOneVoteEach(rng *rand.Rand, truth []float64, a answerer) []Vote {
	order := rng.Perm(len(truth))
	voted := order[:len(order)/2]
	votes := make([]Vote, 0, len(voted)/2)
	for k := 0; k+1 < len(voted); k += 2 {
		i, j := voted[k], voted[k+1]
		for {
			if o, skipped := a.Answer(rng, truth[i]-truth[j]); !skipped {
				votes = append(votes, Vote{Left: int64(i + 1), Right: int64(j + 1), Outcome: o})
				break
			}
		}
	}
	return votes
}

func spacedTruth(n int) []float64 {
	truth := make([]float64, n)
	for i := range truth {
		truth[i] = -2 + 4*float64(i)/float64(n-1)
	}
	return truth
}

func correlation(a, b []float64) float64 {
	meanA, meanB := mean(a), mean(b)
	var cov, varA, varB float64
	for i := range a {
		cov += (a[i] - meanA) * (b[i] - meanB)
		varA += (a[i] - meanA) * (a[i] - meanA)
		varB += (b[i] - meanB) * (b[i] - meanB)
	}
	return cov / math.Sqrt(varA*varB)
}

func slope(a, b []float64) float64 {
	meanA, meanB := mean(a), mean(b)
	var cov, varA float64
	for i := range a {
		cov += (a[i] - meanA) * (b[i] - meanB)
		varA += (a[i] - meanA) * (a[i] - meanA)
	}
	return cov / varA
}

func mean(x []float64) float64 {
	total := 0.0
	for _, v := range x {
		total += v
	}
	return total / float64(len(x))
}

func accuracy(estimates map[int64]Estimate, truth, sortedTruth []float64) (avgUncertainty, impliedRange, withinRange float64) {
	for id, e := range estimates {
		avgUncertainty += e.Uncertainty
		if t := truth[id-1]; math.Abs(t-e.Strength) <= e.Uncertainty {
			withinRange++
		}
	}
	n := float64(len(estimates))
	avgUncertainty, withinRange = avgUncertainty/n, withinRange/n

	middle := mean(sortedTruth)
	inside := sort.SearchFloat64s(sortedTruth, middle+avgUncertainty) - sort.SearchFloat64s(sortedTruth, middle-avgUncertainty)
	return avgUncertainty, float64(inside) / float64(len(sortedTruth)), withinRange
}

// taggedLibrary is a library of images with tags and known true strengths.
// Image i has id i+1; tag t has id t+1.
type taggedLibrary struct {
	tags  [][]int64 // tags[i]: image i's tag ids, each once, sorted
	truth []float64 // truth[i]: image i's true strength
}

// newTaggedLibrary makes n images with minTags to maxTags tags each (picked
// evenly), from numTags tags whose commonness follows a Zipf curve: the k-th
// most common is on about c/k of images, capped at half of them, with c set
// so an image has (minTags + maxTags) / 2 tags on average. True strengths
// come from the same bell curves as model m assumes: each tag weight and
// each image's own adjustment with m's starting uncertainties.
func newTaggedLibrary(rng *rand.Rand, n, numTags, minTags, maxTags int, m *Model) taggedLibrary {
	meanTags := float64(minTags+maxTags) / 2
	share := func(c float64, k int) float64 { return math.Min(0.5, c/float64(k)) }
	lo, hi := 0.0, float64(numTags)
	for range 100 { // c by bisection
		c, total := (lo+hi)/2, 0.0
		for k := 1; k <= numTags; k++ {
			total += share(c, k)
		}
		if total < meanTags {
			lo = c
		} else {
			hi = c
		}
	}
	cumulative := make([]float64, numTags)
	running := 0.0
	for k := range cumulative {
		running += share(lo, k+1)
		cumulative[k] = running
	}
	weight := make([]float64, numTags)
	for t := range weight {
		weight[t] = m.tagUncertainty * rng.NormFloat64()
	}
	lib := taggedLibrary{tags: make([][]int64, n), truth: make([]float64, n)}
	for i := range lib.tags {
		k := minTags + rng.IntN(maxTags-minTags+1)
		chosen := make([]int64, 0, k)
		for len(chosen) < k {
			t := sort.SearchFloat64s(cumulative, rng.Float64()*running)
			id := int64(t + 1)
			if !slices.Contains(chosen, id) {
				chosen = append(chosen, id)
				lib.truth[i] += weight[t]
			}
		}
		slices.Sort(chosen)
		lib.tags[i] = chosen
		lib.truth[i] += m.adjustmentUncertainty * rng.NormFloat64()
	}
	return lib
}

// averageTags is the library's average number of tags per image, as New
// wants it.
func (lib taggedLibrary) averageTags() float64 {
	total := 0
	for _, tags := range lib.tags {
		total += len(tags)
	}
	return float64(total) / float64(len(lib.tags))
}

// tagsOfVoted is the tags of every image in votes, as Fit wants them.
func (lib taggedLibrary) tagsOfVoted(votes []Vote) map[int64][]int64 {
	out := map[int64][]int64{}
	for _, v := range votes {
		out[v.Left], out[v.Right] = lib.tags[v.Left-1], lib.tags[v.Right-1]
	}
	return out
}
