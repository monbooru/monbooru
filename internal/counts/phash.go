// Package counts keeps the missing-phash count beside a gallery's tallies.
package counts

import (
	"sync/atomic"

	"github.com/monbooru/monbooru/internal/core/search"
)

type PhashTally struct {
	t       *search.Tallies
	gen     atomic.Uint64
	missing atomic.Pointer[search.StampedCount]
}

// NewPhashTally is reset by t's Invalidate.
func NewPhashTally(t *search.Tallies) *PhashTally {
	p := &PhashTally{t: t}
	t.OnInvalidate(func() { p.gen.Add(1) })
	return p
}

func (p *PhashTally) PhashMissing() (int, bool) {
	return p.t.CachedCount(&p.missing, &p.gen, `SELECT COUNT(*) FROM images WHERE phash IS NULL AND is_missing = 0`)
}

// InvalidatePhashMissing is for phash writes that leave image membership
// alone; anything else calls the tallies' Invalidate.
func (p *PhashTally) InvalidatePhashMissing() {
	p.gen.Add(1)
	p.missing.Store(nil)
}
