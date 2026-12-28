package config

import (
	"os"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/wiring"
)

func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "MONBOORU_") {
			os.Unsetenv(name)
		}
	}
	wiring.Monbooru()
	os.Exit(m.Run())
}
