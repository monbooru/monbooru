package plugins

import (
	"os"
	"testing"

	"github.com/monbooru/monbooru/internal/plugins/plugintest"
	"github.com/monbooru/monbooru/internal/wiring"
)

func TestMain(m *testing.M) {
	wiring.Monbooru()
	plugintest.Main()
	os.Exit(m.Run())
}
