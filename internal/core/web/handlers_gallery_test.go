package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/search"
)

func TestComputeInboxClusters_Empty(t *testing.T) {
	if got := ComputeInboxClusters(nil, "", "newest", "desc", false, false); got != nil {
		t.Fatalf("empty input: got %v, want nil", got)
	}
}

func TestComputeInboxClusters_Singleton(t *testing.T) {
	base := time.Date(2026, 5, 22, 14, 32, 0, 0, time.Local)
	imgs := []item.Image{{ID: 1, IngestedAt: base}}
	got := ComputeInboxClusters(imgs, "", "newest", "desc", false, false)
	if len(got) != 1 || got[0] == nil {
		t.Fatalf("singleton: got %v, want one cluster marker", got)
	}
	if got[0].Count != 1 || got[0].DateLabel != "2026-05-22" {
		t.Errorf("singleton header = %+v", got[0])
	}
}

func TestComputeInboxClusters_ExactBoundary(t *testing.T) {
	base := time.Date(2026, 5, 22, 14, 32, 0, 0, time.UTC)
	t.Run("equal-to-gap", func(t *testing.T) {
		imgs := []item.Image{
			{ID: 2, IngestedAt: base.Add(time.Duration(batchGapMinutes) * time.Minute)},
			{ID: 1, IngestedAt: base},
		}
		got := ComputeInboxClusters(imgs, "", "newest", "desc", false, false)
		if got[0] == nil || got[1] == nil {
			t.Fatalf("equal-to-gap: expected two clusters, got %+v / %+v", got[0], got[1])
		}
		if got[0].Count != 1 || got[1].Count != 1 {
			t.Errorf("counts = %d, %d; want 1, 1", got[0].Count, got[1].Count)
		}
	})
	t.Run("one-second-under-gap", func(t *testing.T) {
		imgs := []item.Image{
			{ID: 2, IngestedAt: base.Add(time.Duration(batchGapMinutes)*time.Minute - time.Second)},
			{ID: 1, IngestedAt: base},
		}
		got := ComputeInboxClusters(imgs, "", "newest", "desc", false, false)
		if got[0] == nil || got[1] != nil {
			t.Fatalf("one-second-under-gap: expected single cluster, got %+v / %+v", got[0], got[1])
		}
		if got[0].Count != 2 {
			t.Errorf("count = %d, want 2", got[0].Count)
		}
	})
}

func TestComputeInboxClusters_MixedSizes(t *testing.T) {
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 5, day, hour, minute, 0, 0, time.Local)
	}
	imgs := []item.Image{
		{ID: 1, IngestedAt: at(22, 14, 36)},
		{ID: 2, IngestedAt: at(22, 14, 34)},
		{ID: 3, IngestedAt: at(22, 14, 32)},
		{ID: 4, IngestedAt: at(22, 9, 14)},
		{ID: 5, IngestedAt: at(21, 22, 20)},
		{ID: 6, IngestedAt: at(21, 22, 8)},
	}
	got := ComputeInboxClusters(imgs, "inbox:true", "newest", "desc", false, false)
	wantStarts := map[int]int{0: 3, 3: 1, 4: 2}
	for i, c := range got {
		if want, ok := wantStarts[i]; ok {
			if c == nil {
				t.Errorf("idx %d: expected header marker, got nil", i)
				continue
			}
			if c.Count != want {
				t.Errorf("idx %d count = %d, want %d", i, c.Count, want)
			}
		} else if c != nil {
			t.Errorf("idx %d: expected nil, got %+v", i, c)
		}
	}
	if got[0] != nil && got[0].RangeLabel != "14:32 -> 14:36" {
		t.Errorf("cluster 0 range = %q", got[0].RangeLabel)
	}
	if got[4] != nil && got[4].RangeLabel != "22:08 -> 22:20" {
		t.Errorf("cluster 2 range = %q", got[4].RangeLabel)
	}
}

func TestComputeInboxClusters_Whole(t *testing.T) {
	base := time.Date(2026, 5, 22, 14, 0, 0, 0, time.UTC)
	gap := time.Duration(batchGapMinutes) * time.Minute
	imgs := []item.Image{
		{ID: 3, IngestedAt: base.Add(2 * gap)},
		{ID: 2, IngestedAt: base.Add(gap)},
		{ID: 1, IngestedAt: base},
	}

	t.Run("one page holds every batch", func(t *testing.T) {
		got := ComputeInboxClusters(imgs, "inbox:true", "newest", "desc", false, false)
		for i, c := range got {
			if c == nil || !c.Whole {
				t.Errorf("cluster at %d: whole = %v, want true", i, c)
			}
		}
	})

	t.Run("the edges the listing runs past are open", func(t *testing.T) {
		got := ComputeInboxClusters(imgs, "inbox:true", "newest", "desc", true, true)
		if got[0].Whole {
			t.Error("top cluster: whole = true, want false with newer rows on the page before")
		}
		if !got[1].Whole {
			t.Error("middle cluster: whole = false, want true")
		}
		if got[2].Whole {
			t.Error("bottom cluster: whole = true, want false with older rows on the page after")
		}
	})
}

func TestInboxClustersActive(t *testing.T) {
	cases := []struct {
		name  string
		q     string
		sort  string
		order string
		want  bool
	}{
		{"newest desc + inbox:true", "inbox:true", "newest", "desc", true},
		{"newest desc + inbox:true with extra leaf", "inbox:true cat:character", "newest", "desc", true},
		{"newest asc + inbox:true", "inbox:true", "newest", "asc", false},
		{"filesize + inbox:true", "inbox:true", "filesize", "desc", false},
		{"negated inbox", "-inbox:true", "newest", "desc", false},
		{"inbox:false", "inbox:false", "newest", "desc", false},
		{"empty query", "", "newest", "desc", false},
	}
	for _, c := range cases {
		expr := search.Parse(c.q)
		if got := inboxClustersActive(c.sort, c.order, expr); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestInboxFilterActive(t *testing.T) {
	cases := []struct {
		name string
		q    string
		want bool
	}{
		{"bare inbox:true", "inbox:true", true},
		{"inbox:true with extra leaf", "inbox:true cat:character", true},
		{"extra leaf first", "1girl inbox:true", true},
		{"negated inbox", "-inbox:true", false},
		{"inbox:false", "inbox:false", false},
		{"inbox under OR", "inbox:true OR fav:true", false},
		{"empty query", "", false},
		{"unrelated query", "1girl", false},
	}
	for _, c := range cases {
		expr := search.Parse(c.q)
		if got := inboxFilterActive(expr); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestComputeActiveTagTerms_FoldsAQuotedName(t *testing.T) {
	for _, q := range []string{`"red hair"`, `"Red  Hair"`, `general:"red hair"`, `general:"Red Hair"`, "general:Red_Hair"} {
		got := computeActiveTagTerms(q)
		if !got["red_hair"] && !got["general:red_hair"] {
			t.Errorf("%s: active %v, want red_hair", q, got)
		}
	}
}

func TestCollectionFilterActive(t *testing.T) {
	cases := []struct {
		name string
		q    string
		want bool
	}{
		{"bare collection", `collection:"my comic"`, true},
		{"collection with extra leaf", `collection:"my comic" 1girl`, true},
		{"extra leaf first", `1girl collection:"my comic"`, true},
		{"negated collection", `-collection:"my comic"`, false},
		{"collection under OR", `collection:"my comic" OR fav:true`, false},
		{"empty value", "collection:", false},
		{"empty query", "", false},
		{"unrelated query", "1girl", false},
	}
	for _, c := range cases {
		expr := search.Parse(c.q)
		if got := collectionFilterActive(expr); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSearchTime(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{0, "0 ms"},
		{4230 * time.Nanosecond, "0.00423 ms"},
		{420 * time.Microsecond, "0.42 ms"},
		{423700 * time.Nanosecond, "0.424 ms"},
		{4237 * time.Microsecond, "4.24 ms"},
		{42*time.Millisecond + 370*time.Microsecond, "42.4 ms"},
		{999 * time.Millisecond, "999 ms"},
		{999499 * time.Microsecond, "999 ms"},
		{999500 * time.Microsecond, "1 s"},
		{1240 * time.Millisecond, "1.24 s"},
		{12345 * time.Millisecond, "12.3 s"},
		{1234 * time.Second, "1234 s"},
	}
	for _, c := range cases {
		if got := searchTime(c.in); got != c.want {
			t.Errorf("searchTime(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestBuildInboxCluster_LabelsAndBoundsLocal(t *testing.T) {
	if !inTZProbe(t) {
		return
	}

	imgs := []item.Image{{ID: 1, IngestedAt: time.Date(2026, 5, 22, 1, 30, 0, 0, time.UTC)}}
	got := ComputeInboxClusters(imgs, "", "newest", "desc", false, false)
	if len(got) != 1 || got[0] == nil {
		t.Fatalf("got %v, want one cluster", got)
	}
	if got[0].DateLabel != "2026-05-21" || got[0].RangeLabel != "22:30" {
		t.Errorf("labels = %q / %q, want 2026-05-21 / 22:30", got[0].DateLabel, got[0].RangeLabel)
	}
	u, err := url.Parse(got[0].RangeLink)
	if err != nil {
		t.Fatal(err)
	}
	if q := u.Query().Get("q"); !strings.Contains(q, "date:2026-05-21T22:30..2026-05-21T22:30") {
		t.Errorf("RangeLink q = %q, want local date bounds", q)
	}
	if u.Query().Get("sort") != "newest" || u.Query().Get("order") != "desc" {
		t.Errorf("RangeLink sort/order = %q/%q, want newest/desc", u.Query().Get("sort"), u.Query().Get("order"))
	}
}
