package web

import (
	"cmp"
	"net/http"

	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire/booru"
)

const ratingCeilingCookieName = "monbooru_rating_ceiling"

func resolveCeiling(r *http.Request, cx *gallery.Gallery) *Ceiling {
	return gallery.NewCeiling(readRatingCookie(r), cx)
}

func forViewer(r *http.Request) *http.Request {
	top := booru.RatingLevels[len(booru.RatingLevels)-1]
	return r.WithContext(plugins.WithCeiling(r.Context(), cmp.Or(readRatingCookie(r), top)))
}

// The value reaches the search AST: anything outside the closed set is dropped.
func readRatingCookie(r *http.Request) string {
	if v := session.FromCookie(r, ratingCeilingCookieName); tags.IsCanonicalRating(v) {
		return v
	}
	return ""
}

// The top level is no ceiling at all, so it clears the cookie.
func writeRatingCookie(w http.ResponseWriter, r *http.Request, level string) {
	if rank := booru.RatingRank(level); rank >= 0 && rank < len(booru.RatingLevels)-1 {
		setPrefCookie(w, r, ratingCeilingCookieName, level)
		return
	}
	setPrefCookie(w, r, ratingCeilingCookieName, "")
}
