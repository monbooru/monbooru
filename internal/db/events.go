package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// EventContext is what the event triggers cannot read from the rows: who
// writes, which gallery an image comes from or goes to, and that the writer
// records the whole operation itself.
type EventContext struct {
	Source   string
	Transfer string
	Quiet    bool
}

// Writer is the one write connection, its writes marked with an event
// context when it has one.
type Writer struct {
	*sql.DB
	events EventContext
}

// WithEvents is db with its writes marked by c, on the same connections.
func (db *DB) WithEvents(c EventContext) *DB {
	return &DB{Read: db.Read, Write: db.Write.withEvents(c)}
}

// Quiet is db with the per-image tag events of its writes left out, for an
// operation that logs itself.
func (db *DB) Quiet() *DB {
	c := db.Write.events
	c.Quiet = true
	return db.WithEvents(c)
}

func (db *DB) Events() EventContext { return db.Write.events }

func (w *Writer) withEvents(c EventContext) *Writer { return &Writer{DB: w.DB, events: c} }

func (w *Writer) Exec(query string, args ...any) (sql.Result, error) {
	return w.ExecContext(context.Background(), query, args...)
}

func (w *Writer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if w.events == (EventContext{}) {
		return w.DB.ExecContext(ctx, query, args...)
	}
	var res sql.Result
	err := InWriteTx(w, func(tx *sql.Tx) error {
		var err error
		res, err = tx.ExecContext(ctx, query, args...)
		return err
	})
	return res, err
}

// The row lives inside the transaction alone, so no other writer's change
// reads it.
func (w *Writer) enter(tx *sql.Tx) error {
	if w.events == (EventContext{}) {
		return nil
	}
	_, err := tx.Exec(`INSERT OR REPLACE INTO event_context (id, source, transfer, quiet) VALUES (1, NULLIF(?, ''), NULLIF(?, ''), ?)`,
		w.events.Source, w.events.Transfer, w.events.Quiet)
	return err
}

func (w *Writer) leave(tx *sql.Tx) error {
	if w.events == (EventContext{}) {
		return nil
	}
	_, err := tx.Exec(`DELETE FROM event_context`)
	return err
}

// Each trigger asks whether its type is wanted, so an install no plugin
// reads pays one seek of a tiny table.
func eventWanted(eventType string) string {
	return `EXISTS (SELECT 1 FROM event_types_on WHERE type = '` + eventType + `')`
}

const (
	eventSource   = `(SELECT source FROM event_context)`
	eventTransfer = `(SELECT transfer FROM event_context)`
	eventRemoved  = `, 'removed', json('true')`
	eventLoud     = `NOT EXISTS (SELECT 1 FROM event_context WHERE quiet = 1)`
)

// eventRow records one event; imageID and data are SQL, and a FROM or a
// WHERE may follow it.
func eventRow(eventType, imageID, data string) string {
	return `INSERT INTO events (at, type, image_id, source, data) SELECT unixepoch(), '` + eventType + `', ` + imageID + `, ` + eventSource + `, ` + data
}

func eventTriggers() []trigger {
	tagRow := func(row, change string) string {
		return eventRow(plugin.EventImageTags, row+".image_id", `json_object('tag', t.name, 'category', c.name, '`+change+`', json('true'))`) +
			` FROM tags t JOIN tag_categories c ON c.id = t.category_id WHERE t.id = ` + row + `.tag_id`
	}
	// A transfer names the gallery at its other end.
	moved := func(fields string) string {
		return `CASE WHEN ` + eventTransfer + ` IS NULL THEN json_object(` + fields + `) ELSE json_object(` + fields + `, 'transfer', ` + eventTransfer + `) END`
	}
	on := func(event, eventType, when string) string {
		if when != "" {
			when = " AND " + when
		}
		return event + " WHEN " + eventWanted(eventType) + when
	}
	path := `json_object('path', NEW.canonical_path)`
	const sources = `json_object('fields', json_array('sources'))`
	return append(relationTriggers(), []trigger{
		{"trg_events_images_ai", on("AFTER INSERT ON images", plugin.EventImageAdded, ""),
			eventRow(plugin.EventImageAdded, "NEW.id", moved(`'path', NEW.canonical_path, 'origin', NEW.origin, 'sha256', NEW.sha256, 'type', NEW.file_type`))},
		{"trg_events_images_ad", on("AFTER DELETE ON images", plugin.EventImageDeleted, ""),
			eventRow(plugin.EventImageDeleted, "OLD.id", moved(`'path', OLD.canonical_path, 'sha256', OLD.sha256`))},
		{"trg_events_images_path_au", on("AFTER UPDATE OF canonical_path ON images", plugin.EventImageMoved, "NEW.canonical_path IS NOT OLD.canonical_path"),
			eventRow(plugin.EventImageMoved, "NEW.id", `json_object('from', OLD.canonical_path, 'to', NEW.canonical_path)`)},
		{"trg_events_images_sha_au", on("AFTER UPDATE OF sha256 ON images", plugin.EventImageReplaced, "NEW.sha256 IS NOT OLD.sha256"),
			eventRow(plugin.EventImageReplaced, "NEW.id", `json_object('old', OLD.sha256, 'new', NEW.sha256)`)},
		{"trg_events_images_missing_au", on("AFTER UPDATE OF is_missing ON images", plugin.EventImageMissing, "OLD.is_missing = 0 AND NEW.is_missing != 0"),
			eventRow(plugin.EventImageMissing, "NEW.id", path)},
		{"trg_events_images_found_au", on("AFTER UPDATE OF is_missing ON images", plugin.EventImageFound, "OLD.is_missing != 0 AND NEW.is_missing = 0"),
			eventRow(plugin.EventImageFound, "NEW.id", path)},
		{"trg_events_image_sources_ai", on("AFTER INSERT ON image_sources", plugin.EventImageChanged, ""),
			eventRow(plugin.EventImageChanged, "NEW.image_id", sources)},
		{"trg_events_image_sources_ad", on("AFTER DELETE ON image_sources", plugin.EventImageChanged, imageThere),
			eventRow(plugin.EventImageChanged, "OLD.image_id", sources)},
		{"trg_events_image_sources_au", on("AFTER UPDATE OF "+strings.Join(sourceFields, ", ")+" ON image_sources", plugin.EventImageChanged, "("+anyMoved(sourceFields)+")"),
			eventRow(plugin.EventImageChanged, "NEW.image_id", sources)},
		{"trg_events_images_fields_au", on("AFTER UPDATE OF "+strings.Join(imageFields, ", ")+" ON images", plugin.EventImageChanged, "("+anyMoved(imageFields)+")"),
			eventRow(plugin.EventImageChanged, "NEW.id", `json_object('fields', json((SELECT json_group_array(f) FROM (`+movedFields(imageFields)+`))))`)},
		{"trg_events_collections_ai", on("AFTER INSERT ON collections", plugin.EventCollectionCreated, ""),
			eventRow(plugin.EventCollectionCreated, "NULL", `json_object('id', NEW.id, 'name', NEW.name)`)},
		{"trg_events_collections_au", on("AFTER UPDATE OF name ON collections", plugin.EventCollectionRenamed, "NEW.name IS NOT OLD.name COLLATE BINARY"),
			eventRow(plugin.EventCollectionRenamed, "NULL", `json_object('id', NEW.id, 'name', NEW.name, 'from', OLD.name)`)},
		{"trg_events_collections_ad", on("AFTER DELETE ON collections", plugin.EventCollectionDissolved, ""),
			eventRow(plugin.EventCollectionDissolved, "NULL", `json_object('id', OLD.id, 'name', OLD.name)`)},
		{"trg_events_image_tags_ai", on("AFTER INSERT ON image_tags", plugin.EventImageTags, eventLoud), tagRow("NEW", "added")},
		// The image is gone already when its own delete takes the row.
		{"trg_events_image_tags_ad", on("AFTER DELETE ON image_tags", plugin.EventImageTags, eventLoud+" AND "+imageThere), tagRow("OLD", "removed")},
	}...)
}

// memberEvent logs row's image as added to, or removed from, the collection
// row names; more conditions may follow it.
func memberEvent(row, tail string) string {
	return eventRow(plugin.EventCollectionMembers, "NULL", `json_object('id', c.id, 'name', c.name, 'ids', json_array(`+row+`.image_id)`+tail+`)`) +
		` FROM collections c WHERE c.name = ` + row + `.name AND ` + eventWanted(plugin.EventCollectionMembers)
}

func relationTriggers() []trigger {
	logged := func(name, event, when, kind, ids, tail string) trigger {
		return trigger{"trg_events_" + name, event + " WHEN " + eventWanted(plugin.EventRelationChanged) + when,
			eventRow(plugin.EventRelationChanged, "NULL", `json_object('kind', '`+kind+`', 'ids', `+ids+tail+`)`)}
	}
	there := func(col string) string { return ` AND EXISTS (SELECT 1 FROM images WHERE id = OLD.` + col + `)` }
	var out []trigger
	for _, e := range []struct{ table, kind, a, b string }{
		{"version_edges", "version", "parent_image_id", "child_image_id"},
		{"derivative_edges", "derivative", "source_image_id", "derivative_image_id"},
		{"not_related_pairs", "not_related", "a_image_id", "b_image_id"},
	} {
		out = append(out,
			logged(e.table+"_ai", "AFTER INSERT ON "+e.table, "", e.kind, `json_array(NEW.`+e.a+`, NEW.`+e.b+`)`, ""),
			logged(e.table+"_ad", "AFTER DELETE ON "+e.table, there(e.a)+there(e.b), e.kind, `json_array(OLD.`+e.a+`, OLD.`+e.b+`)`, eventRemoved))
	}
	// A row is one image joining or leaving the others, listed after it; the
	// last one out leaves none.
	for _, g := range []struct{ table, kind string }{{"dup_group_members", "duplicate"}, {"alt_group_members", "alternate"}} {
		others := func(row string) string {
			return ` FROM ` + g.table + ` m WHERE m.group_id = ` + row + `.group_id AND m.image_id != ` + row + `.image_id`
		}
		ids := func(row string) string {
			return `json((SELECT json_group_array(id) FROM (SELECT ` + row + `.image_id AS id UNION ALL SELECT m.image_id` + others(row) + `)))`
		}
		any := func(row string) string { return ` AND EXISTS (SELECT 1` + others(row) + `)` }
		out = append(out,
			logged(g.table+"_ai", "AFTER INSERT ON "+g.table, any("NEW"), g.kind, ids("NEW"), ""),
			logged(g.table+"_au", "AFTER UPDATE OF group_id ON "+g.table, " AND NEW.group_id != OLD.group_id"+any("NEW"), g.kind, ids("NEW"), ""),
			logged(g.table+"_ad", "AFTER DELETE ON "+g.table, there("image_id")+any("OLD"), g.kind, ids("OLD"), eventRemoved))
	}
	return out
}

const imageThere = `EXISTS (SELECT 1 FROM images WHERE id = OLD.image_id)`

// imageFields are the columns an image.changed event names, under the
// names the API gives them.
var imageFields = []string{"note", "original_source", "is_favorited", "is_inbox"}

var sourceFields = []string{"site", "post_id", "url", "commentary", "commentary_translated", "original"}

func anyMoved(cols []string) string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = "NEW." + c + " IS NOT OLD." + c
	}
	return strings.Join(out, " OR ")
}

func movedFields(cols []string) string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = "SELECT '" + c + "' AS f WHERE NEW." + c + " IS NOT OLD." + c
	}
	return strings.Join(out, " UNION ALL ")
}

// SetEventTypes makes types the ones the triggers record.
func (db *DB) SetEventTypes(types []string) error {
	return InWriteTx(db.Write, func(tx *sql.Tx) error {
		in, args := InPlaceholders(types)
		if _, err := tx.Exec(`DELETE FROM event_types_on WHERE type NOT IN (`+in+`)`, args...); err != nil {
			return err
		}
		for _, t := range types {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO event_types_on (type) VALUES (?)`, t); err != nil {
				return err
			}
		}
		return nil
	})
}

// EventWanted reports whether eventType is being logged, before its data is
// gathered.
func EventWanted(tx *sql.Tx, eventType string) (on bool, err error) {
	err = tx.QueryRow(`SELECT ` + eventWanted(eventType)).Scan(&on)
	return on, err
}

// LogEvent records an event no trigger can tell, under the transaction's
// event context; data is stored as JSON.
func LogEvent(tx *sql.Tx, eventType string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(eventRow(eventType, "NULL", "?")+` WHERE `+eventWanted(eventType), string(b))
	return err
}
