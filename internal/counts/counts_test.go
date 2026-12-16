package counts

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/db"
)

func openCountsTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Bootstrap(database); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func mustExec(t *testing.T, database *db.DB, query string, args ...any) sql.Result {
	t.Helper()
	res, err := database.Write.Exec(query, args...)
	if err != nil {
		t.Fatalf("exec %s: %v", query, err)
	}
	return res
}

func mkImage(t *testing.T, database *db.DB, sha, path string) int64 {
	t.Helper()
	id, _ := mustExec(t, database, `INSERT INTO images (sha256, canonical_path, file_type, file_size) VALUES (?, ?, 'png', 1)`, sha, path).LastInsertId()
	return id
}

func mkTag(t *testing.T, database *db.DB, name, category string, usage int) int64 {
	t.Helper()
	id, _ := mustExec(t, database, `INSERT INTO tags (name, category_id, usage_count) VALUES (?, (SELECT id FROM tag_categories WHERE name = ?), ?)`, name, category, usage).LastInsertId()
	return id
}

func TestUntaggedVisibleCounts_CacheAndInvalidate(t *testing.T) {
	database := openCountsTestDB(t)
	c := New(database)
	tagged := mkImage(t, database, "sha-tagged", "/a")
	auto := mkImage(t, database, "sha-auto", "/b")
	mkImage(t, database, "sha-untagged", "/c")
	tagID := mkTag(t, database, "blue", "general", 0)
	mustExec(t, database, `INSERT INTO image_tags (image_id, tag_id, is_auto) VALUES (?, ?, 0)`, tagged, tagID)
	mustExec(t, database, `INSERT INTO image_tags (image_id, tag_id, is_auto) VALUES (?, ?, 1)`, auto, tagID)

	untagged, ok := c.UntaggedVisibleCount()
	if !ok || untagged != 1 {
		t.Fatalf("UntaggedVisibleCount = (%d, %v), want (1, true)", untagged, ok)
	}
	autoUntagged, ok := c.AutoUntaggedVisibleCount()
	if !ok || autoUntagged != 2 {
		t.Fatalf("AutoUntaggedVisibleCount = (%d, %v), want (2, true)", autoUntagged, ok)
	}

	mkImage(t, database, "sha-new", "/d")
	if got, _ := c.UntaggedVisibleCount(); got != 1 {
		t.Errorf("post-insert pre-invalidate UntaggedVisibleCount = %d, want cached 1", got)
	}

	c.Invalidate()
	if got, _ := c.UntaggedVisibleCount(); got != 2 {
		t.Errorf("post-invalidate UntaggedVisibleCount = %d, want 2 (new row is untagged)", got)
	}
	if got, _ := c.AutoUntaggedVisibleCount(); got != 3 {
		t.Errorf("post-invalidate AutoUntaggedVisibleCount = %d, want 3", got)
	}
}

func TestCountedTagTotals_CacheAndInvalidate(t *testing.T) {
	database := openCountsTestDB(t)
	c := New(database)
	image := mkImage(t, database, "sha-a", "/a")
	attach := func(name, category string, usage int) {
		t.Helper()
		mustExec(t, database, `INSERT INTO image_tags (image_id, tag_id) VALUES (?, ?)`, image, mkTag(t, database, name, category, usage))
	}
	attach("blue_eyes", "general", 3)
	attach("highres", "meta", 3)
	attach("1girl", "general", 50)

	totals, err := c.CountedTagTotals(context.Background(), 10)
	if err != nil {
		t.Fatalf("CountedTagTotals: %v", err)
	}
	if got := totals.Total(image); got != 1 {
		t.Fatalf("total = %d, want 1 (the meta tag and the over-cap tag are excluded)", got)
	}
	if got := totals.Total(image + 1); got != 0 {
		t.Fatalf("total for an unknown image = %d, want 0", got)
	}

	attach("plaid_scarf", "general", 3)
	totals, _ = c.CountedTagTotals(context.Background(), 10)
	if got := totals.Total(image); got != 1 {
		t.Errorf("post-attach pre-invalidate total = %d, want cached 1", got)
	}

	c.Invalidate()
	totals, _ = c.CountedTagTotals(context.Background(), 10)
	if got := totals.Total(image); got != 2 {
		t.Errorf("post-invalidate total = %d, want 2", got)
	}

	totals, _ = c.CountedTagTotals(context.Background(), 100)
	if got := totals.Total(image); got != 3 {
		t.Errorf("total under a wider cap = %d, want 3", got)
	}

	if c.ReleaseIdleCountedTags(time.Hour) {
		t.Error("released tallies read a moment ago")
	}
	if !c.ReleaseIdleCountedTags(0) {
		t.Error("idle tallies were not released")
	}
	if c.ReleaseIdleCountedTags(0) {
		t.Error("released tallies that were already dropped")
	}
	totals, err = c.CountedTagTotals(context.Background(), 100)
	if err != nil || totals.Total(image) != 3 {
		t.Errorf("post-release read = %d (err %v), want 3", totals.Total(image), err)
	}
}

func TestPageTallies_CacheAndInvalidate(t *testing.T) {
	database := openCountsTestDB(t)
	c := New(database)
	mustExec(t, database, `INSERT INTO images (sha256, canonical_path, file_type, file_size, is_inbox) VALUES ('a', '/g/a.png', 'png', 1, 1)`)

	seededTags, ok := c.TagCount()
	if !ok {
		t.Fatal("TagCount failed")
	}
	mkTag(t, database, "solo", "general", 0)
	c.Invalidate()

	for _, tc := range []struct {
		name string
		read func() (int, bool)
		want int
	}{
		{"inbox", func() (int, bool) { return c.InboxCount() }, 1},
		{"tags", func() (int, bool) { return c.TagCount() }, seededTags + 1},
		{"phash missing", func() (int, bool) { return c.PhashMissing() }, 1},
	} {
		if n, ok := tc.read(); !ok || n != tc.want {
			t.Errorf("%s = %d, %v; want %d", tc.name, n, ok, tc.want)
		}
	}

	counted, err := c.CountedTagTotals(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, database, `UPDATE images SET phash = 7, is_inbox = 0 WHERE sha256 = 'a'`)
	if n, _ := c.PhashMissing(); n != 1 {
		t.Errorf("phash missing = %d before invalidation, want the cached 1", n)
	}
	c.InvalidatePhashMissing()
	if n, _ := c.PhashMissing(); n != 0 {
		t.Errorf("phash missing = %d after its own invalidation, want 0", n)
	}
	if n, _ := c.InboxCount(); n != 1 {
		t.Errorf("inbox = %d, want the phash drop to leave the cached 1", n)
	}
	if again, err := c.CountedTagTotals(context.Background(), 100); err != nil || again != counted {
		t.Errorf("the phash drop rebuilt the counted-tags index (%v)", err)
	}

	c.Invalidate()
	if n, _ := c.InboxCount(); n != 0 {
		t.Errorf("inbox = %d after Invalidate, want 0", n)
	}
}

func TestTagCount_FollowsTagWritesNotImageTagEdits(t *testing.T) {
	database := openCountsTestDB(t)
	c := New(database)
	img := mkImage(t, database, "sha-tagcount", "/a")
	base, ok := c.TagCount()
	if !ok {
		t.Fatal("TagCount failed")
	}
	blue := mkTag(t, database, "blue", "general", 0)
	red := mkTag(t, database, "red", "general", 0)

	steps := []struct {
		name  string
		write string
		args  []any
		want  int
	}{
		{"insert", ``, nil, base + 2},
		{"image tag add", `INSERT INTO image_tags (image_id, tag_id) VALUES (?, ?)`, []any{img, blue}, base + 2},
		{"image tag remove", `DELETE FROM image_tags WHERE image_id = ? AND tag_id = ?`, []any{img, blue}, base + 2},
		{"usage change", `UPDATE tags SET usage_count = 5 WHERE id = ?`, []any{blue}, base + 2},
		{"alias", `UPDATE tags SET is_alias = 1, canonical_tag_id = ? WHERE id = ?`, []any{blue, red}, base + 1},
		{"alias added", `INSERT INTO tags (name, category_id, is_alias, canonical_tag_id) VALUES ('teal', (SELECT id FROM tag_categories WHERE name = 'general'), 1, ?)`, []any{blue}, base + 1},
		{"reject", `UPDATE tags SET rejected = 1 WHERE id = ?`, []any{blue}, base},
		{"unreject", `UPDATE tags SET rejected = 0 WHERE id = ?`, []any{blue}, base + 1},
		{"delete", `DELETE FROM tags WHERE name = 'teal' OR id = ?`, []any{red}, base + 1},
		{"delete active", `DELETE FROM tags WHERE id = ?`, []any{blue}, base},
	}
	for _, st := range steps {
		if st.write != "" {
			mustExec(t, database, st.write, st.args...)
		}
		if n, ok := c.TagCount(); !ok || n != st.want {
			t.Errorf("after %s: TagCount = (%d, %v), want %d", st.name, n, ok, st.want)
		}
	}
}

func TestTagCount_KeepsItsCountAcrossImageTagEdits(t *testing.T) {
	database := openCountsTestDB(t)
	c := New(database)
	img := mkImage(t, database, "sha-keep", "/a")
	tag := mkTag(t, database, "blue", "general", 0)
	n, _ := c.TagCount()
	c.tagCount.Store(&stampedCount{n: -1, gen: c.tagCount.Load().gen})
	mustExec(t, database, `INSERT INTO image_tags (image_id, tag_id) VALUES (?, ?)`, img, tag)
	c.Invalidate()
	if got, _ := c.TagCount(); got != -1 {
		t.Errorf("TagCount = %d, want the cached -1: an image tag edit recounted it (true count %d)", got, n)
	}
}

func TestUntaggedVisibleCount_SkipsTheDerivedTags(t *testing.T) {
	database := openCountsTestDB(t)
	c := New(database)
	mustExec(t, database, `INSERT INTO images (id, sha256, canonical_path, file_type, file_size) VALUES (1, 'a', '/a', 'png', 1)`)
	mustExec(t, database, `INSERT INTO images (id, sha256, canonical_path, file_type, file_size) VALUES (2, 'b', '/b', 'png', 1)`)
	mustExec(t, database, `INSERT INTO image_tags (image_id, tag_id, tagger_name) VALUES (1, ?, 'monbooru')`, mkTag(t, database, "highres", "meta", 0))
	mustExec(t, database, `INSERT INTO image_tags (image_id, tag_id) VALUES (2, ?)`, mkTag(t, database, "blue_eyes", "general", 0))

	if got, ok := c.UntaggedVisibleCount(); !ok || got != 1 {
		t.Errorf("untagged = %d (ok=%v), want 1: only the hand-tagged row counts as tagged", got, ok)
	}
}

func TestTallies_StaleStampedCountIsIgnored(t *testing.T) {
	database := openCountsTestDB(t)
	c := New(database)
	before := c.gen.Load()
	mustExec(t, database, `INSERT INTO images (sha256, canonical_path, file_type, file_size) VALUES ('s', '/a', 'png', 1)`)
	c.Invalidate()

	c.visibleCount.Store(&stampedCount{n: 0, gen: before})

	if n, ok := c.VisibleCount(); !ok || n != 1 {
		t.Fatalf("VisibleCount = (%d, %v), want (1, true)", n, ok)
	}
}

func TestCountedTagTotals_TheWalkOutlivesACallerThatLeft(t *testing.T) {
	database := openCountsTestDB(t)
	c := New(database)
	image := mkImage(t, database, "sha-a", "/a")
	mustExec(t, database, `INSERT INTO image_tags (image_id, tag_id) VALUES (?, ?)`, image, mkTag(t, database, "blue_eyes", "general", 3))

	left, leave := context.WithCancel(context.Background())
	leave()
	_, _ = c.CountedTagTotals(left, 10)
	for deadline := time.Now().Add(5 * time.Second); c.countedTags.Load() == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the walk a caller left was not finished and kept")
		}
	}
	totals, err := c.CountedTagTotals(context.Background(), 10)
	if err != nil || totals.Total(image) != 1 {
		t.Fatalf("totals after the walk = %v, %v, want 1 for the image", totals, err)
	}
}

func TestCountedTagTotals_WalksImageTagsWithoutASort(t *testing.T) {
	database := openCountsTestDB(t)

	mustExec(t, database, `ANALYZE; DELETE FROM sqlite_stat1; DELETE FROM sqlite_stat4;
		INSERT INTO sqlite_stat1 (tbl, idx, stat) VALUES
			('tag_categories', 'sqlite_autoindex_tag_categories_1', '10 1'),
			('image_tags', 'idx_image_tags_tag_image', '69903564 401 1'),
			('image_tags', 'idx_image_tags_image', '69903564 51'),
			('image_tags', 'sqlite_autoindex_image_tags_1', '69903564 51 1'),
			('tags', 'idx_tags_category', '168351 2001'),
			('tags', 'idx_tags_usage', '168351 2'),
			('tags', 'sqlite_autoindex_tags_1', '168351 2 1');
		ANALYZE sqlite_schema`)
	rows, err := database.Write.Query(`EXPLAIN QUERY PLAN `+countedTagTotalsSQL, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if len(plan) == 0 || !strings.HasPrefix(plan[0], "SCAN it ") {
		t.Errorf("image_tags does not lead:\n%s", strings.Join(plan, "\n"))
	}
	for _, step := range plan {
		if strings.Contains(step, "TEMP B-TREE") {
			t.Errorf("the walk sorts:\n%s", strings.Join(plan, "\n"))
		}
	}
}
