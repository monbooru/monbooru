package web

import (
	"testing"

	"github.com/monbooru/monbooru/internal/core/checks"
)

var sharedWordAliases = []string{
	"monloader.App",
	"monloader.StateAlreadyExists",
	"monloader.StateCanceled",
	"monloader.StateHashNotFound",
}

func TestSharedWordsHaveOneSpelling(t *testing.T) {
	checks.NoSharedWordRespelled(t, sharedWordAliases, []string{"..", "../../cmd"}, "../core")
}
