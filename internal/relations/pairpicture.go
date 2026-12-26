package relations

import "database/sql"

// PairPicture is monbooru's part of a pair's side.
type PairPicture struct{ Width, Height sql.NullInt64 }

func (p *PairPicture) Dests() []any { return []any{&p.Width, &p.Height} }

func (p *PairPicture) Value() any { return *p }

func pairPictureColumns(alias string) string {
	return "COALESCE(" + alias + ".width, 0), COALESCE(" + alias + ".height, 0), "
}
