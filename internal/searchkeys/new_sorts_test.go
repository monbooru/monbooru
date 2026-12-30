package searchkeys

import (
	"context"
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/search"
)

type sortRow struct {
	id          int64
	name        string
	width       any
	height      any
	tagCount    int64
	createdSec  int64
	createdNsec int64
	modSec      int64
	modNsec     int64
}

func insertSortRows(t *testing.T, database *db.DB, rows []sortRow) {
	t.Helper()
	for _, r := range rows {
		path := "/sort/" + r.name
		mustExec(t, database.Write,
			`INSERT INTO images (id, sha256, canonical_path, folder_path, file_type, width, height, file_size, tag_count)
			 VALUES (?, ?, ?, 'sort', 'png', ?, ?, 1, ?)`,
			r.id, "sha"+r.name, path, r.width, r.height, r.tagCount,
		)
		mustExec(t, database.Write,
			`INSERT INTO image_paths (image_id, path, is_canonical, mtime_unix, mtime_nsec, created_unix, created_nsec)
			 VALUES (?, ?, 1, ?, ?, ?, ?)`,
			r.id, path, r.modSec, r.modNsec, r.createdSec, r.createdNsec,
		)
	}
}

func assertSortOrder(t *testing.T, database *db.DB, sort, order string, want []int64) {
	t.Helper()
	q := search.Query{Sort: sort, Order: order, Page: 1, Limit: 40, SkipCount: true}
	got := resultIDs(mustExecute(t, database, q))
	if !slices.Equal(got, want) {
		t.Errorf("sort %s %s = %v, want %v", sort, order, got, want)
	}
	if order != "" {
		assertAdjacencyChain(t, database, search.Query{Sort: sort, Order: order}, want)
	}
}

func TestBuiltInSorts_FileProperties(t *testing.T) {
	database, _ := setupSearchDB(t)
	rows := []sortRow{
		{1, "Zeta.png", 100, 100, 2, 1, 0, 1, 0}, // 10,000 pixels
		{2, "alpha.png", 50, 300, 0, 1, 0, 1, 0}, // 15,000 pixels
		{3, "Alpha.png", 300, 50, 5, 1, 0, 1, 0}, // 15,000 pixels
		{4, "beta.png", nil, 100, 1, 1, 0, 1, 0}, // unknown resolution
		{5, "BETA.png", 100, nil, 0, 1, 0, 1, 0}, // unknown resolution
		{6, "gamma.png", 10, 10, 3, 1, 0, 1, 0},  // 100 pixels
	}
	insertSortRows(t, database, rows)

	assertSortOrder(t, database, "filename", "", []int64{2, 3, 4, 5, 6, 1})
	assertSortOrder(t, database, "filename", "asc", []int64{2, 3, 4, 5, 6, 1})
	assertSortOrder(t, database, "filename", "desc", []int64{1, 6, 5, 4, 3, 2})

	assertSortOrder(t, database, "resolution", "", []int64{3, 2, 1, 6, 5, 4})
	assertSortOrder(t, database, "resolution", "desc", []int64{3, 2, 1, 6, 5, 4})
	assertSortOrder(t, database, "resolution", "asc", []int64{6, 1, 2, 3, 4, 5})

	assertSortOrder(t, database, "width", "", []int64{3, 5, 1, 2, 6, 4})
	assertSortOrder(t, database, "width", "desc", []int64{3, 5, 1, 2, 6, 4})
	assertSortOrder(t, database, "width", "asc", []int64{6, 2, 1, 5, 3, 4})

	assertSortOrder(t, database, "height", "", []int64{2, 4, 1, 3, 6, 5})
	assertSortOrder(t, database, "height", "desc", []int64{2, 4, 1, 3, 6, 5})
	assertSortOrder(t, database, "height", "asc", []int64{6, 3, 1, 4, 2, 5})

	assertSortOrder(t, database, "tagcount", "", []int64{3, 6, 1, 4, 5, 2})
	assertSortOrder(t, database, "tagcount", "desc", []int64{3, 6, 1, 4, 5, 2})
	assertSortOrder(t, database, "tagcount", "asc", []int64{2, 5, 4, 1, 6, 3})
}

func TestBuiltInSorts_TimestampsUseCanonicalPathAndFullPrecision(t *testing.T) {
	database, _ := setupSearchDB(t)
	rows := []sortRow{
		{1, "a.png", 10, 10, 0, 500, 900, 400, 200},
		{2, "b.png", 10, 10, 0, 500, 100, 500, 200},
		{3, "c.png", 10, 10, 0, 300, 0, 600, 0},
		{4, "d.png", 10, 10, 0, 0, 0, 0, 0},
		{5, "e.png", 10, 10, 0, 0, 0, 700, 0},
		{6, "f.png", 10, 10, 0, 600, 0, 0, 0},
	}
	insertSortRows(t, database, rows)
	// An alias's newer timestamps must never enter the image's sort key.
	mustExec(t, database.Write,
		`INSERT INTO image_paths (image_id, path, is_canonical, mtime_unix, mtime_nsec, created_unix, created_nsec)
		 VALUES (1, '/sort/a-alias.png', 0, 900, 0, 900, 0)`,
	)

	assertSortOrder(t, database, "created", "", []int64{6, 1, 2, 3, 5, 4})
	assertSortOrder(t, database, "created", "desc", []int64{6, 1, 2, 3, 5, 4})
	assertSortOrder(t, database, "created", "asc", []int64{3, 2, 1, 6, 4, 5})

	assertSortOrder(t, database, "modified", "", []int64{5, 3, 2, 1, 6, 4})
	assertSortOrder(t, database, "modified", "desc", []int64{5, 3, 2, 1, 6, 4})
	assertSortOrder(t, database, "modified", "asc", []int64{1, 2, 3, 5, 4, 6})
}

func TestBuiltInSorts_Color(t *testing.T) {
	database, _ := setupSearchDB(t)
	rows := []sortRow{
		{1, "r1.png", 10, 10, 0, 1, 0, 1, 0},
		{2, "b.png", 10, 10, 0, 1, 0, 1, 0},
		{3, "neutral.png", 10, 10, 0, 1, 0, 1, 0},
		{4, "unknown.png", 10, 10, 0, 1, 0, 1, 0},
		{5, "orange.png", 10, 10, 0, 1, 0, 1, 0},
		{6, "r2.png", 10, 10, 0, 1, 0, 1, 0},
	}
	insertSortRows(t, database, rows)
	for id, bucket := range map[int64]int{
		1: item.ColorRed,
		2: item.ColorBlue,
		3: item.ColorNeutral,
		5: item.ColorOrange,
		6: item.ColorRed,
	} {
		mustExec(t, database.Write, `UPDATE images SET color_bucket = ? WHERE id = ?`, bucket, id)
	}

	assertSortOrder(t, database, "color", "", []int64{1, 6, 5, 2, 3, 4})
	assertSortOrder(t, database, "color", "asc", []int64{1, 6, 5, 2, 3, 4})
	assertSortOrder(t, database, "color", "desc", []int64{2, 5, 6, 1, 4, 3})
}

func TestBuiltInSorts_CursorPagesAgreeWithTheOrder(t *testing.T) {
	database, _ := setupSearchDB(t)
	rows := []sortRow{
		{1, "a.png", 100, 100, 2, 500, 900, 400, 200},
		{2, "A.PNG", 50, 300, 0, 500, 100, 500, 200},
		{3, "b.png", nil, 100, 5, 300, 0, 600, 0},
		{4, "C.png", 10, 10, 1, 0, 0, 0, 0},
		{5, "c.png", 10, 10, 0, 0, 0, 700, 0},
	}
	insertSortRows(t, database, rows)

	for _, tc := range []struct {
		sort, order string
		want        []int64
	}{
		{"filename", "asc", []int64{1, 2, 3, 4, 5}},
		{"resolution", "desc", []int64{2, 1, 5, 4, 3}},
		{"width", "desc", []int64{1, 2, 5, 4, 3}},
		{"width", "asc", []int64{4, 5, 2, 1, 3}},
		{"height", "desc", []int64{2, 3, 1, 5, 4}},
		{"height", "asc", []int64{4, 5, 1, 3, 2}},
		{"color", "asc", []int64{1, 2, 3, 4, 5}},
		{"tagcount", "asc", []int64{2, 5, 4, 1, 3}},
		{"created", "desc", []int64{1, 2, 3, 5, 4}},
		{"created", "asc", []int64{3, 2, 1, 4, 5}},
		{"modified", "desc", []int64{5, 3, 2, 1, 4}},
		{"modified", "asc", []int64{1, 2, 3, 5, 4}},
	} {
		t.Run(tc.sort+"-"+tc.order, func(t *testing.T) {
			assertSortOrder(t, database, tc.sort, tc.order, tc.want)
			for i := 0; i < len(tc.want)-1; i++ {
				q := search.Query{Sort: tc.sort, Order: tc.order, Page: 1, Limit: 2, SkipCount: true, After: tc.want[i]}
				res, err := search.Execute(context.Background(), testSource(database), q)
				if err != nil {
					t.Fatal(err)
				}
				got := resultIDs(res)
				end := min(i+3, len(tc.want))
				if want := tc.want[i+1 : end]; !slices.Equal(got, want) {
					t.Errorf("after %d = %v, want %v", tc.want[i], got, want)
				}
			}
			for i := 1; i < len(tc.want); i++ {
				q := search.Query{Sort: tc.sort, Order: tc.order, Page: 1, Limit: 2, SkipCount: true, Before: tc.want[i]}
				res, err := search.Execute(context.Background(), testSource(database), q)
				if err != nil {
					t.Fatal(err)
				}
				got := resultIDs(res)
				if want := tc.want[max(i-2, 0):i]; !slices.Equal(got, want) {
					t.Errorf("before %d = %v, want %v", tc.want[i], got, want)
				}
			}
		})
	}
}
