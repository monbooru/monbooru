package galleryio

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
)

var exportedTables = []struct {
	table   string
	row     any
	exclude []string
}{

	{"images", nil, []string{"series", "series_order", "tag_count", "rating_rank"}},
	{"image_sources", imageSourceRow{}, nil},

	{"image_annotations", imageAnnotationRow{}, []string{"id"}},
	{"sd_metadata", sdMetadataRow{}, nil},

	{"comfyui_metadata", comfyMetadataRow{}, []string{"terms_version"}},
	{"manga_metadata", mangaMetadataRow{}, nil},
	{"image_lookups", imageLookupRow{}, nil},
}

func TestExportCarriesEverySchemaColumn(t *testing.T) {
	g := newGallery(t, t.TempDir(), "cover")

	for _, tc := range exportedTables {
		carried, by := map[string]bool(nil), "the exported images"
		if tc.row == nil {
			carried = exportedImageKeys(t, g)
		} else {
			carried, by = jsonKeys(tc.row), fmt.Sprintf("%T", tc.row)
		}
		for _, col := range tableColumns(t, g, tc.table) {
			if carried[col] || slices.Contains(tc.exclude, col) {
				continue
			}
			t.Errorf("%s.%s is neither carried by %s nor excluded", tc.table, col, by)
		}
	}
}

func exportedImageKeys(t *testing.T, g files.Handle) map[string]bool {
	t.Helper()
	img := seedRichImage(t, g)
	if _, err := g.DB.Write.Exec(`UPDATE images SET md5 = 'm', series = 's', original_source = 'o' WHERE id = ?`, img.ID); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Images []map[string]json.RawMessage `json:"images"`
	}
	if err := json.Unmarshal(mustExportJSON(t, g).Bytes(), &doc); err != nil || len(doc.Images) != 1 {
		t.Fatalf("export: %d images, %v", len(doc.Images), err)
	}
	out := map[string]bool{}
	for k := range doc.Images[0] {
		out[k] = true
	}
	return out
}

func jsonKeys(row any) map[string]bool {
	out := map[string]bool{}
	rt := reflect.TypeOf(row)
	for i := 0; i < rt.NumField(); i++ {
		name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			out[name] = true
		}
	}
	return out
}

func tableColumns(t *testing.T, g files.Handle, table string) []string {
	t.Helper()
	out, err := db.QueryStrings(g.DB.Read, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatalf("pragma_table_info(%s): %v", table, err)
	}
	if len(out) == 0 {
		t.Fatalf("%s has no columns - is it still in schema.sql?", table)
	}
	return out
}
