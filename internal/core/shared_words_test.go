package core

import (
	"testing"

	"github.com/monbooru/monbooru/internal/core/checks"
)

var sharedWordAliases = []string{
	"galleryio.DiskUsage",
	"plugins.Contract",
}

func TestSharedWordsHaveOneSpelling(t *testing.T) {
	checks.NoSharedWordRespelled(t, sharedWordAliases, []string{"."})
}
