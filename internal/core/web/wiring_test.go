package web

import (
	"os"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/textapp"
)

func TestMain(m *testing.M) {
	textapp.Wire()
	if os.Getenv(tzProbeEnv) == "1" {
		time.Local = time.FixedZone("TEST-3", -3*60*60)
	}
	os.Exit(m.Run())
}
