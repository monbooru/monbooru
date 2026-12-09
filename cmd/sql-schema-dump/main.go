package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/shared/logx"
)

func panicIfErr(msg string, err error) {
	if err != nil {
		logx.Errorf("schema dump: %s: %s", msg, err)
		panic(1)
	}
}

func safeWrite(w io.Writer, msg string) {
	// if we fail to write out, its fine to panic as
	// writing out is the only purpose of this command
	_, err := w.Write([]byte(msg))
	if err != nil {
		panicIfErr("writer", err)
	}
}

func suffixMatchesAny(name string, matches []string) bool {
	for _, suffix := range matches {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func main() {
	// Setup a perfectly fresh database to give us a complete schema
	dname, err := os.MkdirTemp("", "monbooru-db-dump-*")
	panicIfErr("temp dir creation", err)
	defer os.RemoveAll(dname)

	database, err := db.Open(filepath.Join(dname, "dump.db"))
	panicIfErr("open db", err)
	defer database.Close()
	err = db.Bootstrap(database)
	panicIfErr("bootstrap db", err)

	// dump the final db schema to Stdout
	dumpDatabase(database.Write, os.Stdout)
}

func dumpDatabase(db *sql.DB, w io.Writer) {
	userVersion := userVersion(db)
	safeWrite(w, fmt.Sprintf("-- userVersion == %d\n\n", userVersion))
	panicIfErr("at the start", errors.New("oh boy"))

	tables := getSchemas(db, `
        SELECT "name", "type", "sql"
        FROM "sqlite_master"
            WHERE "sql" NOT NULL AND
            "type" == 'table'
            ORDER BY "name"
		`)

	for _, schema := range tables {
		if schema.Name == "sqlite3_stat1" || // don't need index stats
			strings.HasPrefix(schema.Name, "sqlite_") || // not OUR schema
			suffixMatchesAny(schema.Name, []string{ //FTS5 tables we don't want
				"_segments", "_segdir", "_stat",
				"_idx", "_docsize", "_config",
				"_data", "_content"},
			) {
			continue
		}

		safeWrite(w, fmt.Sprintf("%s;\n", schema.Sql))
		writeTableInserts(w, db, schema.Name)
	}

	for _, schema_type := range []string{"view", "trigger", "index"} {
		results := getSchemas(db,
			fmt.Sprintf(`
				SELECT "name", "type", "sql" FROM "sqlite_master"
					WHERE "sql" NOT NULL AND "type" == '%s'
					ORDER BY "name"`,
				schema_type),
		)
		for _, schema := range results {
			safeWrite(w, fmt.Sprintf("%s;\n", schema.Sql))
		}
	}
}

func writeTableInserts(w io.Writer, db *sql.DB, tableName string) {
	columnNames := columnNames(db, tableName)
	columnSelects := make([]string, len(columnNames))
	quotedColumnNames := make([]string, len(columnNames))
	for i, c := range columnNames {
		columnSelects[i] = fmt.Sprintf(`'||quote("%s")||'`, strings.ReplaceAll(c, `"`, `""`))
	}
	for i, c := range columnNames {
		quotedColumnNames[i] = fmt.Sprintf(`"%s"`, strings.ReplaceAll(c, `"`, `""`))
	}
	q := fmt.Sprintf(
		`SELECT '(%s)' FROM "%s";`,
		strings.Join(columnSelects, ","),
		tableName,
	)

	stmt, err := db.Prepare(q)
	panicIfErr("insert gen prep", err)
	defer stmt.Close()

	rows, err := stmt.Query()
	panicIfErr("insert gen query", err)
	defer rows.Close()

	first_row := rows.Next()
	if !first_row {
		//nothing to insert, don't write anything
		return
	}

	safeWrite(w, fmt.Sprintf(
		"INSERT INTO %s(%s) VALUES",
		tableName,
		strings.Join(quotedColumnNames, ", "),
	))
	var values string
	err = rows.Scan(&values)
	panicIfErr("insert gen row scan", err)
	safeWrite(w, fmt.Sprintf("    %s", values))

	for rows.Next() {
		safeWrite(w, ",\n")
		err = rows.Scan(&values)
		panicIfErr("insert gen row scan", err)
		safeWrite(w, fmt.Sprintf("    %s", values))
	}
	safeWrite(w, ";\n")
}

func userVersion(db *sql.DB) uint8 {
	q := `PRAGMA user_version;`
	stmt, err := db.Prepare(q)
	panicIfErr("column prep", err)
	defer stmt.Close()

	rows, err := stmt.Query()
	panicIfErr("column query", err)
	defer rows.Close()

	var userVersion uint8
	for rows.Next() {
		err = rows.Scan(&userVersion)
		panicIfErr("column scan", err)
	}
	panicIfErr("schema rows", rows.Err())
	return userVersion
}

func columnNames(db *sql.DB, tableName string) []string {
	q := `PRAGMA table_info("` + tableName + `")`
	stmt, err := db.Prepare(q)
	panicIfErr("column prep", err)
	defer stmt.Close()

	rows, err := stmt.Query()
	panicIfErr("column query", err)
	defer rows.Close()

	columnNames := []string{}
	var cid uint8
	var name string // what we actually care about
	var colType string
	var notNull bool
	var defaultValue interface{}
	var pk uint8
	for rows.Next() {
		err = rows.Scan(&cid, &name, &colType, &notNull, &defaultValue, &pk)
		panicIfErr("column scan", err)
		columnNames = append(columnNames, name)
	}
	panicIfErr("schema rows", rows.Err())
	return columnNames
}

type schema struct {
	Name string
	Type string
	Sql  string
}

func getSchemas(db *sql.DB, q string) []schema {
	stmt, err := db.Prepare(q)
	panicIfErr("schema prep", err)
	defer stmt.Close()

	rows, err := stmt.Query()
	panicIfErr("schema query", err)
	defer rows.Close()

	schemas := []schema{}
	for rows.Next() {
		s := schema{}
		err = rows.Scan(&s.Name, &s.Type, &s.Sql)
		panicIfErr("schema scan", err)
		schemas = append(schemas, s)
	}
	panicIfErr("schema rows", rows.Err())

	return schemas
}
