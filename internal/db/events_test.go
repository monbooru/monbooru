package db

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/shared/plugin"
)

func eventDB(t *testing.T, types ...string) *DB {
	t.Helper()
	d := openTestDB(t)
	mustBootstrap(t, d)
	mustExec(t, d.Write, seedImageRows)
	mustExec(t, d.Write, `INSERT INTO tags (id, name, category_id) VALUES (901, 'cat', 1), (902, 'dog', 1), (903, 'sky', 1)`)
	if err := d.SetEventTypes(types); err != nil {
		t.Fatal(err)
	}
	return d
}

func eventLog(t *testing.T, d *DB) []string {
	t.Helper()
	out, err := QueryStrings(d.Read, `SELECT type || ' ' || COALESCE(image_id, '-') || ' ' || COALESCE(source, '-') || ' ' || data FROM events ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, d.Write, `DELETE FROM events`)
	return out
}

func TestEventContext_MarksTheWritesOfItsTransactionAlone(t *testing.T) {
	d := eventDB(t, plugin.EventImageTags)
	const add = `INSERT INTO image_tags (image_id, tag_id) VALUES (?, ?)`
	marked := d.WithEvents(EventContext{Source: "plugin:quality", Transfer: "other"})

	if err := InWriteTx(marked.Write, func(tx *sql.Tx) error {
		_, err := tx.Exec(add, 1, 901)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	mustExec(t, marked.Write, add, 1, 902)
	mustExec(t, d.Write, add, 1, 903)
	want := []string{
		`image.tags 1 plugin:quality {"tag":"cat","category":"general","added":true}`,
		`image.tags 1 plugin:quality {"tag":"dog","category":"general","added":true}`,
		`image.tags 1 - {"tag":"sky","category":"general","added":true}`,
	}
	if got := eventLog(t, d); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant %q", got, want)
	}
	if n := countRows(t, d, "event_context"); n != 0 {
		t.Errorf("%d context rows outlived their transaction", n)
	}

	refused := errors.New("refused")
	if err := InWriteTx(marked.Write, func(tx *sql.Tx) error {
		if _, err := tx.Exec(add, 2, 901); err != nil {
			return err
		}
		return refused
	}); !errors.Is(err, refused) {
		t.Fatalf("err = %v", err)
	}
	if got := eventLog(t, d); len(got) != 0 || countRows(t, d, "event_context") != 0 {
		t.Errorf("a rolled-back write left %q", got)
	}

	mustExec(t, d.Quiet().Write, add, 2, 901)
	mustExec(t, d.Quiet().Write, `DELETE FROM image_tags WHERE image_id = 2`)
	if got := eventLog(t, d); len(got) != 0 {
		t.Errorf("a quiet write left %q", got)
	}
}

func TestEventContext_NamesTheOtherGalleryOfATransfer(t *testing.T) {
	d := eventDB(t, plugin.EventImageAdded)
	const add = `INSERT INTO images (id, sha256, canonical_path, file_type, file_size, origin) VALUES (?, ?, ?, 'png', 1, 'upload')`
	mustExec(t, d.WithEvents(EventContext{Source: "ci", Transfer: "other"}).Write, add, 11, "x", "/g/x.png")
	mustExec(t, d.Write, add, 12, "y", "/g/y.png")
	want := []string{
		`image.added 11 ci {"path":"/g/x.png","origin":"upload","sha256":"x","type":"png","transfer":"other"}`,
		`image.added 12 - {"path":"/g/y.png","origin":"upload","sha256":"y","type":"png"}`,
	}
	if got := eventLog(t, d); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant %q", got, want)
	}
}

func TestEvents_AreWrittenOnlyForATypeTurnedOn(t *testing.T) {
	d := eventDB(t)
	mustExec(t, d.Write, `INSERT INTO image_tags (image_id, tag_id) VALUES (1, 901)`)
	if got := eventLog(t, d); len(got) != 0 {
		t.Errorf("with no type on: %q", got)
	}
	for _, types := range [][]string{{plugin.EventImageTags, plugin.EventImageAdded}, {plugin.EventImageTags}, nil} {
		if err := d.SetEventTypes(types); err != nil {
			t.Fatal(err)
		}
		if got, err := QueryStrings(d.Read, `SELECT type FROM event_types_on`); err != nil || len(got) != len(types) {
			t.Errorf("types on = %v, %v, want %v", got, err, types)
		}
	}
}

func TestEventsPast_CountsTheEventsAsAReadFoldsThem(t *testing.T) {
	d := eventDB(t, plugin.EventImageTags)
	const add = `INSERT INTO image_tags (image_id, tag_id) VALUES (?, ?)`
	mustExec(t, d.Write, add, 1, 901)
	mustExec(t, d.Write, add, 1, 902)
	mustExec(t, d.Write, add, 1, 903)
	mustExec(t, d.WithEvents(EventContext{Source: "ci"}).Write, add, 2, 901)
	mustExec(t, d.Write, add, 2, 902)
	mustExec(t, d.Write, add, 2, 903)
	mustExec(t, d.Write, `DELETE FROM image_tags WHERE image_id = 1 AND tag_id = 901`)
	n, oldest, err := d.EventsPast(0, []string{plugin.EventImageTags}, "")
	if err != nil || n != 4 || oldest.IsZero() {
		t.Errorf("past = %d %v %v, want 4: one per run of an image's rows from one source", n, oldest, err)
	}
	if n, _, err := d.EventsPast(0, []string{plugin.EventImageTags}, "ci"); err != nil || n != 3 {
		t.Errorf("past without ci's = %d %v, want 3", n, err)
	}
	if n, oldest, err := d.EventsPast(1<<40, []string{plugin.EventImageTags}, ""); err != nil || n != 0 || !oldest.IsZero() {
		t.Errorf("past the end = %d %v %v", n, oldest, err)
	}
}
