package relations

type FindPairsOptions struct {
	Distance         int
	Replace          bool
	ThumbnailsPath   string
	TagPairs         bool
	TagPairThreshold float64
	// VisibleCount is the gallery's, read when the tag-pair pass starts.
	VisibleCount func() (int, bool)
}

type FindPairsProgress func(processed, total int, phase string)
