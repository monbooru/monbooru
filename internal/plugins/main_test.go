package plugins

import (
	"os"
	"testing"

	"github.com/monbooru/monbooru/internal/plugins/plugintest"
)

func TestMain(m *testing.M) {
	plugintest.Main()
	os.Exit(m.Run())
}
