package rank

import (
	"context"
	"fmt"
	"math"
)

// The solver is truncated Newton with preconditioned conjugate gradient and
// an Armijo line search, as in LIBLINEAR since version 2.40 (Galli & Lin
// 2022, "A Study on Truncated Newton Methods for Linear Classification",
// setting "quadada_p").
const (
	// Stop when the gradient's length is at most this. The starting
	// assumptions make the objective strongly convex, so every unknown is
	// then within fitTolerance ÷ the smallest prior precision of the exact
	// answer.
	fitTolerance = 1e-4
	// The most measured on real tags was 33 (4 million votes on 2 million
	// images); reaching the cap returns the answer so far.
	fitMaxIterations = 100

	armijoFraction  = 0.01 // the share of the predicted decrease a step must achieve
	lineSearchTries = 20   // halving the step each time
	// Hsia, Chiang & Lin (2018) blend the Hessian's diagonal with the
	// identity, which here is the prior precision.
	preconditionerBlend = 0.01
	maxCGTolerance      = 0.5
)

type solveStats struct {
	iterations int // Newton steps taken
	cgSteps    int
	noDecrease bool // stopped because no step size decreased the objective
}

// solve finds the unknowns that minimise p's objective, starting from start
// (nil: all 0). It stops when the gradient's length is at most tolerance,
// after maxIterations Newton steps, or when the line search can't decrease
// the objective any more, which happens only at the limits of
// floating-point precision; each returns the answer so far.
func solve(ctx context.Context, p *problem, start []float64, tolerance float64, maxIterations int) ([]float64, solveStats, error) {
	n, votes := p.unknowns(), len(p.left)
	x := make([]float64, n)
	if start != nil {
		if len(start) != n {
			return nil, solveStats{}, fmt.Errorf("starting point has %d numbers, want %d", len(start), n)
		}
		copy(x, start)
	}
	g, preconditioner, direction := make([]float64, n), make([]float64, n), make([]float64, n)
	work := newCGWork(n)
	gap, trial, gapChange, curvature := make([]float64, votes), make([]float64, votes), make([]float64, votes), make([]float64, votes)

	var stats solveStats
	p.gaps(x, gap)
	for {
		if err := ctx.Err(); err != nil {
			return nil, stats, err
		}
		p.gradient(x, gap, g, curvature)
		if norm(g) <= tolerance || stats.iterations == maxIterations {
			return x, stats, nil
		}

		p.hessianDiagonal(curvature, preconditioner)
		for j, d := range preconditioner {
			preconditioner[j] = preconditionerBlend*d + (1-preconditionerBlend)*p.priorPrecision[j]
		}
		steps, err := p.conjugateGradient(ctx, curvature, g, preconditioner, direction, work)
		stats.cgSteps += steps
		if err != nil {
			return nil, stats, err
		}

		// Armijo's rule: halve the step until the objective falls by at
		// least armijoFraction of what its slope predicts.
		p.gaps(direction, gapChange)
		slope := dot(g, direction)
		if slope >= 0 { // no downhill direction left: the limits of precision
			stats.noDecrease = true
			return x, stats, nil
		}
		var priorCross, priorSquare float64
		for j, d := range direction {
			priorCross += p.priorPrecision[j] * x[j] * d
			priorSquare += p.priorPrecision[j] * d * d
		}
		step, decreased := 1.0, false
		for range lineSearchTries {
			change := p.lossChange(gap, gapChange, trial, step) + step*priorCross + step*step*priorSquare/2
			if change <= armijoFraction*step*slope {
				decreased = true
				break
			}
			step /= 2
		}
		if !decreased {
			stats.noDecrease = true
			return x, stats, nil
		}
		for j, d := range direction {
			x[j] += step * d
		}
		gap, trial = trial, gap
		stats.iterations++
	}
}

// cgWork is conjugate gradient's working vectors, reused across Newton steps.
type cgWork struct {
	residual, preconditioned, direction, hessianDirection []float64
}

func newCGWork(n int) cgWork {
	return cgWork{make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)}
}

// conjugateGradient sets s to an approximate solution of H s = −g, the
// Newton step, by preconditioned conjugate gradient with the diagonal
// preconditioner M. It stops by Galli & Lin's quadratic rule: when the
// latest step's reduction of the quadratic model is small against the
// average so far. It returns the number of steps.
func (p *problem) conjugateGradient(ctx context.Context, curvature, g, M, s []float64, w cgWork) (int, error) {
	r, z, d, hd := w.residual, w.preconditioned, w.direction, w.hessianDirection
	clear(s)
	zr := 0.0
	for j := range r {
		r[j] = -g[j]
		z[j] = r[j] / M[j]
		d[j] = z[j]
		zr += z[j] * r[j]
	}
	tolerance := math.Min(maxCGTolerance, math.Sqrt(math.Sqrt(zr))) // √‖g‖ in M⁻¹'s norm
	model := 0.0                                                    // the quadratic model's value at s
	maxSteps := max(len(s), 5)
	for step := 1; step <= maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return step - 1, err
		}
		p.hessianTimes(curvature, d, hd)
		dhd := dot(d, hd)
		if dhd <= 1e-16 { // avoids dividing by 0, as LIBLINEAR does
			return step, nil
		}
		alpha := zr / dhd
		for j := range s {
			s[j] += alpha * d[j]
			r[j] -= alpha * hd[j]
		}
		// The model gᵀs + ½ sᵀHs, from the residual r = −g − Hs.
		next := -0.5 * (dot(s, r) - dot(s, g))
		reduction := next - model
		if next > 0 || reduction > 0 || float64(step)*reduction >= tolerance*next {
			return step, nil
		}
		model = next
		nextZR := 0.0
		for j := range r {
			z[j] = r[j] / M[j]
			nextZR += z[j] * r[j]
		}
		beta := nextZR / zr
		zr = nextZR
		for j := range d {
			d[j] = z[j] + beta*d[j]
		}
	}
	return maxSteps, nil
}

// startFrom is solve's starting point from a previous refit's answer: each
// unknown starts at its previous value, and anything previous doesn't have
// (a newly voted image, a tag no vote informed) at 0. Nil when previous is
// empty, which solve takes as all 0.
func (p *problem) startFrom(previous Fitted) []float64 {
	if len(previous.Adjustments) == 0 && len(previous.Tags) == 0 {
		return nil
	}
	x := make([]float64, p.unknowns())
	for i, id := range p.imageIDs {
		x[i] = previous.Adjustments[id].Strength
	}
	for t, id := range p.tagIDs {
		x[p.images()+t] = previous.Tags[id].Strength
	}
	return x
}

// fitted turns a solution into what Fit returns. Each uncertainty is
// 1/√(that unknown's certainty), the diagonal Laplace approximation. A tag
// that's never on just one side of a vote can't be told apart from its
// absence, so it isn't listed and keeps its starting assumption.
func (p *problem) fitted(x []float64) (Fitted, error) {
	gap, curvature := make([]float64, len(p.left)), make([]float64, len(p.left))
	p.gaps(x, gap)
	for k, d := range gap {
		curvature[k] = sigmoid(d) * sigmoid(-d)
	}
	certainty := make([]float64, p.unknowns())
	p.hessianDiagonal(curvature, certainty)

	out := Fitted{Tags: map[int64]Estimate{}, Adjustments: make(map[int64]Estimate, p.images())}
	for i, id := range p.imageIDs {
		e := Estimate{Strength: x[i], Uncertainty: 1 / math.Sqrt(certainty[i])}
		if !usable(e) {
			return Fitted{}, fmt.Errorf("the votes can't pin down image %d's strength", id)
		}
		out.Adjustments[id] = e
	}
	oneSide := p.votesOnOneSide()
	for t, id := range p.tagIDs {
		if oneSide[t] == 0 {
			continue
		}
		j := p.images() + t
		e := Estimate{Strength: x[j], Uncertainty: 1 / math.Sqrt(certainty[j])}
		if !usable(e) {
			return Fitted{}, fmt.Errorf("the votes can't pin down tag %d's weight", id)
		}
		out.Tags[id] = e
	}
	return out, nil
}

func dot(a, b []float64) float64 {
	total := 0.0
	for j := range a {
		total += a[j] * b[j]
	}
	return total
}

func norm(a []float64) float64 { return math.Sqrt(dot(a, a)) }
