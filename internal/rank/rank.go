// Package rank turns pairwise votes into a rank per image with the
// Bradley-Terry model (Bradley & Terry 1952): an image of strength a beats
// one of strength b with chance sigmoid(a - b). A strength is the sum of the
// image's tag weights and its own adjustment (Turner & Firth 2012), so votes
// also rank images nobody has voted on.
package rank

type Estimate struct {
	// 0 is a new image; a gap of 1 is 73% to 27% odds.
	Strength float64
	// A standard deviation, in strength units.
	Uncertainty float64
}

type Vote struct {
	Left, Right int64
	Outcome     Outcome
}
