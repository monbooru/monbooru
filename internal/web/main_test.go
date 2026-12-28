package web

import (
	"os"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/plugins/plugintest"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/wiring"
)

func TestMain(m *testing.M) {
	wiring.Monbooru()
	plugintest.Main(plugins.Host())
	web.ImportAnswerWait = time.Minute
	os.Exit(m.Run())
}
