package main

import (
	"bufio"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/wiring"
)

func main() {
	wiring.Monbooru()
	if err := run(os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "sql-schema-dump: %v\n", err)
		os.Exit(1)
	}
}

func run(w io.Writer) error {
	dir, err := os.MkdirTemp("", "monbooru-schema-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	fresh, err := db.Open(filepath.Join(dir, "fresh.db"))
	if err != nil {
		return err
	}
	defer fresh.Close()
	if err := db.Bootstrap(fresh); err != nil {
		return err
	}

	out := bufio.NewWriter(w)
	if err := dump(fresh.Read, out); err != nil {
		return err
	}
	return out.Flush()
}

func dump(q *sql.DB, w io.Writer) error {
	var marker int
	if err := q.QueryRow(`PRAGMA user_version`).Scan(&marker); err != nil {
		return err
	}
	fmt.Fprintf(w, "PRAGMA user_version = %d;\n", marker)

	tables, err := db.QueryStrings(q, `
		SELECT m.name
		  FROM sqlite_master m
		  JOIN pragma_table_list l ON l.schema = 'main' AND l.name = m.name
		 WHERE m.type = 'table' AND l.type IN ('table', 'virtual') AND m.name NOT LIKE 'sqlite_%'
		 ORDER BY m.name`)
	if err != nil {
		return err
	}
	for _, name := range tables {
		var ddl string
		if err := q.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&ddl); err != nil {
			return err
		}
		fmt.Fprintf(w, "%s;\n", ddl)
		if strings.HasPrefix(ddl, "CREATE VIRTUAL") {
			continue
		}
		if err := dumpRows(q, w, name); err != nil {
			return err
		}
	}

	rest, err := db.QueryStrings(q, `
		SELECT sql FROM sqlite_master
		 WHERE type IN ('view', 'trigger', 'index') AND sql IS NOT NULL
		 ORDER BY CASE type WHEN 'view' THEN 0 WHEN 'trigger' THEN 1 ELSE 2 END, name`)
	if err != nil {
		return err
	}
	for _, ddl := range rest {
		fmt.Fprintf(w, "%s;\n", ddl)
	}
	return nil
}

func dumpRows(q *sql.DB, w io.Writer, table string) error {
	columns, err := db.QueryStrings(q, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		return err
	}
	quoted := make([]string, len(columns))
	values := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = `"` + strings.ReplaceAll(c, `"`, `""`) + `"`
		values[i] = "quote(" + quoted[i] + ")"
	}
	rows, err := db.QueryStrings(q, fmt.Sprintf(`SELECT '(' || %s || ')' FROM "%s"`, strings.Join(values, " || ', ' || "), table))
	if err != nil || len(rows) == 0 {
		return err
	}
	fmt.Fprintf(w, "INSERT INTO %s (%s) VALUES\n    %s;\n", table, strings.Join(quoted, ", "), strings.Join(rows, ",\n    "))
	return nil
}
