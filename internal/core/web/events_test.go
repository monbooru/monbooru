package web

import (
	"testing"
	"time"
)

func TestClientReadsLastAWeek(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.Local)
	for day, want := range map[string]bool{"": false, "2026-12-19": true, "2026-12-12": true, "2026-12-11": false, "bad": false} {
		if got := clientReads(day, now); got != want {
			t.Errorf("clientReads(%q) = %v", day, got)
		}
	}
}
