package globaltags_test

import (
	"os"
	"testing"

	"github.com/monbooru/monbooru/internal/core/textapp"
)

func TestMain(m *testing.M) {
	textapp.Wire()
	os.Exit(m.Run())
}
