package tags

import (
	"database/sql"

	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// quiet is s for an operation on a tag, which logs itself once in place of
// each image it touches.
func (s *Service) quiet() *Service { return s.On(s.db.Quiet()) }

type eventTag struct {
	ID       int64  `json:"id,omitempty"`
	Name     string `json:"name"`
	Category string `json:"category"`
}

type tagEvent struct {
	eventTag
	From    *eventTag `json:"from,omitempty"`
	Merged  *eventTag `json:"merged,omitempty"`
	Alias   *eventTag `json:"alias,omitempty"`
	Implied *eventTag `json:"implied,omitempty"`
	Removed bool      `json:"removed,omitempty"`
	Count   *int      `json:"count,omitempty"`
}

func readEventTag(tx *sql.Tx, id int64) (eventTag, error) {
	t := eventTag{ID: id}
	err := tx.QueryRow(`SELECT t.name, c.name FROM tags t JOIN tag_categories c ON c.id = t.category_id WHERE t.id = ?`, id).Scan(&t.Name, &t.Category)
	return t, err
}

func countCarriers(tx *sql.Tx, id int64) (*int, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM image_tags WHERE tag_id = ?`, id).Scan(&n)
	return &n, err
}

// logPair logs one operation between two tags, where places the other one
// in the event.
func logPair(tx *sql.Tx, eventType string, id, otherID int64, e tagEvent, where func(*tagEvent, *eventTag)) error {
	if on, err := db.EventWanted(tx, eventType); !on || err != nil {
		return err
	}
	tag, err := readEventTag(tx, id)
	if err != nil {
		return err
	}
	other, err := readEventTag(tx, otherID)
	if err != nil {
		return err
	}
	e.eventTag = tag
	where(&e, &other)
	return db.LogEvent(tx, eventType, e)
}

func logAlias(tx *sql.Tx, canonicalID, aliasID int64) error {
	return logPair(tx, plugin.EventTagAliased, canonicalID, aliasID, tagEvent{}, func(e *tagEvent, o *eventTag) { e.Alias = o })
}

func logImplication(tx *sql.Tx, parentID, impliedID int64, removed bool) error {
	return logPair(tx, plugin.EventTagImplied, parentID, impliedID, tagEvent{Removed: removed}, func(e *tagEvent, o *eventTag) { e.Implied = o })
}

// logMerge runs before the merge, while the images still carry mergedID.
func logMerge(tx *sql.Tx, canonicalID, mergedID int64) error {
	if on, err := db.EventWanted(tx, plugin.EventTagMerged); !on || err != nil {
		return err
	}
	n, err := countCarriers(tx, mergedID)
	if err != nil {
		return err
	}
	return logPair(tx, plugin.EventTagMerged, canonicalID, mergedID, tagEvent{Count: n}, func(e *tagEvent, o *eventTag) { e.Merged = o })
}

// logDeletes runs before the tags go, aliases left out: they follow their
// tag.
func logDeletes(tx *sql.Tx, ids []int64) error {
	if on, err := db.EventWanted(tx, plugin.EventTagDeleted); !on || err != nil {
		return err
	}
	for _, id := range ids {
		tag, err := readEventTag(tx, id)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		n, err := countCarriers(tx, id)
		if err != nil {
			return err
		}
		if err := db.LogEvent(tx, plugin.EventTagDeleted, tagEvent{eventTag: tag, Count: n}); err != nil {
			return err
		}
	}
	return nil
}

// renamesTx logs each tag of ids that work left under another name or
// category.
func renamesTx(tx *sql.Tx, ids []int64, work func() error) error {
	on, err := db.EventWanted(tx, plugin.EventTagRenamed)
	if err != nil {
		return err
	}
	if !on {
		return work()
	}
	var was []eventTag
	for _, id := range ids {
		// An unknown tag is work's to refuse.
		if t, err := readEventTag(tx, id); err == nil {
			was = append(was, t)
		}
	}
	if err := work(); err != nil {
		return err
	}
	for _, old := range was {
		now, err := readEventTag(tx, old.ID)
		if err != nil {
			return err
		}
		if now == old {
			continue
		}
		old.ID = 0
		if err := db.LogEvent(tx, plugin.EventTagRenamed, tagEvent{eventTag: now, From: &old}); err != nil {
			return err
		}
	}
	return nil
}
