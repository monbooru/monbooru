package library_test

import (
	"fmt"
	"testing"

	"github.com/monbooru/monbooru/internal/core/library"
	"github.com/monbooru/monbooru/internal/core/textapp"
)

func refusal(wire func()) (msg string) {
	defer func() { msg = fmt.Sprint(recover()) }()
	wire()
	return ""
}

func TestWireNamesEveryPartAnAppLacks(t *testing.T) {
	want := "library: the app lacks DB.EventTypes, DB.Name, DB.RatingRank, Document.CopyProvenance, FileTypes, Medium"
	if got := refusal(func() { library.Wire(library.App{}) }); got != want {
		t.Errorf("an empty app: %q, want %q", got, want)
	}
}

func TestWireRefusesASecondCall(t *testing.T) {
	textapp.Wire()
	if got := refusal(func() { library.Wire(textapp.App()) }); got != "library: wired twice" {
		t.Errorf("a second wiring: %q, want it refused", got)
	}
}
