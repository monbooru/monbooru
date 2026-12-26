package galleryio

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
)

func TestExportCarriesEverySchemaColumn(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "cover.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := db.Bootstrap(database); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range ExportTables {
		if tbl.key() == "images" {
			continue
		}
		var carried []string
		for c := range strings.SplitSeq(tbl.columns(), ",") {
			carried = append(carried, strings.TrimSpace(c))
		}
		cols, err := db.QueryStrings(database.Read, `SELECT name FROM pragma_table_info(?)`, tbl.key())
		if err != nil || len(cols) == 0 {
			t.Fatalf("pragma_table_info(%s) = %v, %v", tbl.key(), cols, err)
		}
		for _, col := range cols {
			if !slices.Contains(carried, col) {
				t.Errorf("%s.%s is not carried by its section", tbl.key(), col)
			}
		}
	}
}
