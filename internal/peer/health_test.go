package peer

import (
	"testing"

	"github.com/monbooru/monwire"
)

func TestHealthAPIMismatchAgainstThisSide(t *testing.T) {
	for _, c := range []struct {
		h        monwire.Health
		mismatch bool
	}{
		{monwire.Health{}, false},
		{monwire.Health{API: APIVersion, MinPeerAPI: MinPeerAPI}, false},
		{monwire.Health{API: APIVersion + 1, MinPeerAPI: APIVersion + 1}, true},
		{monwire.Health{API: APIVersion + 1, MinPeerAPI: APIVersion}, false},
	} {
		if got := c.h.APIMismatch(monwire.AppMonbooru, APIVersion, MinPeerAPI) != ""; got != c.mismatch {
			t.Errorf("%+v: mismatch %v, want %v", c.h, got, c.mismatch)
		}
	}
}
