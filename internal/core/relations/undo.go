package relations

import (
	"database/sql"
	"errors"
	"slices"
	"sync"

	"github.com/monbooru/monbooru/internal/core/db"
)

// lastUndo is shared by every view of a library: a write through any of
// them forgets it.
type lastUndo struct {
	mu   sync.Mutex
	snap *undoSnapshot
}

func (u *lastUndo) set(snap *undoSnapshot) {
	u.mu.Lock()
	u.snap = snap
	u.mu.Unlock()
}

func (u *lastUndo) take() *undoSnapshot {
	u.mu.Lock()
	defer u.mu.Unlock()
	snap := u.snap
	u.snap = nil
	return snap
}

type undoSnapshot struct {
	kind string
	a, b int64

	dupGroups       []undoGroup
	dupMembers      []undoMember
	altGroups       []undoGroup
	altMembers      []undoMember
	versionEdges    []undoEdge
	derivativeEdges []undoEdge
	notRelated      []undoPair
	queue           []undoQueueRow
}

type undoGroup struct {
	id       int64
	original int64
	created  string
}

type undoMember struct {
	imageID, groupID int64
	created          string
}

type undoEdge struct {
	parent, child int64
	created       string
}

type undoPair struct {
	a, b    int64
	created string
}

type undoQueueRow struct {
	a, b     int64
	distance int
	created  string
	skipped  sql.NullString
	source   string
	score    sql.NullFloat64
}

const undoQueueColumns = `a_image_id, b_image_id, distance, created_at, skipped_at, source, score`

func scanUndoQueueRows(rows *sql.Rows, dst *[]undoQueueRow) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r undoQueueRow
		if err := rows.Scan(&r.a, &r.b, &r.distance, &r.created, &r.skipped, &r.source, &r.score); err != nil {
			return err
		}
		*dst = append(*dst, r)
	}
	return rows.Err()
}

func (s *Service) clearUndo() { s.undo.set(nil) }

func (s *Service) HasUndo() bool {
	s.undo.mu.Lock()
	defer s.undo.mu.Unlock()
	return s.undo.snap != nil
}

func (s *Service) SessionDecide(kind string, left, right int64) error {
	snap, err := s.captureUndo(kind, left, right)
	if err != nil {
		return err
	}
	switch kind {
	case "skip":
		err = s.SkipPair(left, right, NowISO())
	case "duplicate":
		err = s.AddDuplicateOf(left, right)
	default:
		err = s.Add(kind, left, right)
	}
	if err != nil {
		return err
	}
	s.undo.set(snap)
	return nil
}

func (s *Service) UndoLastSessionDecision() (a, b int64, ok bool, err error) {
	snap := s.undo.take()
	if snap == nil {
		return 0, 0, false, nil
	}
	return snap.a, snap.b, true, s.restoreUndo(snap)
}

func (s *Service) captureUndo(kind string, a, b int64) (*undoSnapshot, error) {
	snap := &undoSnapshot{kind: kind, a: a, b: b}
	switch kind {
	case "duplicate":
		if err := s.captureGroups(snap, "dup_group_members", "dup_groups", true); err != nil {
			return nil, err
		}
		if err := s.captureGroupQueue(snap, "dup_group_members"); err != nil {
			return nil, err
		}
	case "alternate":
		if err := s.captureGroups(snap, "alt_group_members", "alt_groups", false); err != nil {
			return nil, err
		}
		if err := s.captureGroupQueue(snap, "alt_group_members"); err != nil {
			return nil, err
		}
	case "version":
		if err := s.captureEdges(snap, "version_edges", "parent_image_id", "child_image_id"); err != nil {
			return nil, err
		}
		if err := s.captureChainQueue(snap, "version_edges", "parent_image_id", "child_image_id"); err != nil {
			return nil, err
		}
	case "derivative":
		if err := s.captureEdges(snap, "derivative_edges", "source_image_id", "derivative_image_id"); err != nil {
			return nil, err
		}
		if err := s.captureChainQueue(snap, "derivative_edges", "source_image_id", "derivative_image_id"); err != nil {
			return nil, err
		}
	case "not_related":
		if err := s.captureNotRelated(snap); err != nil {
			return nil, err
		}
	}
	if err := s.captureQueuePair(snap); err != nil {
		return nil, err
	}
	return snap, nil
}

func (s *Service) captureGroups(snap *undoSnapshot, membersTbl, groupTbl string, withOriginal bool) error {
	cols := "g.id, 0, g.created_at"
	if withOriginal {
		cols = "g.id, g.original_image_id, g.created_at"
	}
	rows, err := s.Db.Read.Query(`
		SELECT `+cols+`, m.image_id, m.created_at
		FROM `+groupTbl+` g
		JOIN `+membersTbl+` m ON m.group_id = g.id
		WHERE g.id IN (SELECT group_id FROM `+membersTbl+` WHERE image_id IN (?, ?))`,
		snap.a, snap.b)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	groups := map[int64]undoGroup{}
	for rows.Next() {
		var g undoGroup
		var m undoMember
		if err := rows.Scan(&g.id, &g.original, &g.created, &m.imageID, &m.created); err != nil {
			return err
		}
		m.groupID = g.id
		groups[g.id] = g
		if withOriginal {
			snap.dupMembers = append(snap.dupMembers, m)
		} else {
			snap.altMembers = append(snap.altMembers, m)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, g := range groups {
		if withOriginal {
			snap.dupGroups = append(snap.dupGroups, g)
		} else {
			snap.altGroups = append(snap.altGroups, g)
		}
	}
	return nil
}

func (s *Service) captureGroupQueue(snap *undoSnapshot, membersTbl string) error {
	inGroup := `SELECT ? UNION SELECT ? UNION SELECT image_id FROM ` + membersTbl + `
		WHERE group_id IN (SELECT group_id FROM ` + membersTbl + ` WHERE image_id IN (?, ?))`
	pair := []any{snap.a, snap.b, snap.a, snap.b}
	rows, err := s.Db.Read.Query(`SELECT `+undoQueueColumns+` FROM potential_relation_pairs
		WHERE a_image_id IN (`+inGroup+`) AND b_image_id IN (`+inGroup+`)`,
		slices.Concat(pair, pair)...)
	if err != nil {
		return err
	}
	return scanUndoQueueRows(rows, &snap.queue)
}

func (s *Service) captureChainQueue(snap *undoSnapshot, table, parentCol, childCol string) error {
	above, _, err := chainSpan(s.Db.Read, table, parentCol, childCol, snap.a)
	if err != nil {
		return err
	}
	below, _, err := chainSpan(s.Db.Read, table, childCol, parentCol, snap.b)
	if err != nil {
		return err
	}
	aIn, aArgs := db.InPlaceholders(above)
	bIn, bArgs := db.InPlaceholders(below)
	rows, err := s.Db.Read.Query(`SELECT `+undoQueueColumns+` FROM potential_relation_pairs
		WHERE (a_image_id IN (`+aIn+`) AND b_image_id IN (`+bIn+`))
		   OR (a_image_id IN (`+bIn+`) AND b_image_id IN (`+aIn+`))`,
		slices.Concat(aArgs, bArgs, bArgs, aArgs)...)
	if err != nil {
		return err
	}
	return scanUndoQueueRows(rows, &snap.queue)
}

func (s *Service) captureEdges(snap *undoSnapshot, table, parentCol, childCol string) error {
	rows, err := s.Db.Read.Query(
		`SELECT `+parentCol+`, `+childCol+`, created_at FROM `+table+`
		 WHERE `+eitherWay(parentCol, childCol), snap.a, snap.b, snap.b, snap.a)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var e undoEdge
		if err := rows.Scan(&e.parent, &e.child, &e.created); err != nil {
			return err
		}
		if snap.kind == "version" {
			snap.versionEdges = append(snap.versionEdges, e)
		} else {
			snap.derivativeEdges = append(snap.derivativeEdges, e)
		}
	}
	return rows.Err()
}

func (s *Service) captureNotRelated(snap *undoSnapshot) error {
	lo, hi := CanonicalPair(snap.a, snap.b)
	var created string
	err := s.Db.Read.QueryRow(
		`SELECT created_at FROM not_related_pairs WHERE a_image_id = ? AND b_image_id = ?`, lo, hi,
	).Scan(&created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	snap.notRelated = append(snap.notRelated, undoPair{a: lo, b: hi, created: created})
	return nil
}

func (s *Service) captureQueuePair(snap *undoSnapshot) error {
	lo, hi := CanonicalPair(snap.a, snap.b)
	rows, err := s.Db.Read.Query(`SELECT `+undoQueueColumns+` FROM potential_relation_pairs
		WHERE a_image_id = ? AND b_image_id = ?`, lo, hi)
	if err != nil {
		return err
	}
	return scanUndoQueueRows(rows, &snap.queue)
}

func (s *Service) restoreUndo(snap *undoSnapshot) error {
	return s.InWriteTx(func(tx *sql.Tx) error {
		switch snap.kind {
		case "duplicate":
			if err := restoreGroupsTx(tx, snap, "dup_group_members", "dup_groups", true); err != nil {
				return err
			}
		case "alternate":
			if err := restoreGroupsTx(tx, snap, "alt_group_members", "alt_groups", false); err != nil {
				return err
			}
		case "version":
			if err := restoreEdgesTx(tx, "version_edges", "parent_image_id", "child_image_id", snap.a, snap.b, snap.versionEdges); err != nil {
				return err
			}
		case "derivative":
			if err := restoreEdgesTx(tx, "derivative_edges", "source_image_id", "derivative_image_id", snap.a, snap.b, snap.derivativeEdges); err != nil {
				return err
			}
		case "not_related":
			lo, hi := CanonicalPair(snap.a, snap.b)
			if _, err := tx.Exec(`DELETE FROM not_related_pairs WHERE a_image_id = ? AND b_image_id = ?`, lo, hi); err != nil {
				return err
			}
			for _, p := range snap.notRelated {
				if _, err := tx.Exec(
					`INSERT INTO not_related_pairs (a_image_id, b_image_id, created_at) VALUES (?, ?, ?)`,
					p.a, p.b, p.created); err != nil {
					return err
				}
			}
		}
		for _, q := range snap.queue {
			if _, err := tx.Exec(
				`INSERT OR REPLACE INTO potential_relation_pairs (`+undoQueueColumns+`)
				 VALUES (?, ?, ?, ?, ?, ?, ?)`,
				q.a, q.b, q.distance, q.created, q.skipped, q.source, q.score); err != nil {
				return err
			}
		}
		return nil
	})
}

func restoreGroupsTx(tx *sql.Tx, snap *undoSnapshot, membersTbl, groupTbl string, withOriginal bool) error {
	gids, err := db.QueryIDs(tx,
		`SELECT DISTINCT group_id FROM `+membersTbl+` WHERE image_id IN (?, ?)`, snap.a, snap.b)
	if err != nil {
		return err
	}
	if len(gids) > 0 {
		in, args := db.InPlaceholders(gids)
		if _, err := tx.Exec(`DELETE FROM `+membersTbl+` WHERE group_id IN (`+in+`)`, args...); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM `+groupTbl+` WHERE id IN (`+in+`)`, args...); err != nil {
			return err
		}
	}
	groups, members := snap.dupGroups, snap.dupMembers
	if !withOriginal {
		groups, members = snap.altGroups, snap.altMembers
	}
	for _, g := range groups {
		var err error
		if withOriginal {
			_, err = tx.Exec(
				`INSERT INTO `+groupTbl+` (id, original_image_id, created_at) VALUES (?, ?, ?)`,
				g.id, g.original, g.created)
		} else {
			_, err = tx.Exec(
				`INSERT INTO `+groupTbl+` (id, created_at) VALUES (?, ?)`, g.id, g.created)
		}
		if err != nil {
			return err
		}
	}
	for _, m := range members {
		if _, err := tx.Exec(
			`INSERT INTO `+membersTbl+` (image_id, group_id, created_at) VALUES (?, ?, ?)`,
			m.imageID, m.groupID, m.created); err != nil {
			return err
		}
	}
	return nil
}

func restoreEdgesTx(tx *sql.Tx, table, parentCol, childCol string, a, b int64, edges []undoEdge) error {
	if _, err := tx.Exec(
		`DELETE FROM `+table+` WHERE `+eitherWay(parentCol, childCol), a, b, b, a); err != nil {
		return err
	}
	for _, e := range edges {
		if _, err := tx.Exec(
			`INSERT INTO `+table+` (`+parentCol+`, `+childCol+`, created_at) VALUES (?, ?, ?)`,
			e.parent, e.child, e.created); err != nil {
			return err
		}
	}
	return nil
}
