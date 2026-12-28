package jobs

import "time"

const (
	JobTypeSync        = "sync"
	JobTypeDelete      = "delete"
	JobTypeMove        = "move"
	JobTypeTransfer    = "transfer"
	JobTypeTag         = "tag"
	JobTypeWatcher     = "watcher"
	JobTypePruneThumbs = "prune-thumbs"
	JobTypePruneDirs   = "prune-dirs"
	JobTypeVacuum      = "vacuum"
	JobTypeFreeMemory  = "free-memory"
	JobTypeHashes      = "hashes"
	JobTypeRelations   = "relations"
	JobTypeFold        = "fold"
	JobTypeCheck       = "check"
	JobTypeMerge       = "merge"
	JobTypePlugin      = "plugin"
	JobTypeImport      = "import"
)

type JobState struct {
	Running    bool
	JobType    string // a JobType* constant
	Total      int
	Processed  int
	Message    string
	StartedAt  time.Time
	FinishedAt *time.Time
	Summary    string
	Partial    bool
	Error      string
	Committed  bool
	Keep       bool
	// Changes counts the gallery changes a sync or the watcher made while a
	// job runs; the client refreshes on it without touching the progress line.
	Changes int
	// The galleries the job writes to; none recorded stands for all of them.
	Galleries []string
}
