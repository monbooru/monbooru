package db

import (
	"testing"

	"github.com/monbooru/monbooru/internal/shared/plugin"
)

func readLog(t *testing.T, d *DB, after int64, types ...string) EventPage {
	t.Helper()
	p, err := d.ReadEvents(t.Context(), EventQuery{After: after, Types: types, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func setTypes(t *testing.T, d *DB, types ...string) {
	t.Helper()
	if err := d.SetEventTypes(types); err != nil {
		t.Fatal(err)
	}
}

func TestReadEvents_ATypeTurnedOffAndOnAgainIsAGap(t *testing.T) {
	const added, tagged = plugin.EventImageAdded, plugin.EventImageTags
	d := eventDB(t, added, tagged)
	mustExec(t, d.Write, `INSERT INTO image_tags (image_id, tag_id) VALUES (1, 901)`)
	kept := readLog(t, d, 0).Next

	setTypes(t, d, tagged, added)
	if readLog(t, d, kept).Gap || readLog(t, d, kept, added, tagged).Gap {
		t.Error("the same types again made a gap")
	}

	setTypes(t, d, tagged)
	if !readLog(t, d, kept, added).Gap || !readLog(t, d, 0, added).Gap || !readLog(t, d, kept, added, tagged).Gap {
		t.Error("a read of a type that is off reads on")
	}
	if readLog(t, d, kept, tagged, tagged).Gap {
		t.Error("a type named twice made a gap")
	}
	mustExec(t, d.Write, `INSERT INTO images (sha256, canonical_path, file_type, file_size) VALUES ('lost', '/lost.png', 'png', 1)`)
	setTypes(t, d, tagged, added)
	gone := readLog(t, d, kept, added)
	if !gone.Gap || !readLog(t, d, kept, tagged, added).Gap {
		t.Fatal("a cursor from before the type was turned on again reads on")
	}
	if readLog(t, d, kept, tagged).Gap || readLog(t, d, kept).Gap {
		t.Error("a read of the type that stayed on, or of none by name, is a gap")
	}
	if p := readLog(t, d, gone.Oldest, added); p.Gap || len(p.Events) != 0 {
		t.Errorf("from oldest = %+v", p)
	}
	if p := readLog(t, d, 0, added, tagged); p.Gap || len(p.Events) != 1 {
		t.Errorf("from 0 = %+v, want the one row kept", p)
	}

	setTypes(t, d)
	setTypes(t, d, tagged)
	if !readLog(t, d, gone.Oldest).Gap {
		t.Error("a read of no type by name goes on over the time all were off")
	}
}

func TestBootstrap_KeepsTheEventTypesOfATableWithoutSince(t *testing.T) {
	d := eventDB(t)
	mustExec(t, d.Write, `DROP TABLE event_types_on`)
	mustExec(t, d.Write, `CREATE TABLE event_types_on (type TEXT PRIMARY KEY) WITHOUT ROWID`)
	mustExec(t, d.Write, `INSERT INTO event_types_on (type) VALUES ('image.tags')`)
	mustExec(t, d.Write, `INSERT INTO image_tags (image_id, tag_id) VALUES (1, 901), (1, 902)`)
	cursor := int64(countRows(t, d, "events"))
	mustBootstrap(t, d)
	setTypes(t, d, plugin.EventImageTags)
	if p := readLog(t, d, cursor, plugin.EventImageTags); p.Gap {
		t.Error("the upgrade made a gap")
	}
	if n := countRows(t, d, "event_types_on WHERE since = 0"); n != 1 {
		t.Errorf("%d types on, want the one", n)
	}
}

func TestReadEvents_AnEmptyLogGivesACursorOfItsOwn(t *testing.T) {
	d := openTestDB(t)
	mustBootstrap(t, d)
	p := readLog(t, d, 0)
	if p.Next < 1 || p.Oldest < 1 {
		t.Fatalf("a log never written = %+v, want cursors past 0", p)
	}
	if again := readLog(t, d, p.Next); again.Gap || again.Next != p.Next {
		t.Errorf("read on = %+v", again)
	}
	setTypes(t, d, plugin.EventImageAdded)
	if !readLog(t, d, p.Next, plugin.EventImageAdded).Gap {
		t.Error("a cursor from before any type was on reads on")
	}
	if on := readLog(t, d, 0, plugin.EventImageAdded); on.Next <= p.Next || readLog(t, d, on.Next, plugin.EventImageAdded).Gap {
		t.Errorf("once on = %+v", on)
	}
}

func TestReadEvents_ALogWhoseFirstRowIsSeq1HasAnOldest(t *testing.T) {
	d := eventDB(t)
	mustExec(t, d.Write, `INSERT INTO events (at, type, data) VALUES (unixepoch(), 'image.added', '{}'), (unixepoch(), 'image.added', '{}')`)
	if p := readLog(t, d, 0); p.Oldest != 1 || len(p.Events) != 2 {
		t.Errorf("page = %+v", p)
	}
	if p := readLog(t, d, 1); p.Gap || len(p.Events) != 1 {
		t.Errorf("past 1 = %+v", p)
	}
}
