package phash

import (
	"database/sql"
	"testing"
)

func TestUndoLastSessionDecision_SplitsTheMergedDuplicateGroups(t *testing.T) {
	database, svc := setupTestDB(t)
	p := insertImage(t, database, "undo_merge_p", 100)
	a := insertImage(t, database, "undo_merge_a", 101)
	q := insertImage(t, database, "undo_merge_q", 200)
	b := insertImage(t, database, "undo_merge_b", 201)
	if err := svc.AddDuplicateOf(p, a); err != nil {
		t.Fatalf("AddDuplicateOf(p, a): %v", err)
	}
	if err := svc.AddDuplicateOf(q, b); err != nil {
		t.Fatalf("AddDuplicateOf(q, b): %v", err)
	}
	pGroup, pOriginal := dupGroupOf(t, database, p)
	qGroup, qOriginal := dupGroupOf(t, database, q)
	if !pGroup.Valid || !qGroup.Valid || pGroup.Int64 == qGroup.Int64 {
		t.Fatalf("setup groups: p=%v q=%v, want two different groups", pGroup, qGroup)
	}
	// Both pairs go: the merge puts their members in one group.
	insertQueuePairRow(t, database, p, b)
	insertQueuePairRow(t, database, a, b)

	if err := svc.SessionDecide("duplicate", a, b); err != nil {
		t.Fatalf("SessionDecide: %v", err)
	}
	if n := countRows(t, database, "dup_group_members"); n != 4 {
		t.Fatalf("merged group has %d members, want 4", n)
	}
	if n := queuedPairCount(t, database, p, b); n != 0 {
		t.Fatalf("merged pair still queued, want pruned")
	}

	gotA, gotB, ok, err := svc.UndoLastSessionDecision()
	if err != nil {
		t.Fatalf("UndoLastSessionDecision: %v", err)
	}
	if !ok || gotA != a || gotB != b {
		t.Fatalf("undo returned (%d, %d, %v), want (%d, %d, true)", gotA, gotB, ok, a, b)
	}
	if n := countRows(t, database, "dup_group_members"); n != 4 {
		t.Errorf("members after undo = %d, want 4", n)
	}
	if g, o := dupGroupOf(t, database, p); g.Int64 != pGroup.Int64 || o.Int64 != pOriginal.Int64 {
		t.Errorf("p group after undo = (%v, %v), want (%v, %v)", g, o, pGroup, pOriginal)
	}
	if g, o := dupGroupOf(t, database, q); g.Int64 != qGroup.Int64 || o.Int64 != qOriginal.Int64 {
		t.Errorf("q group after undo = (%v, %v), want (%v, %v)", g, o, qGroup, qOriginal)
	}
	if n := queuedPairCount(t, database, p, b); n != 1 {
		t.Errorf("pruned pair not re-queued after undo")
	}
	if n := queuedPairCount(t, database, a, b); n != 1 {
		t.Errorf("decision pair not re-queued after undo")
	}
}

func TestUndoLastSessionDecision_TakesTheNewMemberOutAndKeepsTheGroup(t *testing.T) {
	database, svc := setupTestDB(t)
	c := insertImage(t, database, "undo_join_c", 300)
	b := insertImage(t, database, "undo_join_b", 301)
	a := insertImage(t, database, "undo_join_a", 400)
	if err := svc.AddDuplicateOf(c, b); err != nil {
		t.Fatalf("AddDuplicateOf(c, b): %v", err)
	}
	group, original := dupGroupOf(t, database, b)
	insertQueuePairRow(t, database, a, b)

	if err := svc.SessionDecide("duplicate", a, b); err != nil {
		t.Fatalf("SessionDecide: %v", err)
	}
	if g, _ := dupGroupOf(t, database, a); !g.Valid || g.Int64 != group.Int64 {
		t.Fatalf("a did not join b's group")
	}

	if _, _, ok, err := svc.UndoLastSessionDecision(); err != nil || !ok {
		t.Fatalf("UndoLastSessionDecision: ok=%v err=%v", ok, err)
	}
	if g, _ := dupGroupOf(t, database, a); g.Valid {
		t.Errorf("a still in a group after undo, want it out")
	}
	if g, o := dupGroupOf(t, database, b); !g.Valid || g.Int64 != group.Int64 || o.Int64 != original.Int64 {
		t.Errorf("b group after undo = (%v, %v), want (%v, %v)", g, o, group, original)
	}
	if n := countRows(t, database, "dup_group_members"); n != 2 {
		t.Errorf("group size after undo = %d, want 2", n)
	}
	if n := queuedPairCount(t, database, min(a, b), max(a, b)); n != 1 {
		t.Errorf("decision pair not re-queued after undo")
	}
}

func TestUndoLastSessionDecision_RequeuesThePairsWithTheGroupTheImageJoined(t *testing.T) {
	for _, kind := range []string{"duplicate", "alternate"} {
		t.Run(kind, func(t *testing.T) {
			database, svc := setupTestDB(t)
			c := insertImage(t, database, "undo_joined_c_"+kind, 300)
			b := insertImage(t, database, "undo_joined_b_"+kind, 301)
			a := insertImage(t, database, "undo_joined_a_"+kind, 400)
			if err := svc.Add(kind, c, b); err != nil {
				t.Fatalf("Add(%s, c, b): %v", kind, err)
			}
			insertQueuePairRow(t, database, a, b)
			insertQueuePairRow(t, database, a, c)

			if err := svc.SessionDecide(kind, a, b); err != nil {
				t.Fatalf("SessionDecide: %v", err)
			}
			if n := countRows(t, database, "potential_relation_pairs"); n != 0 {
				t.Fatalf("queue holds %d pairs after the join, want 0", n)
			}

			if _, _, ok, err := svc.UndoLastSessionDecision(); err != nil || !ok {
				t.Fatalf("UndoLastSessionDecision: ok=%v err=%v", ok, err)
			}
			if n := queuedPairCount(t, database, min(a, c), max(a, c)); n != 1 {
				t.Errorf("pair with the group's other member not re-queued after undo")
			}
			if n := queuedPairCount(t, database, min(a, b), max(a, b)); n != 1 {
				t.Errorf("decision pair not re-queued after undo")
			}
		})
	}
}

func TestUndoLastSessionDecision_PutsTheOriginalOfTheGroupBack(t *testing.T) {
	database, svc := setupTestDB(t)
	b := insertImage(t, database, "undo_orig_b", 500)
	c := insertImage(t, database, "undo_orig_c", 501)
	a := insertImage(t, database, "undo_orig_a", 600)
	if err := svc.AddDuplicateOf(b, c); err != nil {
		t.Fatalf("AddDuplicateOf(b, c): %v", err)
	}
	insertQueuePairRow(t, database, a, b)

	if err := svc.SessionDecide("duplicate", a, b); err != nil {
		t.Fatalf("SessionDecide: %v", err)
	}
	if _, original := dupGroupOf(t, database, a); original.Int64 != a {
		t.Fatalf("group original after the decision = %d, want a", original.Int64)
	}

	if _, _, ok, err := svc.UndoLastSessionDecision(); err != nil || !ok {
		t.Fatalf("UndoLastSessionDecision: ok=%v err=%v", ok, err)
	}
	if _, original := dupGroupOf(t, database, b); original.Int64 != b {
		t.Errorf("group original after undo = %d, want %d", original.Int64, b)
	}
	if g, _ := dupGroupOf(t, database, a); g.Valid {
		t.Errorf("a still in a group after undo, want it out")
	}
}

func TestUndoLastSessionDecision_UnskipsThePair(t *testing.T) {
	database, svc := setupTestDB(t)
	a := insertImage(t, database, "undo_skip_a", 700)
	b := insertImage(t, database, "undo_skip_b", 701)
	insertQueuePairRow(t, database, a, b)

	if err := svc.SessionDecide("skip", a, b); err != nil {
		t.Fatalf("SessionDecide: %v", err)
	}
	var skipped sql.NullString
	if err := database.Read.QueryRow(
		`SELECT skipped_at FROM potential_relation_pairs WHERE a_image_id = ? AND b_image_id = ?`, a, b,
	).Scan(&skipped); err != nil {
		t.Fatalf("read skipped_at: %v", err)
	}
	if !skipped.Valid {
		t.Fatal("skip did not mark the pair")
	}

	if _, _, ok, err := svc.UndoLastSessionDecision(); err != nil || !ok {
		t.Fatalf("UndoLastSessionDecision: ok=%v err=%v", ok, err)
	}
	if err := database.Read.QueryRow(
		`SELECT skipped_at FROM potential_relation_pairs WHERE a_image_id = ? AND b_image_id = ?`, a, b,
	).Scan(&skipped); err != nil {
		t.Fatalf("read skipped_at: %v", err)
	}
	if skipped.Valid {
		t.Errorf("pair still skipped after undo")
	}
}

func TestUndoLastSessionDecision_RequeuedPairIsHiddenAsItsCollectionsSayNow(t *testing.T) {
	database, svc := setupTestDB(t)
	p := insertImage(t, database, "undo_hidden_p", 1200)
	a := insertImage(t, database, "undo_hidden_a", 1201)
	q := insertImage(t, database, "undo_hidden_q", 1300)
	b := insertImage(t, database, "undo_hidden_b", 1301)
	if err := svc.AddDuplicateOf(p, a); err != nil {
		t.Fatalf("AddDuplicateOf(p, a): %v", err)
	}
	if err := svc.AddDuplicateOf(q, b); err != nil {
		t.Fatalf("AddDuplicateOf(q, b): %v", err)
	}
	addToCollection(t, database, "doujin", p, q)
	insertQueuePairRow(t, database, p, q)
	insertQueuePairRow(t, database, a, b)
	if hiddenOf(t, database, p, q) != 1 {
		t.Fatal("setup: the pair sharing a collection is not hidden")
	}

	if err := svc.SessionDecide("duplicate", a, b); err != nil {
		t.Fatalf("SessionDecide: %v", err)
	}
	mustExec(t, database.Write, `DELETE FROM image_collections WHERE image_id = ?`, q)

	if _, _, ok, err := svc.UndoLastSessionDecision(); err != nil || !ok {
		t.Fatalf("UndoLastSessionDecision: ok=%v err=%v", ok, err)
	}
	if hiddenOf(t, database, p, q) != 0 {
		t.Errorf("re-queued pair is hidden though its images no longer share a collection")
	}
}

func TestUndoLastSessionDecision_RestoresThePairsAnEdgePruned(t *testing.T) {
	database, svc := setupTestDB(t)
	parent := insertImage(t, database, "undo_edge_parent", 800)
	child := insertImage(t, database, "undo_edge_child", 801)
	insertQueuePairRow(t, database, parent, child)

	if err := svc.SessionDecide("version", parent, child); err != nil {
		t.Fatalf("SessionDecide: %v", err)
	}
	if n := countRows(t, database, "version_edges"); n != 1 {
		t.Fatalf("version edges = %d, want 1", n)
	}
	if n := queuedPairCount(t, database, parent, child); n != 0 {
		t.Fatalf("pruned pair still queued, want gone")
	}

	if _, _, ok, err := svc.UndoLastSessionDecision(); err != nil || !ok {
		t.Fatalf("UndoLastSessionDecision: ok=%v err=%v", ok, err)
	}
	if n := countRows(t, database, "version_edges"); n != 0 {
		t.Errorf("version edges after undo = %d, want 0", n)
	}
	if n := queuedPairCount(t, database, parent, child); n != 1 {
		t.Errorf("pruned pair not re-queued after undo")
	}
}

func TestUndoLastSessionDecision_UndoesNotRelated(t *testing.T) {
	database, svc := setupTestDB(t)
	a := insertImage(t, database, "undo_nr_a", 900)
	b := insertImage(t, database, "undo_nr_b", 901)
	insertQueuePairRow(t, database, a, b)

	if err := svc.SessionDecide("not_related", a, b); err != nil {
		t.Fatalf("SessionDecide: %v", err)
	}
	if n := countRows(t, database, "not_related_pairs"); n != 1 {
		t.Fatalf("not_related rows = %d, want 1", n)
	}

	if _, _, ok, err := svc.UndoLastSessionDecision(); err != nil || !ok {
		t.Fatalf("UndoLastSessionDecision: ok=%v err=%v", ok, err)
	}
	if n := countRows(t, database, "not_related_pairs"); n != 0 {
		t.Errorf("not_related rows after undo = %d, want 0", n)
	}
	if n := queuedPairCount(t, database, a, b); n != 1 {
		t.Errorf("pair not re-queued after undo")
	}
}

func TestUndoLastSessionDecision_IsForgottenOnAnotherRelationChange(t *testing.T) {
	database, svc := setupTestDB(t)
	a := insertImage(t, database, "undo_forget_a", 1000)
	b := insertImage(t, database, "undo_forget_b", 1001)
	insertQueuePairRow(t, database, a, b)

	if err := svc.SessionDecide("skip", a, b); err != nil {
		t.Fatalf("SessionDecide: %v", err)
	}
	if err := svc.AddAlternate(a, b); err != nil {
		t.Fatalf("AddAlternate: %v", err)
	}
	if _, _, ok, _ := svc.UndoLastSessionDecision(); ok {
		t.Error("undo still offered after another relation change")
	}
}

func TestUndoLastSessionDecision_IsForgottenWhenAnImageIsDeleted(t *testing.T) {
	database, svc := setupTestDB(t)
	a := insertImage(t, database, "undo_delete_a", 1100)
	b := insertImage(t, database, "undo_delete_b", 1101)
	insertQueuePairRow(t, database, a, b)

	if err := svc.SessionDecide("skip", a, b); err != nil {
		t.Fatalf("SessionDecide: %v", err)
	}
	onImagesDelete(t, database, svc, []int64{b})
	if _, _, ok, _ := svc.UndoLastSessionDecision(); ok {
		t.Error("undo still offered after an image delete")
	}
}
