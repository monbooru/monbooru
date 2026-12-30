//go:build cgo

package db

import (
	"context"
	"testing"

	"github.com/monbooru/moncore/desktop"
)

func TestVacuumCopiesOnDisk(t *testing.T) {
	const filler = 64 << 20
	d := openTestDB(t)
	mustBootstrap(t, d)
	mustExec(t, d.Write, `CREATE TABLE filler (b BLOB)`)
	mustExec(t, d.Write, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 64)
		INSERT INTO filler SELECT randomblob(1048576) FROM n`)
	desktop.ResetPeak("self")
	before := desktop.ProcStatus("self", "VmRSS")
	if err := d.Vacuum(context.Background()); err != nil {
		t.Fatal(err)
	}
	if peak := desktop.ProcStatus("self", "VmHWM"); peak > before+filler/2 {
		t.Errorf("a vacuum of 64 MiB went from %d to %d MiB of memory, want its copy on disk", before>>20, peak>>20)
	}
	var store int
	if err := d.Write.QueryRow(`PRAGMA temp_store`).Scan(&store); err != nil || store != 2 {
		t.Errorf("temp_store after a vacuum = %d, %v, want 2, memory", store, err)
	}
}
