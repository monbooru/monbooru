package rank

import "fmt"

// Outcome is the side a vote picked, not the winner, so that a bias towards
// one side can be measured later.
type Outcome uint8

const (
	LeftWins  Outcome = 1
	Tie       Outcome = 2
	RightWins Outcome = 3
)

func (o Outcome) Valid() bool {
	return o == LeftWins || o == Tie || o == RightWins
}

// LeftScore counts a tie as half a win (Glickman 1999).
func (o Outcome) LeftScore() (float64, error) {
	switch o {
	case LeftWins:
		return 1, nil
	case Tie:
		return 0.5, nil
	case RightWins:
		return 0, nil
	}
	return 0, fmt.Errorf("invalid outcome %d", o)
}
