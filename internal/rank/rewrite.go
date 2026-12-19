package rank

import "math"

// rewriteShare is how far, as a share of its uncertainty, a refit's strength
// may move from the stored one before the stored value is rewritten.
const rewriteShare = 1.0 / 8

// NeedsRewrite reports whether a refit's estimate has moved far enough from
// the stored strength to be worth writing back. A refit nudges almost every
// image a little, because each vote shifts the weights of tags that many
// images share, so writing back every change would rewrite most of the library
// each time. A NaN stored strength means nothing is stored yet, which always
// needs writing.
func NeedsRewrite(storedStrength float64, refit Estimate) bool {
	if math.IsNaN(storedStrength) {
		return true
	}
	return math.Abs(refit.Strength-storedStrength) > rewriteShare*refit.Uncertainty
}
