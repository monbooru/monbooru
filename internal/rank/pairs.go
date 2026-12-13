package rank

import (
	"math"
	"math/rand/v2"
	"slices"
	"sync"
)

// PairInformation is the expected Kullback-Leibler information of a vote
// between a and b, in nats (Glickman & Jensen 2005, eq. 4). It counts a vote
// as a win or a loss, never a tie.
func PairInformation(a, b Estimate) float64 {
	nodes, weights := hermiteRule()
	return pairInformation(a, b, nodes, weights)
}

func pairInformation(a, b Estimate, nodes, weights []float64) float64 {
	gap := a.Strength - b.Strength
	spread := math.Sqrt(a.Uncertainty*a.Uncertainty + b.Uncertainty*b.Uncertainty)
	if spread == 0 {
		return 0
	}
	// E[f(gap)] = sum of w_i f(gap + sqrt(2) spread x_i) / sqrt(pi).
	var meanP, meanPLogP, meanQLogQ float64
	for i, x := range nodes {
		d := gap + math.Sqrt2*spread*x
		w := weights[i]
		p, q := sigmoid(d), sigmoid(-d)
		meanP += w * p
		meanPLogP += w * p * logSigmoid(d)
		meanQLogQ += w * q * logSigmoid(-d)
	}
	meanP /= math.SqrtPi
	meanPLogP /= math.SqrtPi
	meanQLogQ /= math.SqrtPi
	meanQ := 1 - meanP
	info := meanPLogP + meanQLogQ - xLogX(meanP) - xLogX(meanQ)
	return max(info, 0) // rounding can take it just under 0
}

func xLogX(x float64) float64 {
	if x <= 0 {
		return 0
	}
	return x * math.Log(x)
}

// The paper finds 30 points accurate enough for Bradley-Terry probabilities.
const hermitePoints = 30

var hermiteRule = sync.OnceValues(func() (nodes, weights []float64) {
	return gaussHermite(hermitePoints)
})

// gaussHermite finds the nodes as the roots of the n-th Hermite polynomial
// and the weights as Christoffel numbers, on the polynomials orthonormal for
// the weight e^(-x^2).
func gaussHermite(n int) (nodes, weights []float64) {
	// p_0 = pi^(-1/4), p_(k+1) = sqrt(2/(k+1)) x p_k - sqrt(k/(k+1)) p_(k-1).
	orthonormal := func(x float64) (pn, pnMinus1, sumSquares float64) {
		prev, cur := 0.0, math.Pow(math.Pi, -0.25)
		for k := 0; k < n; k++ {
			sumSquares += cur * cur
			next := math.Sqrt(2/float64(k+1))*x*cur - math.Sqrt(float64(k)/float64(k+1))*prev
			prev, cur = cur, next
		}
		return cur, prev, sumSquares
	}
	// All roots lie within sqrt(2n + 1) of 0.
	limit := math.Sqrt(float64(2*n+1)) + 0.5
	const step = 1e-3
	prevValue, _, _ := orthonormal(-limit)
	for x := -limit + step; x <= limit; x += step {
		value, _, _ := orthonormal(x)
		if value == 0 || math.Signbit(value) != math.Signbit(prevValue) {
			root := x
			for range 50 {
				pn, pnMinus1, _ := orthonormal(root)
				// p_n'(x) = sqrt(2n) p_(n-1)(x).
				delta := pn / (math.Sqrt(2*float64(n)) * pnMinus1)
				root -= delta
				if math.Abs(delta) < 1e-15 {
					break
				}
			}
			nodes = append(nodes, root)
		}
		prevValue = value
	}
	if len(nodes) != n {
		panic("gaussHermite: found the wrong number of roots")
	}
	slices.Sort(nodes)
	// Mirror-average so the rule is exactly symmetric.
	for i := range nodes[:n/2] {
		j := n - 1 - i
		m := (nodes[j] - nodes[i]) / 2
		nodes[i], nodes[j] = -m, m
	}
	weights = make([]float64, len(nodes))
	for i, x := range nodes {
		_, _, sumSquares := orthonormal(x)
		weights[i] = 1 / sumSquares
	}
	return nodes, weights
}

// Two equally informative pairs can differ in the last digits.
const pickTieTolerance = 1e-12

// PickBest returns the index of the highest score, at random among ties, and
// -1 when no score is a number.
func PickBest(scores []float64, rng *rand.Rand) int {
	best := math.Inf(-1)
	for _, s := range scores {
		if s > best {
			best = s
		}
	}
	// Each tie takes the place with chance 1/(ties so far): an even draw
	// without a list.
	chosen, ties := -1, 0
	for i, s := range scores {
		if s >= best-pickTieTolerance {
			ties++
			if rng.IntN(ties) == 0 {
				chosen = i
			}
		}
	}
	return chosen
}
