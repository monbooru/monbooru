package item

// RankCeiling's zero value hides nothing.
type RankCeiling struct {
	Rank   int
	Active bool
}

func (c RankCeiling) And(imagesAlias string) (string, []any) {
	if !c.Active {
		return "", nil
	}
	return ` AND ` + imagesAlias + `.rating_rank <= ?`, []any{c.Rank}
}
