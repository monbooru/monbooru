//go:build !cgo

package db

import (
	"database/sql"

	sqlite3 "github.com/mattn/go-sqlite3"
)

func registerDriver() {
	sql.Register(Driver, &sqlite3.SQLiteDriver{})
}

func setTempDir(string) {}

func trimMalloc() {}

func IsFull(error) bool { return false }
