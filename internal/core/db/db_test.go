package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()

	dir := t.TempDir()
	db, err := Open(dir + "/test.db")
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestBootstrapMarksOnlyALibraryItCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lib.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	mustBootstrap(t, first)
	if !first.Created {
		t.Error("a library bootstrapped from nothing is not marked created")
	}
	_ = first.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	mustBootstrap(t, again)
	if again.Created {
		t.Error("reopening a library marks it created")
	}
}

func TestBootstrap(t *testing.T) {
	db := openTestDB(t)

	mustBootstrap(t, db)

	tables := []string{
		"tag_categories", "tags", "tag_notes",
		"images", "image_paths", "image_tags", "collections",
		"sd_metadata", "comfyui_metadata", "manga_metadata", "saved_searches",
	}
	for _, tbl := range tables {
		n := countRows(t, db, "sqlite_master WHERE type='table' AND name=?", tbl)
		if n == 0 {
			t.Errorf("table %q not found after Bootstrap", tbl)
		}
	}
}

func TestBootstrap_AnalysesImagesInFullWhenAnIndexHasNoStats(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	mustBootstrap(t, first)
	for i := range 2000 {
		mustExec(t, first.Write, `INSERT INTO images (sha256, canonical_path, file_type, file_size, is_inbox) VALUES (?, ?, 'png', 1, ?)`,
			fmt.Sprint("sha", i), fmt.Sprint("/g/", i), i%2)
	}
	_ = first.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	mustBootstrap(t, again)

	var stat string
	if err := again.Read.QueryRow(`SELECT stat FROM sqlite_stat1 WHERE tbl = 'images' AND idx = 'idx_images_missing'`).Scan(&stat); err != nil {
		t.Fatal(err)
	}
	if stat != "2000 2000" {
		t.Errorf("idx_images_missing stat = %q, want the full-scan %q", stat, "2000 2000")
	}
	if n := countRows(t, again, "sqlite_stat4 WHERE tbl = 'images'"); n == 0 {
		t.Error("no stat4 samples for images: the start-up analyse sampled")
	}
	if n := countRows(t, again, "pragma_index_list('images') il WHERE NOT EXISTS (SELECT 1 FROM sqlite_stat1 s WHERE s.tbl = 'images' AND s.idx = il.name)"); n != 0 {
		t.Errorf("%d images indexes still have no stat1 row", n)
	}
}

func TestBootstrapBuiltinCategories(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	want := []struct {
		name  string
		color string
	}{
		{"general", "#3d90e3"},
		{"character", "#00aa00"},
		{"artist", "#cc0000"},
		{"copyright", "#aa00aa"},
		{"meta", "#ffaa00"},
		{"rating", "#996666"},
		{"medium", "#7d4fbf"},
		{"person", "#b85c9e"},
		{"year", "#4a8fa8"},
		{"species", "#ed5d1f"},
	}
	for _, w := range want {
		var color string
		var isBuiltin int
		err := db.Read.QueryRow(
			`SELECT color, is_builtin FROM tag_categories WHERE name = ?`, w.name,
		).Scan(&color, &isBuiltin)
		if err != nil {
			t.Errorf("category %q: %v", w.name, err)
			continue
		}
		if color != w.color {
			t.Errorf("category %q color = %q, want %q", w.name, color, w.color)
		}
		if isBuiltin != 1 {
			t.Errorf("category %q is_builtin = %d, want 1", w.name, isBuiltin)
		}
	}
}

func TestBootstrapPromotesExistingCustomBuiltins(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `UPDATE tag_categories SET is_builtin = 0 WHERE name IN ('medium', 'person', 'year', 'species')`)
	var tagID int64
	if err := db.Write.QueryRow(
		`INSERT INTO tags (name, category_id)
		 VALUES ('fox', (SELECT id FROM tag_categories WHERE name = 'species'))
		 RETURNING id`,
	).Scan(&tagID); err != nil {
		t.Fatalf("seed species tag: %v", err)
	}
	mustBootstrap(t, db)
	for _, name := range []string{"medium", "person", "year", "species"} {
		var isBuiltin int
		if err := db.Read.QueryRow(
			`SELECT is_builtin FROM tag_categories WHERE name = ?`, name,
		).Scan(&isBuiltin); err != nil {
			t.Fatalf("read %q: %v", name, err)
		}
		if isBuiltin != 1 {
			t.Errorf("category %q is_builtin = %d after re-bootstrap, want 1", name, isBuiltin)
		}
	}
	var gotCat string
	if err := db.Read.QueryRow(
		`SELECT c.name FROM tags t JOIN tag_categories c ON c.id = t.category_id WHERE t.id = ?`, tagID,
	).Scan(&gotCat); err != nil {
		t.Fatalf("read seeded tag: %v", err)
	}
	if gotCat != "species" {
		t.Errorf("seeded tag category = %q after re-bootstrap, want species", gotCat)
	}
}

func TestBootstrapBackfillsTagSources(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `DROP TABLE image_tag_sources`)
	mustExec(t, db.Write, ` INSERT INTO images (id, sha256, canonical_path, file_type, file_size) VALUES (1, 'a1', '/g/a1.png', 'png', 1); INSERT INTO tags (id, name, category_id) VALUES (101, 't1', 1), (102, 't2', 1), (103, 't3', 1), (104, 't4', 1); INSERT INTO image_tags (image_id, tag_id, is_auto, is_implied, tagger_name) VALUES (1, 101, 0, 0, NULL), (1, 102, 0, 0, 'danbooru'), (1, 103, 1, 0, 'wd-swinv2'), (1, 104, 0, 1, NULL)`)
	mustBootstrap(t, db)
	want := map[int64]string{101: "user", 102: "danbooru", 103: "wd-swinv2"}
	rows, err := db.Read.Query(`SELECT tag_id, source FROM image_tag_sources WHERE image_id = 1`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for rows.Next() {
		var id int64
		var src string
		if err := rows.Scan(&id, &src); err != nil {
			t.Fatal(err)
		}
		if prev, dup := got[id]; dup {
			t.Errorf("tag %d has two ledger rows (%s, %s), want one", id, prev, src)
		}
		got[id] = src
	}
	_ = rows.Close()
	for id, src := range want {
		if got[id] != src {
			t.Errorf("tag %d source = %q, want %q", id, got[id], src)
		}
	}
	if _, implied := got[104]; implied {
		t.Error("implied row got a ledger entry; backfill must skip is_implied = 1")
	}
	mustBootstrap(t, db)
	n := countRows(t, db, "image_tag_sources")
	if n != 3 {
		t.Errorf("ledger rows after repeat bootstrap = %d, want 3", n)
	}
}

func TestBootstrapIdempotent(t *testing.T) {
	db := openTestDB(t)

	mustBootstrap(t, db)
	mustBootstrap(t, db)
}

func TestBootstrap_ASecondRunChangesNoSchema(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	schemaVersion := func() int {
		var v int
		if err := db.Write.QueryRow(`PRAGMA schema_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := schemaVersion()

	mustBootstrap(t, db)

	if after := schemaVersion(); after != before {
		t.Errorf("schema_version %d -> %d: a second Bootstrap changed the schema", before, after)
	}
}

func TestBootstrap_DropsTheSourceMirrorIndexes(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `CREATE INDEX idx_images_source ON images(source_type);
		CREATE INDEX idx_images_source_visible ON images(source) WHERE is_missing = 0;
		CREATE INDEX idx_images_source_nocase_visible ON images(source COLLATE NOCASE) WHERE is_missing = 0;
		PRAGMA user_version = 14`)

	mustBootstrap(t, db)
	if n := countRows(t, db, "sqlite_master WHERE type = 'index' AND name LIKE 'idx_images_source%' AND name NOT LIKE 'idx_images_source_type%'"); n != 0 {
		t.Errorf("%d index(es) on the source mirror left", n)
	}
}
func TestBootstrap_DropsTheDuplicateSHA256Index(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `CREATE INDEX idx_images_sha256 ON images(sha256);
		PRAGMA user_version = 17`)

	mustBootstrap(t, db)
	if n := countRows(t, db, "sqlite_master WHERE type = 'index' AND name = 'idx_images_sha256'"); n != 0 {
		t.Error("idx_images_sha256 left")
	}
	var id, parent, notused int
	var plan string
	if err := db.Read.QueryRow(`EXPLAIN QUERY PLAN SELECT id FROM images WHERE sha256 = 'x'`).Scan(&id, &parent, &notused, &plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "sqlite_autoindex_images_1") {
		t.Errorf("a sha256 lookup plans as %q, want the UNIQUE index", plan)
	}
}

func TestBootstrap_NullsInfiniteStoredFloats(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `INSERT INTO images (id, sha256, canonical_path, folder_path, file_type, file_size) VALUES
			(1, 'a', '/g/a.png', '', 'png', 1), (2, 'b', '/g/b.png', '', 'png', 1), (3, 'c', '/g/c.cbz', '', 'cbz', 1);
		INSERT INTO sd_metadata (image_id, cfg_scale) VALUES (1, 9e999), (2, 7);
		INSERT INTO comfyui_metadata (image_id, cfg_scale) VALUES (1, -9e999);
		INSERT INTO manga_metadata (image_id, community_rating) VALUES (3, 9e999);
		PRAGMA user_version = 15`)

	mustBootstrap(t, db)
	if n := countRows(t, db, "sd_metadata WHERE cfg_scale IS NULL"); n != 1 {
		t.Errorf("sd_metadata rows with no cfg_scale = %d, want the infinite one alone", n)
	}
	if n := countRows(t, db, "sd_metadata WHERE cfg_scale = 7"); n != 1 {
		t.Errorf("a finite cfg_scale was touched")
	}
	if n := countRows(t, db, "comfyui_metadata WHERE cfg_scale IS NOT NULL"); n != 0 {
		t.Errorf("an infinite comfyui cfg_scale survived")
	}
	if n := countRows(t, db, "manga_metadata WHERE community_rating IS NOT NULL"); n != 0 {
		t.Errorf("an infinite community_rating survived")
	}
}

func TestBootstrap_AnalyzesImagesInFull(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000)
		INSERT INTO images (sha256, canonical_path, folder_path, file_type, file_size, is_missing)
		SELECT 'h' || i, '/g/' || i || '.png', '', 'png', 1, i % 100 = 0 FROM n;
		PRAGMA user_version = 15`)

	mustBootstrap(t, db)
	var stat string
	if err := db.Read.QueryRow(`SELECT stat FROM sqlite_stat1 WHERE idx = 'idx_images_missing'`).Scan(&stat); err != nil {
		t.Fatal(err)
	}
	var rows, perValue int
	if _, err := fmt.Sscanf(stat, "%d %d", &rows, &perValue); err != nil {
		t.Fatalf("stat %q: %v", stat, err)
	}
	if rows != 2000 || perValue < rows/2 {
		t.Errorf("idx_images_missing stat = %q, want 2000 rows at about 1000 per value", stat)
	}
}

func TestDeleteChildLookupsSeekAnIndex(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	for _, c := range []struct{ query, index string }{
		{`SELECT image_id FROM image_tag_sources WHERE tag_id = 1`, "idx_image_tag_sources_tag"},
		{`SELECT id FROM tags WHERE canonical_tag_id = 1`, "idx_tags_canonical"},
		{`SELECT id FROM dup_groups WHERE original_image_id = 1`, "idx_dup_groups_original"},
	} {
		details, err := QueryAll(db.Read, func(r *sql.Rows) (string, error) {
			var id, parent, notused int
			var detail string
			err := r.Scan(&id, &parent, &notused, &detail)
			return detail, err
		}, `EXPLAIN QUERY PLAN `+c.query)
		if err != nil {
			t.Fatal(err)
		}
		var plan string
		for _, detail := range details {
			plan += detail + "\n"
		}
		if !strings.Contains(plan, c.index) {
			t.Errorf("%s plans as\n%s want %s", c.query, plan, c.index)
		}
	}
}

func TestBootstrap_RefusesALibraryBeforeTheWindowAndBootstrapsAFreshOne(t *testing.T) {
	old := openTestDB(t)
	mustBootstrap(t, old)
	mustExec(t, old.Write, fmt.Sprintf(`PRAGMA user_version = %d`, MinUpgradeUserVersion-1))
	if err := Bootstrap(old); !errors.Is(err, ErrLibraryTooOld) {
		t.Errorf("a library under the window: err = %v, want ErrLibraryTooOld", err)
	}
	fresh := openTestDB(t)
	mustBootstrap(t, fresh)
}

func TestBootstrap_AFreshLibraryInterruptedAfterTheSchemaReopens(t *testing.T) {
	db := openTestDB(t)
	mustExec(t, db.Write, `CREATE TABLE idx_images_inbox_visible (x)`)
	if err := Bootstrap(db); err == nil {
		t.Fatal("the interrupted boot reported success")
	}
	mustExec(t, db.Write, `DROP TABLE idx_images_inbox_visible`)
	mustBootstrap(t, db)
}

func TestOpenTakesAPathWithURICharacters(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	for _, dir := range []string{"plain", "#photos", "q?mark", "sp ace", "pct%41", "a&b=c", filepath.Join(root, "abs#q?%41")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "monbooru.db")
		db, err := Open(path)
		if err != nil {
			t.Errorf("%s: Open: %v", dir, err)
			continue
		}
		var timeout int
		if err := db.Write.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil || timeout != 5000 {
			t.Errorf("%s: busy_timeout = %d, %v; want 5000", dir, timeout, err)
		}
		_ = db.Close()
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: the database is not at its path: %v", dir, err)
		}
	}
}

func TestForeignKeyEnforcement(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)

	_, err := db.Write.Exec(
		`INSERT INTO image_tags (image_id, tag_id) VALUES (9999, 9999)`,
	)
	if err == nil {
		t.Error("expected foreign key error, got nil")
	}
}

func TestConcurrentReads(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Go(func() {
			var n int
			if err := db.Read.QueryRow(`SELECT COUNT(*) FROM tag_categories`).Scan(&n); err != nil {
				t.Errorf("concurrent read failed: %v", err)
			}
		})
	}
	wg.Wait()
}

func TestBootstrapMangaColumns(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	for _, col := range []string{"page_count", "series"} {
		n := countRows(t, db, "pragma_table_info('images') WHERE name = ?", col)
		if n != 1 {
			t.Errorf("images.%s missing after Bootstrap", col)
		}
	}
	idxN := countRows(t, db, "sqlite_master WHERE type='index' AND name='idx_images_series'")
	if idxN != 1 {
		t.Errorf("idx_images_series not registered after Bootstrap")
	}
}

func TestShrinkMemory(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	for i := 0; i < 4; i++ {
		countRows(t, db, "tag_categories")
	}
	if err := db.ShrinkMemory(context.Background()); err != nil {
		t.Errorf("ShrinkMemory: %v", err)
	}
	var n int
	if err := db.Read.QueryRow(`SELECT COUNT(*) FROM tag_categories`).Scan(&n); err != nil {
		t.Errorf("read after shrink: %v", err)
	}
}

func TestShrinkMemoryAndOptimizeDoNotDeadlock(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	for round := 0; round < 20; round++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		errs := make(chan error, 2)
		go func() { errs <- db.Optimize(ctx) }()
		go func() { errs <- db.ShrinkMemory(ctx) }()
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		cancel()
	}
}

func TestShrinkMemorySkipsAPoolAReaderHolds(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	held, err := db.Read.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	start := time.Now()
	if err := db.ShrinkMemory(context.Background()); !errors.Is(err, ErrPoolBusy) {
		t.Fatalf("ShrinkMemory with a reader held = %v, want ErrPoolBusy", err)
	}
	if waited := time.Since(start); waited > 3*eachConnWait {
		t.Errorf("the pass waited %v on the held reader", waited)
	}
	var n int
	if err := db.Read.QueryRow(`SELECT COUNT(*) FROM tag_categories`).Scan(&n); err != nil {
		t.Errorf("read after the skipped pass: %v", err)
	}
}

func TestOptimizeReachesPooledReaders(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	const q = `SELECT COUNT(DISTINCT fp.old_id) FROM folded_tag_pairs fp
		JOIN tags o ON o.id = fp.old_id AND o.is_alias = 0
		JOIN tags n ON n.id = fp.new_id AND n.is_alias = 0 AND n.category_id = o.category_id`
	plan := func() string {
		rows, err := db.Read.Query(`EXPLAIN QUERY PLAN ` + q)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var steps []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			steps = append(steps, detail)
		}
		return strings.Join(steps, "; ")
	}

	if got := plan(); !strings.Contains(got, "idx_tags_category") {
		t.Fatalf("stale plan = %q, want the per-category scan", got)
	}
	tx, err := db.Write.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2000; i++ {
		if _, err := tx.Exec(`INSERT INTO tags(name, category_id) VALUES (?, 1)`, fmt.Sprintf("t%04d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.Optimize(context.Background()); err != nil {
		t.Fatalf("Optimize: %v", err)
	}
	if got := plan(); strings.Contains(got, "idx_tags_category") {
		t.Errorf("reader plan = %q, still the per-category scan after Optimize", got)
	}
}

func TestBasenameSQL(t *testing.T) {
	db := openTestDB(t)
	tests := []struct {
		name string
		path string
		want string
	}{
		{"posix", "/gallery/2024/jan/x.png", "x.png"},
		{"windows", `C:\gallery\2024\jan\x.png`, "x.png"},
		{"mixed", `C:/gallery\x.png`, "x.png"},
		{"bare name", "x.png", "x.png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			if err := db.Read.QueryRow(`SELECT basename(?)`, tt.path).Scan(&got); err != nil {
				t.Fatalf("basename(%q): %v", tt.path, err)
			}
			if got != tt.want {
				t.Errorf("basename(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
	var null sql.NullString
	if err := db.Read.QueryRow(`SELECT basename(NULL)`).Scan(&null); err != nil {
		t.Fatalf("basename(NULL): %v", err)
	}
	if null.Valid {
		t.Errorf("basename(NULL) = %q, want NULL", null.String)
	}
}

func TestRandomKeySQLMatchesRandomSortKey(t *testing.T) {
	db := openTestDB(t)
	for _, tt := range [][2]int64{{1, 7}, {0, 0}, {108166, 12345}, {-1, math.MinInt64}, {math.MaxInt64, -3}} {
		var got int64
		if err := db.Read.QueryRow(`SELECT random_key(?, ?)`, tt[0], tt[1]).Scan(&got); err != nil {
			t.Fatalf("random_key(%d, %d): %v", tt[0], tt[1], err)
		}
		if want := int64(RandomSortKey(tt[0], tt[1])); got != want {
			t.Errorf("random_key(%d, %d) = %d, want %d", tt[0], tt[1], got, want)
		}
	}
}

func TestHammingDistSQL(t *testing.T) {
	db := openTestDB(t)
	for _, tt := range [][3]int64{{0, 0, 0}, {-1, 0, 64}, {0b1011, 0b0010, 2}, {math.MinInt64, math.MaxInt64, 64}} {
		var got int64
		if err := db.Read.QueryRow(`SELECT hammingdist(?, ?)`, tt[0], tt[1]).Scan(&got); err != nil {
			t.Fatalf("hammingdist(%d, %d): %v", tt[0], tt[1], err)
		}
		if got != tt[2] {
			t.Errorf("hammingdist(%d, %d) = %d, want %d", tt[0], tt[1], got, tt[2])
		}
	}
}

func TestSQLFunctionsGiveNullForAnotherType(t *testing.T) {
	db := openTestDB(t)
	for _, q := range []string{`SELECT basename(12)`, `SELECT basename(x'612f62')`, `SELECT hammingdist('1', 2)`, `SELECT hammingdist(1, NULL)`, `SELECT random_key(1.5, 2)`, `SELECT random_key(1, 'a')`} {
		var got any
		if err := db.Read.QueryRow(q).Scan(&got); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if got != nil {
			t.Errorf("%s = %v, want NULL", q, got)
		}
	}
}

func TestBootstrapUpgradeMatrix(t *testing.T) {
	for v := 0; v <= bootstrapSchemaVersion; v++ {
		t.Run(fmt.Sprintf("from_v%d", v), func(t *testing.T) {
			db := openTestDB(t)
			mustBootstrap(t, db)
			if _, err := db.Write.Exec(`
				INSERT INTO images (id, sha256, canonical_path, folder_path, file_type, file_size, is_missing) VALUES
					(1, 'a', '/srv/g/2024/jan/a.png', '2024/jan', 'png', 1, 0),
					(2, 'b', '/srv/g/root.png',       '',         'png', 1, 0);
				INSERT INTO potential_relation_pairs (a_image_id, b_image_id, distance, source, score)
					VALUES (1, 2, 0, 'tags', 0.8)`,
			); err != nil {
				t.Fatalf("seed: %v", err)
			}
			mustExec(t, db.Write, fmt.Sprintf(`PRAGMA user_version = %d`, v))
			marker := func() int {
				t.Helper()
				var m int
				if err := db.Read.QueryRow(`PRAGMA user_version`).Scan(&m); err != nil {
					t.Fatal(err)
				}
				return m
			}

			if v < MinUpgradeUserVersion {
				before := schemaShape(t, db)
				if err := Bootstrap(db); !errors.Is(err, ErrLibraryTooOld) || !strings.Contains(err.Error(), UpgradeVia) {
					t.Fatalf("from v%d: err = %v, want the refusal naming %s", v, err, UpgradeVia)
				}
				if got := marker(); got != v {
					t.Errorf("a refused library's user_version moved to %d", got)
				}
				if !slices.Equal(schemaShape(t, db), before) {
					t.Error("a refused library's schema was written to")
				}
				if got := countRows(t, db, "potential_relation_pairs"); got != 1 {
					t.Errorf("a refused library was written to: %d pairs left, want 1", got)
				}
				return
			}
			mustBootstrap(t, db)
			if got := marker(); got != bootstrapSchemaVersion {
				t.Errorf("user_version = %d, want %d", got, bootstrapSchemaVersion)
			}
			shape := schemaShape(t, db)
			for i := 0; i < 2; i++ {
				mustBootstrap(t, db)
			}
			if !slices.Equal(schemaShape(t, db), shape) {
				t.Error("a re-boot changed the schema")
			}
			if images, pairs := countRows(t, db, "images"), countRows(t, db, "potential_relation_pairs"); images != 2 || pairs != 1 {
				t.Errorf("from v%d: %d images and %d pairs, want 2 and 1", v, images, pairs)
			}
		})
	}
}

func schemaShape(t *testing.T, d *DB) []string {
	t.Helper()
	out, err := QueryStrings(d.Read, `
		SELECT m.type || ' ' || m.name || ' ' || COALESCE(CASE WHEN m.type IN ('index', 'trigger') THEN m.sql END, '')
		  FROM sqlite_master m WHERE m.name NOT LIKE 'sqlite_%'
		UNION ALL
		SELECT 'column ' || m.name || '.' || p.name || ' ' || p.type || ' ' || p."notnull" || ' ' || COALESCE(p.dflt_value, '') || ' ' || p.pk || ' ' || p.hidden
		  FROM sqlite_master m, pragma_table_xinfo(m.name) p
		 WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND m.sql NOT LIKE 'CREATE VIRTUAL%'`)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func TestBootstrap_ALibraryAtTheFloorConvergesOnAFreshOne(t *testing.T) {
	dump, err := os.ReadFile(filepath.Join("testdata", "v1.19.0-schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	floor := openTestDB(t)
	mustExec(t, floor.Write, string(dump))
	if marker := countRows(t, floor, "pragma_user_version WHERE user_version = ?", MinUpgradeUserVersion); marker != 1 {
		t.Fatalf("the floor dump is not at marker %d", MinUpgradeUserVersion)
	}
	mustBootstrap(t, floor)
	fresh := openTestDB(t)
	mustBootstrap(t, fresh)

	upgraded, want := schemaShape(t, floor), schemaShape(t, fresh)
	for _, row := range upgraded {
		if !slices.Contains(want, row) {
			t.Errorf("only the upgraded library has %s", row)
		}
	}
	for _, row := range want {
		if !slices.Contains(upgraded, row) {
			t.Errorf("only a fresh library has %s", row)
		}
	}
}

func TestBootstrapWidensDerivativeEdgesKey(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, ` INSERT INTO images (id, sha256, canonical_path, file_type, file_size) VALUES (1, 'a', '/srv/g/a.png', 'png', 1), (2, 'b', '/srv/g/b.png', 'png', 1), (3, 'c', '/srv/g/c.png', 'png', 1); DROP TABLE derivative_edges; CREATE TABLE derivative_edges ( derivative_image_id INTEGER PRIMARY KEY REFERENCES images(id) ON DELETE CASCADE, source_image_id     INTEGER NOT NULL    REFERENCES images(id) ON DELETE CASCADE, created_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')) ); INSERT INTO derivative_edges (derivative_image_id, source_image_id, created_at) VALUES (3, 1, 'seeded')`)

	mustBootstrap(t, db)

	var src, ts string
	if err := db.Read.QueryRow(
		`SELECT source_image_id, created_at FROM derivative_edges WHERE derivative_image_id = 3`,
	).Scan(&src, &ts); err != nil {
		t.Fatalf("seeded edge lost: %v", err)
	}
	if src != "1" || ts != "seeded" {
		t.Fatalf("edge = (%s, %s), want (1, seeded)", src, ts)
	}
	mustExec(t, db.Write, `INSERT INTO derivative_edges (derivative_image_id, source_image_id) VALUES (3, 2)`)
	if _, err := db.Write.Exec(
		`INSERT INTO derivative_edges (derivative_image_id, source_image_id) VALUES (3, 2)`,
	); err == nil {
		t.Fatal("duplicate edge accepted, want a primary-key conflict")
	}
	idx := countRows(t, db, "sqlite_master WHERE type = 'index' AND name = 'idx_derivative_edges_source'")
	if idx != 1 {
		t.Fatal("idx_derivative_edges_source did not survive the rebuild")
	}

	mustBootstrap(t, db)
	edges := countRows(t, db, "derivative_edges")
	if edges != 2 {
		t.Fatalf("edges after re-Bootstrap = %d, want 2", edges)
	}
}

func TestBootstrapDissolvesDegenerateRelationGroups(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, ` INSERT INTO images (id, sha256, canonical_path, file_type, file_size) VALUES (1, 'a', '/srv/g/a.png', 'png', 1), (2, 'b', '/srv/g/b.png', 'png', 1), (3, 'c', '/srv/g/c.png', 'png', 1), (4, 'd', '/srv/g/d.png', 'png', 1), (5, 'e', '/srv/g/e.png', 'png', 1), (6, 'f', '/srv/g/f.png', 'png', 1); INSERT INTO alt_groups (id) VALUES (10), (11), (12); INSERT INTO alt_group_members (image_id, group_id) VALUES (1, 10), (2, 10), (3, 12); INSERT INTO dup_groups (id, original_image_id) VALUES (20, 4), (21, 5); INSERT INTO dup_group_members (image_id, group_id) VALUES (4, 20), (5, 21), (6, 21)`)

	mustBootstrap(t, db)

	for _, tc := range []struct {
		query string
		want  []int64
	}{
		{`SELECT id FROM alt_groups ORDER BY id`, []int64{10}},
		{`SELECT image_id FROM alt_group_members ORDER BY image_id`, []int64{1, 2}},
		{`SELECT id FROM dup_groups ORDER BY id`, []int64{21}},
		{`SELECT image_id FROM dup_group_members ORDER BY image_id`, []int64{5, 6}},
	} {
		got, err := QueryIDs(db.Read, tc.query)
		if err != nil {
			t.Fatalf("%s: %v", tc.query, err)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s = %v, want %v", tc.query, got, tc.want)
		}
	}

	images := countRows(t, db, "images")
	if images != 6 {
		t.Errorf("images = %d, want 6 (the sweep must not reach past the group rows)", images)
	}
}

func seedVerdictRows(t *testing.T, db *DB) {
	t.Helper()
	mustExec(t, db.Write, ` INSERT INTO images (id, sha256, md5, canonical_path, file_type, file_size) VALUES (1, 'a', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', '/g/1.png', 'png', 1), (2, 'b', 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', '/g/2.png', 'png', 1), (3, 'c', '',                                 '/g/3.png', 'png', 1), (4, 'd', 'dddddddddddddddddddddddddddddddd', '/g/4.png', 'png', 1); INSERT INTO image_sources (image_id, site, post_id, url, md5) VALUES (1, 'danbooru', '1', 'https://d/1', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'), (2, 'danbooru', '2', 'https://d/2', 'CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC'), (3, 'danbooru', '3', 'https://d/3', 'eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee'), (4, 'danbooru', '4', 'https://d/4', '')`)
}

func verdictOf(t *testing.T, db *DB, imageID int64) string {
	t.Helper()
	var v string
	if err := db.Read.QueryRow(
		`SELECT md5_match FROM image_sources WHERE image_id = ?`, imageID).Scan(&v); err != nil {
		t.Fatalf("read verdict for image %d: %v", imageID, err)
	}
	return v
}
func TestLocalDigestArrivingSettlesTheOrigins(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	seedVerdictRows(t, db)
	if got := verdictOf(t, db, 3); got != "" {
		t.Fatalf("image 3 verdict = %q before its file was hashed, want empty", got)
	}

	mustExec(t, db.Write, `UPDATE images SET md5 = 'ffffffffffffffffffffffffffffffff' WHERE id = 3`)
	if got := verdictOf(t, db, 3); got != "differ" {
		t.Errorf("image 3 verdict = %q after hashing, want differ", got)
	}

	mustExec(t, db.Write, `UPDATE images SET md5 = 'eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee' WHERE id = 3`)
	if got := verdictOf(t, db, 3); got != "match" {
		t.Errorf("image 3 verdict = %q after the local file became the source's, want match", got)
	}
}

func TestSourceClaimWritesTheVerdict(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	seedVerdictRows(t, db)

	if got := verdictOf(t, db, 1); got != "match" {
		t.Errorf("equal digests = %q, want match", got)
	}
	if got := verdictOf(t, db, 2); got != "differ" {
		t.Errorf("differing digests = %q, want differ (uppercase claim)", got)
	}

	mustExec(t, db.Write, `UPDATE image_sources SET md5 = 'dddddddddddddddddddddddddddddddd' WHERE image_id = 4`)
	if got := verdictOf(t, db, 4); got != "match" {
		t.Errorf("late claim = %q, want match", got)
	}
}

func TestKeepRulingLapsesOnANewClaim(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	seedVerdictRows(t, db)
	mustExec(t, db.Write, `UPDATE image_sources SET upgrade_kept = 1 WHERE image_id = 2`)

	kept := func() bool {
		var k bool
		if err := db.Read.QueryRow(
			`SELECT upgrade_kept FROM image_sources WHERE image_id = 2`).Scan(&k); err != nil {
			t.Fatal(err)
		}
		return k
	}

	mustExec(t, db.Write, `UPDATE image_sources SET md5 = 'cccccccccccccccccccccccccccccccc' WHERE image_id = 2`)
	if !kept() {
		t.Error("a re-claim of the same digest cleared the keep ruling")
	}
	mustExec(t, db.Write, `UPDATE image_sources SET md5 = '11111111111111111111111111111111' WHERE image_id = 2`)
	if kept() {
		t.Error("a new claimed digest left the keep ruling in place")
	}
}

func TestRecordedMismatchSurvivesADisagreeingClaim(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, ` INSERT INTO images (id, sha256, md5, canonical_path, file_type, file_size) VALUES (1, 'a', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', '/g/1.png', 'png', 1); INSERT INTO image_sources (image_id, site, post_id, url, md5) VALUES (1, 'danbooru', '1', 'https://d/1', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa')`)

	mustExec(t, db.Write, `UPDATE image_sources SET md5_match = 'differ' WHERE image_id = 1`)

	mustExec(t, db.Write, `UPDATE images SET md5 = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' WHERE id = 1`)
	if got := verdictOf(t, db, 1); got != "differ" {
		t.Errorf("verdict after a no-op digest rewrite = %q, want differ", got)
	}

	mustExec(t, db.Write, `UPDATE images SET md5 = 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb' WHERE id = 1`)
	if got := verdictOf(t, db, 1); got != "differ" {
		t.Errorf("verdict after a real file change = %q, want differ", got)
	}
	mustExec(t, db.Write, `UPDATE images SET md5 = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' WHERE id = 1`)
	if got := verdictOf(t, db, 1); got != "match" {
		t.Errorf("verdict once the local file is the claimed one again = %q, want match", got)
	}
}

func sourceURLKeysOf(t *testing.T, db *DB, imageID int64) []string {
	t.Helper()

	keys, err := QueryStrings(db.Read, `SELECT lower(key) FROM image_source_urls WHERE image_id = ? ORDER BY key`, imageID)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestSourceURLKeysFollowTheSources(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `INSERT INTO images (id, sha256, canonical_path, file_type, file_size) VALUES (1, 'a', '/g/1.png', 'png', 1), (2, 'b', '/g/2.png', 'png', 1)`)
	mustExec(t, db.Write, `INSERT INTO image_sources (image_id, site, post_id, url, original) VALUES
		(1, 'booru', '7', 'https://booru.example/posts/7', 'https://www.Social.example/user_a/status/1'||char(13,10)||'a credit line'||char(10)||'  http://art.example/a\nb  '),
		(1, 'social', '1', 'https://social.example/user_a/status/1', ''),
		(2, 'manual', '', 'ftp://files.example/a', 'https://quote.example/"q"\')`)

	want := []string{`art.example/a\nb`, "booru.example/posts/7", "social.example/user_a/status/1"}
	if got := sourceURLKeysOf(t, db, 1); !slices.Equal(got, want) {
		t.Fatalf("keys = %q, want %q", got, want)
	}
	if got := sourceURLKeysOf(t, db, 2); !slices.Equal(got, []string{`quote.example/"q"\`}) {
		t.Errorf("keys = %q, want only the http(s) original", got)
	}

	const sameOriginal = `INSERT INTO image_sources (image_id, site, post_id, original) VALUES (1, 'social', '1', 'https://social.example/user_a/status/1')
		ON CONFLICT(image_id, site, post_id) DO UPDATE SET original = excluded.original`
	if _, err := db.Write.Exec(sameOriginal); err != nil {
		t.Fatalf("an upsert giving a second source the same original: %v", err)
	}
	if got := sourceURLKeysOf(t, db, 1); !slices.Equal(got, want) {
		t.Errorf("after the upsert: keys = %q, want %q", got, want)
	}

	mustExec(t, db.Write, `UPDATE image_sources SET original = '' WHERE image_id = 1 AND site = 'booru'`)
	if got, want := sourceURLKeysOf(t, db, 1), []string{"booru.example/posts/7", "social.example/user_a/status/1"}; !slices.Equal(got, want) {
		t.Errorf("after clearing the original: keys = %q, want %q (the social row still carries its url)", got, want)
	}
	mustExec(t, db.Write, `DELETE FROM image_sources WHERE image_id = 1 AND site = 'booru'`)
	if got := sourceURLKeysOf(t, db, 1); !slices.Equal(got, []string{"social.example/user_a/status/1"}) {
		t.Errorf("after deleting a source: keys = %q", got)
	}

	mustExec(t, db.Write, `DROP TABLE image_source_urls`)
	mustBootstrap(t, db)
	if n := countRows(t, db, "image_source_urls"); n != 2 {
		t.Errorf("backfilled %d keys, want 2", n)
	}
	mustExec(t, db.Write, `INSERT INTO image_sources (image_id, site, post_id, url) VALUES (1, 'booru', '7', 'https://booru.example/posts/7')`)
	mustExec(t, db.Write, `DELETE FROM images WHERE id = 1`)
	if got := sourceURLKeysOf(t, db, 1); len(got) != 0 {
		t.Errorf("a deleted image with two sources kept keys %q", got)
	}
	if got := sourceURLKeysOf(t, db, 2); !slices.Equal(got, []string{`quote.example/"q"\`}) {
		t.Errorf("another image's keys = %q after the delete", got)
	}

	triggers, err := QueryStrings(db.Read, `SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name LIKE 'trg_image_sources_urls_%'`)
	if err != nil || len(triggers) != 3 {
		t.Fatalf("source url triggers: %d, %v", len(triggers), err)
	}
	mustExec(t, db.Write, `DROP TRIGGER trg_image_sources_urls_ai; DROP TRIGGER trg_image_sources_urls_au; DROP TRIGGER trg_image_sources_urls_ad`)
	for _, sql := range triggers {
		mustExec(t, db.Write, strings.ReplaceAll(sql, "GROUP BY image_id, key COLLATE NOCASE", ""))
	}
	mustBootstrap(t, db)
	mustExec(t, db.Write, `INSERT INTO image_sources (image_id, site, post_id, url) VALUES (2, 'other', '', 'https://other.example/1')`)
	if _, err := db.Write.Exec(`INSERT INTO image_sources (image_id, site, post_id, original) VALUES (2, 'other', '', 'https://quote.example/"q"\')
		ON CONFLICT(image_id, site, post_id) DO UPDATE SET original = excluded.original`); err != nil {
		t.Fatalf("a library that had the triggers without their GROUP BY: %v", err)
	}
	if got, want := sourceURLKeysOf(t, db, 2), []string{"other.example/1", `quote.example/"q"\`}; !slices.Equal(got, want) {
		t.Errorf("keys = %q, want %q", got, want)
	}
}

func countRows(t *testing.T, database *DB, from string, args ...any) int {
	t.Helper()
	var n int
	if err := database.Read.QueryRow(`SELECT COUNT(*) FROM `+from, args...).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", from, err)
	}
	return n
}

func mustBootstrap(t *testing.T, database *DB) {
	t.Helper()
	if err := Bootstrap(database); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
}

func mustExec(t *testing.T, ex Execer, query string, args ...any) sql.Result {
	t.Helper()
	res, err := ex.Exec(query, args...)
	if err != nil {
		t.Fatalf("exec %s: %v", query, err)
	}
	return res
}

func TestVacuum(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "vacuum.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := Bootstrap(database); err != nil {
		t.Fatal(err)
	}
	if err := database.Vacuum(context.Background()); err != nil {
		t.Errorf("Vacuum: %v", err)
	}
}

func TestBootstrapOrdersCategoriesTheWayTheImagePageDid(t *testing.T) {
	categoryNames := func(db *DB) []string {
		t.Helper()
		names, err := QueryStrings(db.Read, `SELECT name FROM tag_categories ORDER BY position`)
		if err != nil {
			t.Fatal(err)
		}
		return names
	}
	shipped := []string{"rating", "year", "meta", "medium", "person", "artist", "copyright", "character", "species"}

	fresh := openTestDB(t)
	mustBootstrap(t, fresh)
	if got, want := categoryNames(fresh), append(slices.Clone(shipped), "general"); !slices.Equal(got, want) {
		t.Errorf("fresh library order = %v, want %v", got, want)
	}

	upgraded := openTestDB(t)
	mustBootstrap(t, upgraded)
	mustExec(t, upgraded.Write, `ALTER TABLE tag_categories DROP COLUMN position`)
	mustExec(t, upgraded.Write, `INSERT INTO tag_categories (name, color) VALUES ('zeta', '#123456'), ('alpha', '#654321')`)
	mustBootstrap(t, upgraded)
	if got, want := categoryNames(upgraded), append(slices.Clone(shipped), "alpha", "zeta", "general"); !slices.Equal(got, want) {
		t.Errorf("upgraded library order = %v, want %v", got, want)
	}

	mustExec(t, upgraded.Write, `UPDATE tag_categories SET position = -1 WHERE name = 'general'`)
	mustBootstrap(t, upgraded)
	if got := categoryNames(upgraded)[0]; got != "general" {
		t.Errorf("a later boot reset the order: first = %q, want general", got)
	}
}

func TestInWriteTxWaitsOutAnotherWriter(t *testing.T) {
	db := openTestDB(t)
	if _, err := db.Write.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY); INSERT INTO t VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	held, err := db.Read.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if _, err := held.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		_, _ = held.ExecContext(ctx, `ROLLBACK`)
	}()

	err = InWriteTx(db.Write, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM t`)
		return err
	})
	if err != nil {
		t.Fatalf("a write that reads first, under another connection's write lock: %v", err)
	}
}

func TestBootstrapBackfillsTaggerRunsFromTheAutoTagsOfStampedImages(t *testing.T) {
	d := openTestDB(t)
	if err := Bootstrap(d); err != nil {
		t.Fatal(err)
	}
	mustExec(t, d.Write, `DROP TABLE image_tagger_runs`)
	img := func(name string, stamp any) int64 {
		id, _ := mustExec(t, d.Write, `INSERT INTO images (canonical_path, file_type, file_size, sha256, auto_tagged_at, ingested_at)
			VALUES (?, 'png', 1, ?, ?, datetime('now'))`, "/g/"+name, "sha-"+name, stamp).LastInsertId()
		return id
	}
	tag := func(name string) int64 {
		id, _ := mustExec(t, d.Write, `INSERT INTO tags (name, category_id) VALUES (?, (SELECT id FROM tag_categories WHERE name = 'general'))`, name).LastInsertId()
		return id
	}
	put := func(image, tagID int64, auto int, tagger any) {
		mustExec(t, d.Write, `INSERT INTO image_tags (image_id, tag_id, is_auto, tagger_name) VALUES (?, ?, ?, ?)`, image, tagID, auto, tagger)
	}
	a, b, c := tag("a"), tag("b"), tag("c")
	read := img("read.png", "2026-01-02T03:04:05Z")
	put(read, a, 1, "wd")
	put(read, b, 1, "wd")
	put(read, c, 1, "joy")
	replaced := img("replaced.png", nil)
	put(replaced, a, 1, "wd")
	sourced := img("sourced.png", "2026-01-02T03:04:05Z")
	put(sourced, a, 0, "danbooru")
	put(sourced, b, 0, nil)

	if err := Bootstrap(d); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, d, "image_tagger_runs"); n != 2 {
		t.Errorf("runs = %d, want the two taggers of the stamped image", n)
	}
	if n := countRows(t, d, "image_tagger_runs WHERE image_id = ? AND tagged_at = '2026-01-02T03:04:05Z' AND tagger_name IN ('wd', 'joy')", read); n != 2 {
		t.Errorf("runs of the stamped image = %d, want wd and joy at its stamp", n)
	}

	mustExec(t, d.Write, `DELETE FROM image_tagger_runs`)
	if err := Bootstrap(d); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, d, "image_tagger_runs"); n != 0 {
		t.Errorf("a second start filled %d runs: the backfill belongs to the table's creation", n)
	}
	if err := BackfillTaggerRuns(d.Write); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, d, "image_tagger_runs"); n != 2 {
		t.Errorf("runs after a loaded document = %d, want 2", n)
	}
}

func globalChanges(t *testing.T, db *DB) []string {
	t.Helper()
	rows, err := db.Read.Query(`SELECT tag_id || ' ' || category || ':' || name FROM global_tag_changes ORDER BY tag_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestGlobalTagChangesAreRecorded(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	general := `(SELECT id FROM tag_categories WHERE name = 'general')`
	mustExec(t, db.Write, `INSERT INTO tags (id, name, category_id) VALUES (101, 'animation', `+general+`), (102, 'video', `+general+`), (103, 'local', `+general+`)`)

	step := func(label, stmt string, want ...string) {
		t.Helper()
		mustExec(t, db.Write, stmt)
		if got := globalChanges(t, db); !slices.Equal(got, want) {
			t.Errorf("%s: recorded %v, want %v", label, got, want)
		}
		mustExec(t, db.Write, `DELETE FROM global_tag_changes`)
	}

	step("a rule on a local tag", `INSERT INTO tags (name, category_id, is_alias, canonical_tag_id) VALUES ('loc', `+general+`, 1, 103)`)
	step("marking", `UPDATE tags SET is_global = 1 WHERE id IN (101, 102)`, "101 general:animation", "102 general:video")
	step("a usage count", `UPDATE tags SET usage_count = usage_count + 1 WHERE id = 101`)
	step("an alias", `INSERT INTO tags (id, name, category_id, is_alias, canonical_tag_id) VALUES (110, 'anime', `+general+`, 1, 101)`, "101 general:animation")
	step("an alias repointed", `UPDATE tags SET canonical_tag_id = 102 WHERE id = 110`, "101 general:animation", "102 general:video")
	step("an alias deleted", `DELETE FROM tags WHERE id = 110`, "102 general:video")
	step("an implication", `INSERT INTO tag_implications (parent_tag_id, implied_tag_id) VALUES (101, 102)`, "101 general:animation")
	step("an implication removed", `DELETE FROM tag_implications WHERE parent_tag_id = 101`, "101 general:animation")
	step("a note", `INSERT INTO tag_notes (tag_id, body) VALUES (101, 'moving pictures')`, "101 general:animation")
	step("a rename, under the old name", `UPDATE tags SET name = 'animated' WHERE id = 101`, "101 general:animation")

	removed := func(want ...string) {
		t.Helper()
		var got []string
		rows, err := db.Read.Query(`SELECT tag_id || ' ' || kind || ' ' || category || ':' || name FROM global_tag_removals ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			got = append(got, s)
		}
		if !slices.Equal(got, want) {
			t.Errorf("removals = %v, want %v", got, want)
		}
	}
	removed("101 alias general:anime", "101 implies general:video", "102 alias general:anime")

	mustExec(t, db.Write, `INSERT INTO global_tag_applying (id) VALUES (1)`)
	step("while another gallery's changes land", `UPDATE tags SET name = 'animation' WHERE id = 101`)
	mustExec(t, db.Write, `DELETE FROM global_tag_applying`)

	step("made local", `UPDATE tags SET is_global = 0 WHERE id = 102`, "102 general:video")
	step("deleted", `DELETE FROM tags WHERE id = 101`, "101 general:animation")
}

const noteUpsert = `INSERT INTO tag_notes (tag_id, body, links) VALUES (101, ?, '')
	ON CONFLICT(tag_id) DO UPDATE SET body = excluded.body, links = excluded.links`

func TestANoteUpsertOnAGlobalTagWithARecordWaiting(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `INSERT INTO tags (id, name, category_id, is_global) VALUES (101, 'animation', (SELECT id FROM tag_categories WHERE name = 'general'), 1)`)
	mustExec(t, db.Write, `DELETE FROM global_tag_changes`)

	for _, body := range []string{"first", "second", "third"} {
		if _, err := db.Write.Exec(noteUpsert, body); err != nil {
			t.Fatalf("note %q: %v", body, err)
		}
	}
	if got := globalChanges(t, db); !slices.Equal(got, []string{"101 general:animation"}) {
		t.Errorf("recorded %v, want the one record", got)
	}
	mustExec(t, db.Write, `UPDATE global_tag_changes SET tag_id = -tag_id`)
	if _, err := db.Write.Exec(noteUpsert, "fourth"); err != nil {
		t.Fatal(err)
	}
	if got := globalChanges(t, db); !slices.Equal(got, []string{"-101 general:animation", "101 general:animation"}) {
		t.Errorf("with a taken record, recorded %v, want a fresh one beside it", got)
	}
}

func TestBootstrap_ReplacesTheGlobalTagTriggersOfAnEarlierBuild(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `DROP TRIGGER trg_tag_notes_global_au;
		CREATE TRIGGER trg_tag_notes_global_au AFTER UPDATE OF body, links ON tag_notes
		BEGIN
			INSERT OR IGNORE INTO global_tag_changes (tag_id, name, category)
			SELECT t.id, t.name, c.name FROM tags t JOIN tag_categories c ON c.id = t.category_id
			 WHERE t.id = NEW.tag_id AND t.is_global = 1 AND t.is_alias = 0 AND NOT EXISTS (SELECT 1 FROM global_tag_applying);
		END`)
	mustExec(t, db.Write, `INSERT INTO tags (id, name, category_id, is_global) VALUES (101, 'animation', (SELECT id FROM tag_categories WHERE name = 'general'), 1)`)

	mustBootstrap(t, db)
	for _, body := range []string{"first", "second"} {
		if _, err := db.Write.Exec(noteUpsert, body); err != nil {
			t.Fatalf("note %q after a bootstrap: %v", body, err)
		}
	}
}

func TestBootstrap_ACategoryRenameRecordsTheGlobalTagOfAnAliasInIt(t *testing.T) {
	db := openTestDB(t)
	mustBootstrap(t, db)
	mustExec(t, db.Write, `DROP TRIGGER trg_tag_categories_global_au;
		CREATE TRIGGER trg_tag_categories_global_au AFTER UPDATE OF name ON tag_categories WHEN NEW.name != OLD.name
		BEGIN
			INSERT INTO global_tag_changes (tag_id, name, category)
			SELECT t.id, t.name, OLD.name FROM tags t
			 WHERE t.category_id = NEW.id AND t.is_global = 1 AND t.is_alias = 0 AND NOT EXISTS (SELECT 1 FROM global_tag_applying)
			   AND NOT EXISTS (SELECT 1 FROM global_tag_changes WHERE tag_id = t.id);
		END`)
	mustExec(t, db.Write, `INSERT INTO tag_categories (id, name) VALUES (50, 'studio')`)
	mustExec(t, db.Write, `INSERT INTO tags (id, name, category_id, is_global) VALUES (101, 'animation', (SELECT id FROM tag_categories WHERE name = 'general'), 1)`)
	mustExec(t, db.Write, `INSERT INTO tags (id, name, category_id, is_alias, canonical_tag_id) VALUES (110, 'anim', 50, 1, 101), (111, 'animu', 50, 1, 101)`)
	mustExec(t, db.Write, `DELETE FROM global_tag_changes`)

	mustBootstrap(t, db)
	mustExec(t, db.Write, `UPDATE tag_categories SET name = 'maker' WHERE id = 50`)
	if got := globalChanges(t, db); !slices.Equal(got, []string{"101 general:animation"}) {
		t.Errorf("recorded %v, want the global tag the aliases point at", got)
	}
	removals, err := QueryStrings(db.Read, `SELECT tag_id || ' ' || kind || ' ' || category || ':' || name FROM global_tag_removals ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"101 alias studio:anim", "101 alias studio:animu"}; !slices.Equal(removals, want) {
		t.Errorf("removals = %v, want %v", removals, want)
	}
}

func openRelease(t *testing.T, version string) *DB {
	t.Helper()
	dump, err := os.ReadFile(filepath.Join("testdata", version+"-schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	d := openTestDB(t)
	mustExec(t, d.Write, string(dump))
	return d
}

const seedImageRows = `INSERT INTO images (id, sha256, canonical_path, file_type, file_size) VALUES
	(1, 'a', '/g/a.png', 'png', 1), (2, 'b', '/g/b.png', 'png', 1), (3, 'c', '/g/c.png', 'png', 1)`

func collectionRows(t *testing.T, d *DB) map[string]int64 {
	t.Helper()
	type row struct {
		name string
		id   int64
	}
	rows, err := QueryAll(d.Read, ScanRow(func(r *row) []any { return []any{&r.name, &r.id} }), `SELECT name, id FROM collections`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, r := range rows {
		out[r.name] = r.id
	}
	return out
}

func TestBootstrap_AnOlderLibrarysCollectionsGetIDs(t *testing.T) {
	d := openRelease(t, "v1.25.1")
	mustExec(t, d.Write, seedImageRows)
	mustExec(t, d.Write, `INSERT INTO image_collections (image_id, name, position) VALUES (1, 'Beach', 1), (2, 'beach', 2), (3, 'Alps', NULL)`)
	mustExec(t, d.Write, `UPDATE images SET is_missing = 1 WHERE id = 3`)
	counts := func() []string {
		t.Helper()
		out, err := QueryStrings(d.Read, `SELECT name || ' ' || visible_count FROM collection_counts ORDER BY name`)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := counts()
	mustBootstrap(t, d)
	if got := counts(); !slices.Equal(got, before) {
		t.Errorf("counts = %v, want %v", got, before)
	}
	ids := collectionRows(t, d)
	if len(ids) != 2 || ids["Beach"] == 0 || ids["Alps"] == 0 {
		t.Fatalf("collections = %v, want an id for Beach and Alps", ids)
	}
	mustBootstrap(t, d)
	if again := collectionRows(t, d); again["Beach"] != ids["Beach"] || again["Alps"] != ids["Alps"] {
		t.Errorf("a reboot changed the ids: %v, then %v", ids, again)
	}
}

func TestCollectionRowsFollowTheirMembers(t *testing.T) {
	d := openTestDB(t)
	mustBootstrap(t, d)
	mustExec(t, d.Write, seedImageRows)
	mustExec(t, d.Write, `INSERT OR IGNORE INTO image_collections (image_id, name) VALUES (1, 'Old'), (2, 'Old')`)
	old := collectionRows(t, d)["Old"]

	mustExec(t, d.Write, `UPDATE image_collections SET name = 'New' WHERE image_id = 1`)
	split := collectionRows(t, d)
	if split["Old"] != old || split["New"] == 0 || split["New"] == old {
		t.Fatalf("after a split: %v, want Old still %d and New apart", split, old)
	}
	mustExec(t, d.Write, `UPDATE image_collections SET name = 'new' WHERE name = 'New'`)
	if got := collectionRows(t, d); got["new"] != split["New"] {
		t.Errorf("after a recase: %v, want new under %d", got, split["New"])
	}
	mustExec(t, d.Write, `DELETE FROM images WHERE id = 2`)
	if got := collectionRows(t, d); len(got) != 1 {
		t.Errorf("deleting the last member's image left %v", got)
	}
	mustExec(t, d.Write, `INSERT INTO image_collections (image_id, name) VALUES (3, 'Old')`)
	if got := collectionRows(t, d)["Old"]; got <= split["New"] {
		t.Errorf("a name used again got id %d, want a new one", got)
	}
}

func TestBootstrapSettlesARenameKilledHalfWay(t *testing.T) {
	d := openTestDB(t)
	mustBootstrap(t, d)
	mustExec(t, d.Write, seedImageRows)
	mustExec(t, d.Write, `INSERT INTO image_collections (image_id, name) VALUES (1, 'Old'), (2, 'Old')`)
	mustExec(t, d.Write, `UPDATE collections SET name = 'New'; UPDATE image_collections SET name = 'New' WHERE image_id = 1`)
	mustBootstrap(t, d)
	if got := collectionRows(t, d); len(got) != 2 || got["Old"] == 0 || got["New"] == 0 {
		t.Errorf("collections = %v, want Old and New", got)
	}
}
