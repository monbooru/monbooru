package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
)

func openLibrary(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestTheDumpReplaysIntoAFreshLibrary(t *testing.T) {
	var out bytes.Buffer
	if err := run(&out); err != nil {
		t.Fatal(err)
	}
	replayed := openLibrary(t)
	if _, err := replayed.Write.Exec(out.String()); err != nil {
		t.Fatalf("replay the dump: %v", err)
	}
	fresh := openLibrary(t)
	if err := db.Bootstrap(fresh); err != nil {
		t.Fatal(err)
	}

	for _, query := range []string{
		`SELECT type || ' ' || name || ' ' || COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY 1`,
		`SELECT user_version FROM pragma_user_version`,
		`SELECT id || ' ' || name || ' ' || color || ' ' || is_builtin || ' ' || position FROM tag_categories ORDER BY id`,
		`SELECT id || ' ' || name || ' ' || category_id FROM tags ORDER BY id`,
		`SELECT n FROM tags_version`,
	} {
		got, err := db.QueryStrings(replayed.Read, query)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		want, err := db.QueryStrings(fresh.Read, query)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		if len(want) == 0 {
			t.Fatalf("%s: a fresh library answers nothing", query)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s\nthe replayed dump has %d rows, a fresh library %d", query, len(got), len(want))
			for _, row := range want {
				if !slices.Contains(got, row) {
					t.Errorf("only a fresh library has %s", row)
				}
			}
			for _, row := range got {
				if !slices.Contains(want, row) {
					t.Errorf("only the replayed dump has %s", row)
				}
			}
		}
	}
}
