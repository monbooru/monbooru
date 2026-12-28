package rank

import (
	"math"
	"math/rand/v2"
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
