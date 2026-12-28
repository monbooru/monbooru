package files

import "github.com/monbooru/monbooru/internal/core/item"

// DerivedSink takes the value the medium derives of an image's bytes, for
// an app's index. A nil value reports one cleared, so the index drops the
// old bytes' entry.
type DerivedSink func(imageID int64, derived *int64)

func (s DerivedSink) Stored(imageID int64, derived *int64) {
	if s != nil {
		s(imageID, derived)
	}
}

// Landed skips a nil value: Ingest returns a duplicate or a revived row
// without one, and passing it on would clear a valid entry.
func (s DerivedSink) Landed(img *item.Image) {
	if img == nil {
		return
	}
	if derived := RegisteredMedium().Derived(img); derived != nil {
		s.Stored(img.ID, derived)
	}
}
