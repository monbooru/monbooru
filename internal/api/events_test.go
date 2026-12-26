package api

import (
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
)

func TestEventWaitsFollowTheGalleryCount(t *testing.T) {
	for galleries, want := range map[int]int{1: 16, 15: 16, 16: 17, 40: 41} {
		h := newBareHandler(t, nil, func(cfg *config.Config, _ *gallery.Gallery) {
			cfg.Galleries = make([]config.Gallery, galleries)
		})
		limit, held := h.eventWaitLimit(), 0
		for held <= want && h.holdEventWait("plugin", limit) != nil {
			held++
		}
		if held != want {
			t.Errorf("%d galleries: %d waits held, want %d", galleries, held, want)
		}
	}
}
