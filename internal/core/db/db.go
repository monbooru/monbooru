// Package db opens a gallery's SQLite pools and owns its schema.
package db

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// RandomSortKey is random_key() in Go: a SplitMix64 mix of (id, seed).
func RandomSortKey(id, seed int64) uint64 {
	x := uint64(id)*0x9E3779B97F4A7C15 ^ uint64(seed)*0xBF58476D1CE4E5B9
	x ^= x >> 30
	x *= 0xBF58476D1CE4E5B9
	x ^= x >> 27
	x *= 0x94D049BB133111EB
	x ^= x >> 31
	return x & 0x7FFFFFFFFFFFFFFF
}

const Driver = "sqlite3_library"

// RegisterDriver registers Driver with the library's SQL functions, once.
// Open runs it; a connection opened on Driver itself needs it first.
var RegisterDriver = sync.OnceFunc(registerDriver)

//go:embed schema.sql
var schemaSQL string

// NormalizeWindowsFolderPathSQL skips any row whose canonical_path has a
// "/": on POSIX a backslash in a name is literal.
const NormalizeWindowsFolderPathSQL = `UPDATE images SET folder_path = ltrim(replace(folder_path, '\', '/'), '/')
	WHERE instr(folder_path, '\') > 0
	  AND instr(canonical_path, '\') > 0
	  AND instr(canonical_path, '/') = 0`

// Bump bootstrapSchemaVersion for a new one-shot or an index the planner
// needs stats for: ANALYZE runs once per bump.
const bootstrapSchemaVersion = 18

// A library below MinUpgradeUserVersion was last opened outside the
// two-minor upgrade window; UpgradeVia is a release that still upgrades
// it. Raising the floor is what lets a one-shot under it be deleted.
const (
	MinUpgradeUserVersion = 13
	UpgradeVia            = "v1.22.1"
)

var ErrLibraryTooOld = errors.New("library too old to upgrade directly")

// WAL serialises writers, so Write holds one connection and Read a pool.
type DB struct {
	Read  *sql.DB
	Write *Writer
	// Ext is the app's own value for this library, set by its steps.
	Ext any
	// Created is set by Bootstrap on a library it made from nothing.
	Created bool
	// Two passes each holding part of one pool would wait on each other
	// forever.
	eachConn sync.Mutex
}

// Only these are URI syntax in a path; a URL encoding breaks relative and drive-letter paths.
var uriPathEscaper = strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23")

func Open(path string) (*DB, error) {
	RegisterDriver()
	dsn := "file:" + uriPathEscaper.Replace(path) +
		"?_busy_timeout=5000" +
		"&_foreign_keys=on" +
		"&_journal_mode=wal" +
		"&_synchronous=normal" +
		"&_cache_size=-1024"

	rd, err := sql.Open(Driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("opening read pool: %w", err)
	}
	rd.SetMaxOpenConns(8)
	rd.SetMaxIdleConns(8)
	rd.SetConnMaxIdleTime(time.Minute)

	// Immediate: a transaction that reads before it writes gets SQLITE_BUSY at
	// once, busy_timeout or not, when another connection holds the write
	// lock, and the readers' ANALYZE takes it.
	wr, err := sql.Open(Driver, dsn+"&_txlock=immediate")
	if err != nil {
		_ = rd.Close()
		return nil, fmt.Errorf("opening write pool: %w", err)
	}
	wr.SetMaxOpenConns(1)
	wr.SetMaxIdleConns(1)
	wr.SetConnMaxIdleTime(time.Minute)

	db := &DB{Read: rd, Write: &Writer{DB: wr}}

	if err := rd.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("pinging read pool: %w", err)
	}
	if err := wr.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("pinging write pool: %w", err)
	}
	if err := checkCompileOptions(rd); err != nil {
		_ = db.Close()
		return nil, err
	}

	return db, nil
}

func checkCompileOptions(rd *sql.DB) error {
	var ok bool
	if err := rd.QueryRow(`SELECT sqlite_compileoption_used('ENABLE_FTS5') AND sqlite_compileoption_used('ENABLE_STAT4')`).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("this build's SQLite lacks FTS5 or STAT4: build with -tags sqlite_fts5,sqlite_stat4")
	}
	return nil
}

// Each connection has its own page cache, so ShrinkMemory holds them all
// at once to reach every one.
func (db *DB) ShrinkMemory(ctx context.Context) error {
	if err := db.execEachConn(ctx, db.Read, `PRAGMA shrink_memory`); err != nil {
		return err
	}
	return db.execEachConn(ctx, db.Write.DB, `PRAGMA shrink_memory`)
}

// FreeOSMemory gives the system what Go has freed, then what SQLite has: the
// C allocator keeps that until asked.
func FreeOSMemory() {
	debug.FreeOSMemory()
	trimMalloc()
}

// Optimize refreshes the planner statistics a library outgrows. A
// connection reads them only when it opens, so every pooled reader is
// made to reload them; 0x10002 also covers tables the writer never read.
func (db *DB) Optimize(ctx context.Context) error {
	if _, err := db.Write.ExecContext(ctx, `PRAGMA optimize=0x10002`); err != nil {
		return err
	}
	return db.execEachConn(ctx, db.Read, `ANALYZE sqlite_schema`)
}

// ErrPoolBusy is a pass skipped because a long read kept a connection past
// eachConnWait: holding the rest meanwhile would stall every other read.
var ErrPoolBusy = errors.New("database busy; pass skipped")

const eachConnWait = 2 * time.Second

func (db *DB) execEachConn(ctx context.Context, pool *sql.DB, stmt string) error {
	db.eachConn.Lock()
	defer db.eachConn.Unlock()
	n := pool.Stats().MaxOpenConnections
	if n <= 0 {
		n = 1
	}
	conns := make([]*sql.Conn, 0, n)
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	acquire, cancel := context.WithTimeout(ctx, eachConnWait)
	defer cancel()
	for i := 0; i < n; i++ {
		c, err := pool.Conn(acquire)
		if err != nil {
			if ctx.Err() == nil && acquire.Err() != nil {
				return ErrPoolBusy
			}
			return err
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		if _, err := c.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

var ErrCheckpoint = errors.New("wal checkpoint")

// Vacuum's failed checkpoint wraps ErrCheckpoint: the vacuum itself is
// done. In WAL mode VACUUM writes into the -wal file; only a truncating
// checkpoint gives the space back.
func (db *DB) Vacuum(ctx context.Context) error {
	if err := db.vacuumOnDisk(ctx); err != nil {
		return err
	}
	if _, err := db.Write.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("%w: %v", ErrCheckpoint, err)
	}
	return nil
}

// VACUUM builds its copy where temp_store says: in memory that is the size of
// the library. The system's temp folder may be small or a RAM disk, so the
// copy goes next to the library.
func (db *DB) vacuumOnDisk(ctx context.Context) error {
	conn, err := db.Write.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var path string
	if err := conn.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		return err
	}
	setTempDir(filepath.Dir(path))
	defer setTempDir("")
	if _, err := conn.ExecContext(ctx, `PRAGMA temp_store = file`); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `VACUUM`)
	_, reset := conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA temp_store = memory`)
	return cmp.Or(err, reset)
}

func (db *DB) Close() error {
	return cmp.Or(db.Read.Close(), db.Write.Close())
}

// CategoryOrder is the ORDER BY of the default category order: the app's
// names first, then the others by name, then general.
func CategoryOrder() string {
	var b strings.Builder
	b.WriteString("CASE name")
	for i, name := range theApp().CategoryOrder {
		fmt.Fprintf(&b, " WHEN '%s' THEN %d", name, i)
	}
	fmt.Fprintf(&b, " WHEN 'general' THEN %d ELSE %d END, name", len(theApp().CategoryOrder)+1, len(theApp().CategoryOrder))
	return b.String()
}

func ResetCategoryPositions() string {
	return `UPDATE tag_categories SET position = r.pos
	FROM (SELECT id, ROW_NUMBER() OVER (ORDER BY ` + CategoryOrder() + `) - 1 AS pos FROM tag_categories) r
	WHERE r.id = tag_categories.id`
}
