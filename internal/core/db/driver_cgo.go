//go:build cgo

package db

/*
#include <stdint.h>
#include <stdlib.h>
#ifdef __GLIBC__
#include <malloc.h>
#endif

typedef struct sqlite3 sqlite3;
typedef struct sqlite3_context sqlite3_context;
typedef struct sqlite3_value sqlite3_value;
typedef struct sqlite3_mutex sqlite3_mutex;

#define SQLITE_INTEGER 1
#define SQLITE_TEXT 3
#define SQLITE_UTF8 1
#define SQLITE_DETERMINISTIC 0x800
#define SQLITE_TRANSIENT ((void (*)(void *))-1)
#define SQLITE_MUTEX_STATIC_TEMPDIR 11

extern char *sqlite3_temp_directory;
char *sqlite3_mprintf(const char *, ...);
void sqlite3_free(void *);
sqlite3_mutex *sqlite3_mutex_alloc(int);
void sqlite3_mutex_enter(sqlite3_mutex *);
void sqlite3_mutex_leave(sqlite3_mutex *);
int sqlite3_auto_extension(void (*)(void));
int sqlite3_create_function(sqlite3 *, const char *, int, int, void *,
	void (*)(sqlite3_context *, int, sqlite3_value **),
	void (*)(sqlite3_context *, int, sqlite3_value **),
	void (*)(sqlite3_context *));
int sqlite3_value_type(sqlite3_value *);
int sqlite3_value_bytes(sqlite3_value *);
const unsigned char *sqlite3_value_text(sqlite3_value *);
long long sqlite3_value_int64(sqlite3_value *);
void sqlite3_result_int64(sqlite3_context *, long long);
void sqlite3_result_text(sqlite3_context *, const char *, int, void (*)(void *));

// Both separators: a Windows library's canonical_path has backslashes.
// Indexes store the result, so changing it needs a REINDEX migration.
static void basename_sql(sqlite3_context *ctx, int n, sqlite3_value **v) {
	if (sqlite3_value_type(v[0]) != SQLITE_TEXT) return;
	const char *s = (const char *)sqlite3_value_text(v[0]);
	int len = sqlite3_value_bytes(v[0]);
	int i = len;
	while (i > 0 && s[i - 1] != '/' && s[i - 1] != '\\') i--;
	sqlite3_result_text(ctx, s + i, len - i, SQLITE_TRANSIENT);
}

static void hammingdist_sql(sqlite3_context *ctx, int n, sqlite3_value **v) {
	if (sqlite3_value_type(v[0]) != SQLITE_INTEGER || sqlite3_value_type(v[1]) != SQLITE_INTEGER) return;
	uint64_t x = (uint64_t)sqlite3_value_int64(v[0]) ^ (uint64_t)sqlite3_value_int64(v[1]);
	sqlite3_result_int64(ctx, __builtin_popcountll(x));
}

static void random_key_sql(sqlite3_context *ctx, int n, sqlite3_value **v) {
	if (sqlite3_value_type(v[0]) != SQLITE_INTEGER || sqlite3_value_type(v[1]) != SQLITE_INTEGER) return;
	uint64_t x = (uint64_t)sqlite3_value_int64(v[0]) * 0x9E3779B97F4A7C15ULL ^ (uint64_t)sqlite3_value_int64(v[1]) * 0xBF58476D1CE4E5B9ULL;
	x ^= x >> 30;
	x *= 0xBF58476D1CE4E5B9ULL;
	x ^= x >> 27;
	x *= 0x94D049BB133111EBULL;
	x ^= x >> 31;
	sqlite3_result_int64(ctx, (long long)(x & 0x7FFFFFFFFFFFFFFFULL));
}

static int library_functions(sqlite3 *db, const char **err, const void *api) {
	int flags = SQLITE_UTF8 | SQLITE_DETERMINISTIC;
	int rc = sqlite3_create_function(db, "basename", 1, flags, 0, basename_sql, 0, 0);
	if (!rc) rc = sqlite3_create_function(db, "hammingdist", 2, flags, 0, hammingdist_sql, 0, 0);
	if (!rc) rc = sqlite3_create_function(db, "random_key", 2, flags, 0, random_key_sql, 0, 0);
	return rc;
}

static int register_library_functions(void) {
	return sqlite3_auto_extension((void (*)(void))library_functions);
}

static void set_temp_dir(const char *dir) {
	sqlite3_mutex *m = sqlite3_mutex_alloc(SQLITE_MUTEX_STATIC_TEMPDIR);
	sqlite3_mutex_enter(m);
	sqlite3_free(sqlite3_temp_directory);
	sqlite3_temp_directory = dir ? sqlite3_mprintf("%s", dir) : 0;
	sqlite3_mutex_leave(m);
}

// glibc keeps what SQLite frees in an arena per thread, where
// debug.FreeOSMemory does not reach. It settles the number of arenas once a
// few threads run, so this comes before Go starts them.
#ifdef __GLIBC__
__attribute__((constructor)) static void limit_arenas(void) {
	mallopt(M_ARENA_MAX, 2);
}
#endif

static void trim_malloc(void) {
#ifdef __GLIBC__
	malloc_trim(0);
#endif
}
*/
import "C"

import (
	"database/sql"
	"errors"
	"fmt"
	"unsafe"

	sqlite3 "github.com/mattn/go-sqlite3"
)

func registerDriver() {
	if rc := C.register_library_functions(); rc != 0 {
		panic(fmt.Sprintf("registering the SQL functions: SQLite error %d", int(rc)))
	}
	sql.Register(Driver, &sqlite3.SQLiteDriver{
		ConnectHook: func(c *sqlite3.SQLiteConn) error {
			_, err := c.Exec(`PRAGMA temp_store = memory; PRAGMA mmap_size = 0`, nil)
			return err
		},
	})
}

func setTempDir(dir string) {
	if dir == "" {
		C.set_temp_dir(nil)
		return
	}
	c := C.CString(dir)
	defer C.free(unsafe.Pointer(c))
	C.set_temp_dir(c)
}

func trimMalloc() { C.trim_malloc() }

func IsFull(err error) bool {
	e, ok := errors.AsType[sqlite3.Error](err)
	return ok && e.Code == sqlite3.ErrFull
}
