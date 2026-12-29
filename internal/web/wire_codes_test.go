package web

import (
	"testing"

	"github.com/monbooru/monbooru/internal/core/checks"
)

func TestNoSourceSpellsAWireCodeByHand(t *testing.T) {
	checks.NoWireCodeByHand(t, []string{"..", "../../cmd"}, "../core")
}
