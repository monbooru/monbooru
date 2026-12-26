package web

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
)

func (s *Server) slideshowItems(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	cx := s.Active()
	if cx == nil || cx.Degraded {
		shell.FlashStatus(w, http.StatusServiceUnavailable, "Slideshow unavailable: gallery path is unreadable.")
		return
	}
	ids, ok := s.ResolveBatchScope(w, r, "slideshow", true)
	if !ok {
		return
	}
	types, err := files.PresentFileTypes(cx.DB, ids)
	if err != nil {
		logx.Errorf("slideshow: %v", err)
		shell.FlashStatus(w, http.StatusInternalServerError, "Search error.")
		return
	}
	// A start that cannot play, or has left the scope, opens on the first
	// playable item after its place, or after its next neighbour's.
	from := -1
	for _, key := range []string{"start", "next"} {
		if id, err := strconv.ParseInt(r.FormValue(key), 10, 64); err == nil {
			if from = slices.Index(ids, id); from >= 0 {
				break
			}
		}
	}
	play, videos, start := []int64{}, []int64{}, 0
	for i, id := range ids {
		if i == from {
			start = len(play)
		}
		ft, ok := types[id]
		if !ok || item.MediaKind(ft) == "archive" {
			continue
		}
		play = append(play, id)
		if picture.IsVideoType(ft) {
			videos = append(videos, id)
		}
	}
	start = max(min(start, len(play)-1), 0)
	silent, err := picture.SilentVideos(cx.DB, videos)
	if err != nil {
		logx.Errorf("slideshow: %v", err)
		shell.FlashStatus(w, http.StatusInternalServerError, "Search error.")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ids": play, "videos": videos, "silent": silent, "start": start})
}
