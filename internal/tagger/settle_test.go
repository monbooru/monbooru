package tagger

import (
	"context"
	"errors"
	"testing"

	"github.com/monbooru/monbooru/internal/core/jobs"
)

func TestSettleMessages(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name                 string
		cancelled            bool
		skipped              int
		err                  error
		finished, partial    bool
		summary, image, fail string
	}{
		{"clean", false, 0, nil, true, false, "x: auto-tagged 3 page images", "auto-tagged image #7", ""},
		{"skipped", false, 1, nil, true, true, "x: auto-tagged 2 of 3 page images, 1 skipped", "auto-tagger skipped image #7", ""},
		{"error", false, 0, boom, false, false, "", "", "boom"},
		{"cancel outranks the error", true, 1, boom, false, false, "x: auto-tagging cancelled after 1 of 3 images", "auto-tagging cancelled", ""},
	}
	for _, tc := range cases {
		ctx, cancel := context.WithCancel(context.Background())
		if tc.cancelled {
			cancel()
		}
		for _, run := range []struct {
			summary string
			settle  func(*jobs.Manager) (bool, error)
		}{
			{tc.summary, func(m *jobs.Manager) (bool, error) {
				return Settle(ctx, m, "x: ", "page ", 3, Result{Skipped: tc.skipped, Tagged: map[string]int{"a": 1}}, tc.err)
			}},
			{tc.image, func(m *jobs.Manager) (bool, error) {
				return SettleImage(ctx, m, 7, Result{Skipped: tc.skipped}, tc.err)
			}},
		} {
			m := jobs.NewManager()
			if err := m.Start("autotag"); err != nil {
				t.Fatal(err)
			}
			finished, err := run.settle(m)
			if s := m.Get(); finished != tc.finished || s.Summary != run.summary || s.Partial != tc.partial || s.Error != tc.fail || (err != nil) != (tc.fail != "") {
				t.Errorf("%s: finished %v err %v summary %q partial %v error %q, want %v %q %v %q", tc.name, finished, err, s.Summary, s.Partial, s.Error, tc.finished, run.summary, tc.partial, tc.fail)
			}
		}
		cancel()
	}
}

func TestTheEndLineCountsEachWorkersImagesOnceThereAreTwo(t *testing.T) {
	for _, tc := range []struct {
		tagged map[string]int
		want   string
	}{
		{nil, "auto-tagged 3 images"},
		{map[string]int{"local": 3}, "auto-tagged 3 images"},
		{map[string]int{"laptop": 1, "gpu-box": 1, "local": 1}, "auto-tagged 3 images (gpu-box 1, laptop 1, local 1)"},
		{map[string]int{"laptop": 1, "gpu-box": 2}, "auto-tagged 3 images (gpu-box 2, laptop 1)"},
	} {
		m := jobs.NewManager()
		if err := m.Start("autotag"); err != nil {
			t.Fatal(err)
		}
		if _, err := Settle(context.Background(), m, "", "", 3, Result{Tagged: tc.tagged}, nil); err != nil {
			t.Fatal(err)
		}
		if got := m.Get().Summary; got != tc.want {
			t.Errorf("%v: %q, want %q", tc.tagged, got, tc.want)
		}
	}
}

func TestASplitJobNamesBothWorkers(t *testing.T) {
	if got := (Result{Tagged: map[string]int{"laptop+nas": 216}}).Shares(); got != " (laptop+nas 216)" {
		t.Errorf("shares = %q", got)
	}
	if got := (Result{Tagged: map[string]int{"gpu": 216}}).Shares(); got != "" {
		t.Errorf("one worker alone = %q, want no share", got)
	}
}
