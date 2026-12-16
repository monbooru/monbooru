package rank

import "math"

// Glicko-2's scale: 400 points are 10 to 1 odds, and a new image is at 1500.
const (
	pointsPerStrength = 400 / math.Ln10
	newImageRank      = 1500
)

func RankFromStrength(strength float64) float64 {
	return newImageRank + pointsPerStrength*strength
}

func StrengthFromRank(rank float64) float64 {
	return (rank - newImageRank) / pointsPerStrength
}

// RDFromUncertainty is Glicko-2's rating deviation.
func RDFromUncertainty(uncertainty float64) float64 {
	return pointsPerStrength * uncertainty
}

func UncertaintyFromRD(rd float64) float64 {
	return rd / pointsPerStrength
}
