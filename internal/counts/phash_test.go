package counts

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/search"
)

func TestPhashTally_CacheAndInvalidate(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := db.Bootstrap(database); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := database.Write.Exec(query); err != nil {
			t.Fatalf("exec %s: %v", query, err)
		}
	}
	c := search.New(database)
	p := NewPhashTally(c)
	exec(`INSERT INTO images (sha256, canonical_path, file_type, file_size, is_inbox) VALUES ('a', '/g/a.png', 'png', 1, 1)`)
	if n, ok := p.PhashMissing(); !ok || n != 1 {
		t.Errorf("phash missing = %d, %v; want 1", n, ok)
	}
	if n, _ := c.InboxCount(); n != 1 {
		t.Fatalf("inbox = %d, want 1", n)
	}
	counted, err := c.CountedTagTotals(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}

	exec(`UPDATE images SET phash = 7, is_inbox = 0 WHERE sha256 = 'a'`)
	if n, _ := p.PhashMissing(); n != 1 {
		t.Errorf("phash missing = %d before invalidation, want the cached 1", n)
	}
	p.InvalidatePhashMissing()
	if n, _ := p.PhashMissing(); n != 0 {
		t.Errorf("phash missing = %d after its own invalidation, want 0", n)
	}
	if n, _ := c.InboxCount(); n != 1 {
		t.Errorf("inbox = %d, want the phash drop to leave the cached 1", n)
	}
	if again, err := c.CountedTagTotals(context.Background(), 100); err != nil || again != counted {
		t.Errorf("the phash drop rebuilt the counted-tags index (%v)", err)
	}

	exec(`UPDATE images SET phash = NULL`)
	c.Invalidate()
	if n, _ := p.PhashMissing(); n != 1 {
		t.Errorf("phash missing = %d after the tallies' Invalidate, want 1", n)
	}
}
