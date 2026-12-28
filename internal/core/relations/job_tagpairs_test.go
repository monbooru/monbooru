package relations

import (
	"context"
	"math"
	"path/filepath"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
)

func TestTagPairDistance_BandedAbovePhash(t *testing.T) {
	if got := TagPairDistance(1); got != tagPairDistanceBase {
		t.Fatalf("perfect score maps to %d, want %d", got, tagPairDistanceBase)
	}
	if got := TagPairDistance(0.85); got <= tagPairDistanceBase {
		t.Fatalf("0.85 maps to %d, want above the band floor", got)
	}
	if TagPairDistance(1) <= 12 {
		t.Fatal("tag band overlaps the detector's distance range")
	}
	if got := TagPairDistance(2); got != tagPairDistanceBase {
		t.Fatalf("out-of-range score maps to %d, want the band floor", got)
	}
}

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := db.Bootstrap(database); err != nil {
		t.Fatal(err)
	}
	return database
}

func insertTextRow(t *testing.T, database *db.DB, sha string, fileSize int64) int64 {
	t.Helper()
	var id int64
	if err := database.Write.QueryRow(`INSERT INTO images (sha256, canonical_path, file_type, file_size) VALUES (?, ?, 'txt', ?) RETURNING id`,
		sha, "/texts/"+sha+".txt", fileSize).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func queueRow(t *testing.T, database *db.DB, a, b int64) (source string, score *float64, distance int, found bool) {
	t.Helper()
	lo, hi := CanonicalPair(a, b)
	err := database.Read.QueryRow(
		`SELECT source, score, distance FROM potential_relation_pairs WHERE a_image_id = ? AND b_image_id = ?`,
		lo, hi,
	).Scan(&source, &score, &distance)
	if err != nil {
		return "", nil, 0, false
	}
	return source, score, distance, true
}

func TestQueueTagPair_KeepsTheStrongerDirection(t *testing.T) {
	database := openTestDB(t)
	a := insertTextRow(t, database, "qtp_a", 100)
	b := insertTextRow(t, database, "qtp_b", 110)

	queue := func(seed, other int64, score float64) bool {
		t.Helper()
		p, ok, err := admitTagPair(context.Background(), database, seed, tagPairCandidate{imageID: other, score: score})
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			t.Fatal("the pair was refused admission")
		}
		tx, err := database.Write.Begin()
		if err != nil {
			t.Fatal(err)
		}
		landed, err := storeTagPairTx(tx, p)
		if err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return landed
	}

	if !queue(a, b, 0.86) {
		t.Fatal("the first direction should have filed a new row")
	}
	if queue(b, a, 0.94) {
		t.Error("the second direction must not count as a new row")
	}

	_, score, distance, found := queueRow(t, database, a, b)
	if !found {
		t.Fatal("the pair left the queue")
	}
	if score == nil || math.Abs(*score-0.94) > 1e-9 {
		t.Errorf("stored score = %v, want the stronger 0.94", score)
	}
	if want := TagPairDistance(0.94); distance != want {
		t.Errorf("distance = %d, want %d (derived from the stored score)", distance, want)
	}

	queue(a, b, 0.87)
	if _, score, _, _ = queueRow(t, database, a, b); score == nil || math.Abs(*score-0.94) > 1e-9 {
		t.Errorf("stored score = %v after a weaker pass, want 0.94 kept", score)
	}
}
