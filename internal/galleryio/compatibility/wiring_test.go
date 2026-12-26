package compatibility_test

import (
	"os"
	"testing"

	"github.com/monbooru/monbooru/internal/wiring"
)

func TestMain(m *testing.M) {
	wiring.Monbooru()
	os.Exit(m.Run())
}
