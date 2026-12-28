package web

import (
	"cmp"
	"net/http"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/session"
)

const ratingCeilingKey = "rating_ceiling"

func (s *Library[C]) ResolveCeiling(r *http.Request, cx *gallery.Gallery) *Ceiling {
	return gallery.NewCeiling(s.ReadRatingCookie(r), cx)
}

func (s *Library[C]) ForViewer(r *http.Request) *http.Request {
	levels := db.RatingLevels()
	top := levels[len(levels)-1]
	return r.WithContext(plugins.WithCeiling(r.Context(), cmp.Or(s.ReadRatingCookie(r), top)))
}

// The value reaches the search AST: anything outside the closed set is dropped.
func (s *Library[C]) ReadRatingCookie(r *http.Request) string {
	if v := session.FromCookie(r, s.cookie(ratingCeilingKey)); tags.IsCanonicalRating(v) {
		return v
	}
	return ""
}

// The top level is no ceiling at all, so it clears the cookie.
func (s *Library[C]) WriteRatingCookie(w http.ResponseWriter, r *http.Request, level string) {
	if rank := db.RatingRank(level); rank >= 0 && rank < len(db.RatingLevels())-1 {
		setPrefCookie(w, r, s.cookie(ratingCeilingKey), level)
		return
	}
	setPrefCookie(w, r, s.cookie(ratingCeilingKey), "")
}
