package web

import (
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/moncore/fsx"
)

// Leaves room under the 255-byte name limit for the timestamp, ".cbz" and
// a collision counter.
const maxCBZStemBytes = 180

func SanitizeCollectionFilename(name string) string {
	out := files.TruncateFilename(fsx.SanitizeFilename(name), maxCBZStemBytes)
	if out == "" {
		return "collection"
	}
	return out
}
