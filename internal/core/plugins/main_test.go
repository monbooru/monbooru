package plugins_test

import (
	"os"
	"testing"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/plugins/plugintest"
	"github.com/monbooru/monbooru/internal/wiring"
)

func TestMain(m *testing.M) {
	wiring.Monbooru()
	plugintest.Main(plugins.Host())
	os.Exit(m.Run())
}
