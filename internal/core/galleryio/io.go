// Package galleryio exports, imports, merges and transfers whole
// galleries. A restore writes tables directly: the services would fire
// implication fan-outs and recounts the document already carries.
package galleryio

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/logx"
)

// SafeArchiveDest rejects an absolute entry or one that escapes root. It uses
// PathInside, not a ".." substring test, so "foo..bar.ext" stays legal.
func SafeArchiveDest(root, rel string) (string, error) {
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("absolute archive entry path")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	dst, err := filepath.Abs(filepath.Join(rootAbs, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	if !files.PathInside(rootAbs, dst) {
		return "", fmt.Errorf("archive entry escapes gallery root")
	}
	return dst, nil
}

// Bump ExportVersion when the document gains a field; LoadExportStream
// must still read every version down to ExportMinSupported.
const ExportVersion = 16

const ExportMinSupported = 1

// LightManifestVersion does not follow ExportVersion.
const LightManifestVersion = 1

// MaxImportBytes caps each document an archive carries;
// gallery.max_file_size_mb caps only the gallery files.
const MaxImportBytes = MaxDocumentBytes

func checkExportVersion(v int) error {
	if v < ExportMinSupported || v > ExportVersion {
		return fmt.Errorf("unsupported export version %d (supported: %d..%d)", v, ExportMinSupported, ExportVersion)
	}
	return nil
}

var errStopSections = errors.New("stop reading sections")

// each must consume the value dec is positioned at: SkipValue for a key
// it ignores.
func DecodeSections(r io.Reader, each func(key string, dec *json.Decoder) error) error {
	dec := json.NewDecoder(r)
	if err := expectDelim(dec, '{'); err != nil {
		return err
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("decode json: %w", err)
		}
		key, _ := tok.(string)
		if err := each(key, dec); err != nil {
			return err
		}
	}
	return expectDelim(dec, '}')
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("decode json: %w", err)
	}
	if tok != want {
		return fmt.Errorf("decode json: got %v, want %v", tok, want)
	}
	return nil
}

func decodeValue(dec *json.Decoder, v any) error {
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("decode json: %w", err)
	}
	return nil
}

func SkipValue(dec *json.Decoder) error {
	return decodeValue(dec, &json.RawMessage{})
}

// streamArray decodes one element at a time; null reads as empty.
func streamArray[T any](dec *json.Decoder, row func(T) error) error {
	return eachElement(dec, func() error {
		var r T
		if err := decodeValue(dec, &r); err != nil {
			return err
		}
		return row(r)
	})
}

// eachElement runs one for each element of the array dec is positioned
// at, which one decodes.
func eachElement(dec *json.Decoder, one func() error) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("decode json: %w", err)
	}
	if tok == nil {
		return nil
	}
	if tok != json.Delim('[') {
		return fmt.Errorf("decode json: got %v, want an array", tok)
	}
	for dec.More() {
		if err := one(); err != nil {
			return err
		}
	}
	return expectDelim(dec, ']')
}

type tagCategoryRow struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	IsBuiltin int    `json:"is_builtin"`
	Position  int    `json:"position"`
}

type tagRow struct {
	ID             int64          `json:"id"`
	Name           string         `json:"name"`
	CategoryID     int64          `json:"category_id"`
	UsageCount     int            `json:"usage_count"`
	IsAlias        int            `json:"is_alias"`
	CanonicalTagID sql.NullInt64  `json:"canonical_tag_id"`
	CreatedAt      string         `json:"created_at"`
	Origin         string         `json:"origin"`
	LastUsedAt     sql.NullString `json:"last_used_at"`
	Stale          int            `json:"stale,omitempty"`
	Rejected       int            `json:"rejected,omitempty"`
	RejectedDrops  int            `json:"rejected_drops,omitempty"`
	IsGlobal       int            `json:"is_global,omitempty"`
}

type imageRow struct {
	ID              int64           `json:"id"`
	SHA256          string          `json:"sha256"`
	MD5             string          `json:"md5,omitempty"`
	CanonicalPath   string          `json:"canonical_path"`
	FolderPath      string          `json:"folder_path"`
	FileType        string          `json:"file_type"`
	FileSize        int64           `json:"file_size"`
	IsMissing       int             `json:"is_missing"`
	IsFavorited     int             `json:"is_favorited"`
	IsInbox         int             `json:"is_inbox"`
	Origin          string          `json:"origin"`
	PageCount       sql.NullInt64   `json:"page_count,omitempty"`
	DurationSeconds sql.NullFloat64 `json:"duration_seconds,omitempty"`
	Series          string          `json:"collection,omitempty"`
	SeriesOrder     sql.NullInt64   `json:"collection_order,omitempty"`
	Note            string          `json:"note,omitempty"`
	LastReadPage    sql.NullInt64   `json:"last_read_page,omitempty"`
	UploadBatch     sql.NullInt64   `json:"upload_batch,omitempty"`
	IngestedAt      string          `json:"ingested_at"`
}

const imageCols = `id, sha256, md5, canonical_path, folder_path, file_type,
	file_size, is_missing, is_favorited, is_inbox, origin, page_count, duration_seconds, series, series_order, note,
	last_read_page, upload_batch, ingested_at`

// ImageColumns are a medium's own columns of the images section, which
// follow the core's. Row is a struct with one field per column, in Cols'
// order, each keyed by its json tag. In the document a field follows the
// core key its after tag names, or the field before it; untagged fields
// before any tagged one follow the core's keys.
type ImageColumns struct {
	Cols string
	Row  any
}

// imageTable is the images section: the core's columns of imageRow and
// the medium's, keyed in the order the medium's after tags give.
type imageTable struct {
	cols  string
	row   reflect.Type
	order []int
}

func newImageTable(c ImageColumns) imageTable {
	core := reflect.TypeFor[imageRow]()
	var own []reflect.StructField
	if c.Row != nil {
		for f := range reflect.TypeOf(c.Row).Fields() {
			own = append(own, f)
		}
	}
	ownCols := splitCols(c.Cols)
	if len(ownCols) != len(own) {
		panic(fmt.Sprintf("galleryio: the medium's image columns %q do not match its row's %d fields", c.Cols, len(own)))
	}
	placed := map[string][]int{}
	anchor := ""
	for i, f := range own {
		if a, ok := f.Tag.Lookup("after"); ok {
			anchor = a
		}
		placed[anchor] = append(placed[anchor], i)
	}
	var fields []reflect.StructField
	order := make([]int, core.NumField()+len(own))
	keys := map[string]bool{}
	add := func(f reflect.StructField, sqlAt int) {
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if keys[key] {
			panic("galleryio: the images section has two " + key + " keys")
		}
		keys[key] = true
		order[sqlAt] = len(fields)
		fields = append(fields, f)
	}
	addOwn := func(after string) {
		for _, i := range placed[after] {
			add(own[i], core.NumField()+i)
		}
		delete(placed, after)
	}
	for i := range core.NumField() {
		f := core.Field(i)
		add(f, i)
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		addOwn(key)
	}
	addOwn("")
	for after := range placed {
		panic("galleryio: the medium's image columns follow " + after + ", which is no core key")
	}
	cols := imageCols
	if len(ownCols) > 0 {
		cols += ", " + strings.Join(ownCols, ", ")
	}
	return imageTable{cols: cols, row: reflect.StructOf(fields), order: order}
}

func splitCols(cols string) []string {
	var out []string
	for c := range strings.SplitSeq(cols, ",") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func (t imageTable) key() string { return "images" }

func (t imageTable) columns() string { return t.cols }

// fields are the row's fields in cols' order.
func (t imageTable) fields(v reflect.Value) []any {
	out := make([]any, len(t.order))
	for i, f := range t.order {
		out[i] = v.Field(f).Addr().Interface()
	}
	return out
}

func (t imageTable) export(j *jsonWriter, tx *sql.Tx, sc exportScope) {
	streamRows(j, "images", tx, `SELECT `+t.cols+` FROM images`+sc.where("id")+` ORDER BY id`, func(rows *sql.Rows) (any, error) {
		v := reflect.New(t.row)
		return v.Interface(), rows.Scan(t.fields(v.Elem())...)
	}, sc.args()...)
}

func (t imageTable) load(tx *sql.Tx, dec *json.Decoder) error {
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(t.order)), ", ")
	stmt, err := tx.Prepare(`INSERT INTO images (` + t.cols + `) VALUES (` + marks + `)`)
	if err != nil {
		return fmt.Errorf("prepare image: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	return eachElement(dec, func() error {
		v := reflect.New(t.row)
		if err := decodeValue(dec, v.Interface()); err != nil {
			return err
		}
		return insertRow(stmt, "image", t.fields(v.Elem()))
	})
}

type findRelationsRow struct {
	Name string `json:"name"`
}

type imagePluginDataRow struct {
	ImageID int64           `json:"image_id"`
	Plugin  string          `json:"plugin"`
	Key     string          `json:"key"`
	Num     sql.NullFloat64 `json:"num"`
	Text    sql.NullString  `json:"text"`
}

type imageCollectionRow struct {
	ImageID  int64         `json:"image_id"`
	Name     string        `json:"name"`
	Position sql.NullInt64 `json:"position"`
}

type imagePathRow struct {
	ID          int64  `json:"id"`
	ImageID     int64  `json:"image_id"`
	Path        string `json:"path"`
	IsCanonical int    `json:"is_canonical"`
	MtimeUnix   int64  `json:"mtime_unix,omitempty"`
	MtimeNsec   int64  `json:"mtime_nsec,omitempty"`
}

type imageTagRow struct {
	ImageID    int64           `json:"image_id"`
	TagID      int64           `json:"tag_id"`
	IsAuto     int             `json:"is_auto"`
	IsImplied  int             `json:"is_implied,omitempty"`
	Confidence sql.NullFloat64 `json:"confidence"`
	TaggerName sql.NullString  `json:"tagger_name"`
	CreatedAt  string          `json:"created_at"`
	Stale      int             `json:"stale,omitempty"`
}

// imageTagSourceRow travels on its own: image_tags.tagger_name keeps only
// the first source, so the ledger can't be rebuilt from it.
type imageTagSourceRow struct {
	ImageID   int64  `json:"image_id"`
	TagID     int64  `json:"tag_id"`
	Source    string `json:"source"`
	CreatedAt string `json:"created_at"`
}

type tagImplicationRow struct {
	ParentTagID  int64  `json:"parent_tag_id"`
	ImpliedTagID int64  `json:"implied_tag_id"`
	CreatedAt    string `json:"created_at"`
	Origin       string `json:"origin"`
	Stale        int    `json:"stale,omitempty"`
}

type tagDistinctPairRow struct {
	ATagID    int64  `json:"a_tag_id"`
	BTagID    int64  `json:"b_tag_id"`
	CreatedAt string `json:"created_at"`
}

type tagNoteRow struct {
	TagID int64  `json:"tag_id"`
	Body  string `json:"body"`
	Links string `json:"links"`
}

type savedSearchRow struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Query     string `json:"query"`
	Sort      string `json:"sort"`
	Order     string `json:"sort_order"`
	Seed      string `json:"seed"`
	CreatedAt string `json:"created_at"`
}

type dupGroupRow struct {
	ID              int64  `json:"id"`
	OriginalImageID int64  `json:"original_image_id"`
	CreatedAt       string `json:"created_at"`
}

type dupGroupMemberRow struct {
	ImageID   int64  `json:"image_id"`
	GroupID   int64  `json:"group_id"`
	CreatedAt string `json:"created_at"`
}

type altGroupRow struct {
	ID        int64  `json:"id"`
	CreatedAt string `json:"created_at"`
}

type altGroupMemberRow struct {
	ImageID   int64  `json:"image_id"`
	GroupID   int64  `json:"group_id"`
	CreatedAt string `json:"created_at"`
}

type versionEdgeRow struct {
	ChildImageID  int64  `json:"child_image_id"`
	ParentImageID int64  `json:"parent_image_id"`
	CreatedAt     string `json:"created_at"`
}

type derivativeEdgeRow struct {
	DerivativeImageID int64  `json:"derivative_image_id"`
	SourceImageID     int64  `json:"source_image_id"`
	CreatedAt         string `json:"created_at"`
}

type notRelatedPairRow struct {
	AImageID  int64  `json:"a_image_id"`
	BImageID  int64  `json:"b_image_id"`
	CreatedAt string `json:"created_at"`
}

// VACUUM INTO gives a consistent, WAL-folded snapshot of the live gallery,
// and it only reads, so the read pool runs it and writes carry on.
func ExportGalleryDB(cx files.Handle, w io.Writer) error {
	tmp, err := os.CreateTemp(filepath.Dir(cx.DBPath), "export-*.db")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := cx.DB.Read.Exec("VACUUM INTO ?", tmpPath); err != nil {
		return fmt.Errorf("vacuum into: %w", err)
	}
	if err := db.DropEventLog(tmpPath); err != nil {
		return fmt.Errorf("drop the event log: %w", err)
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		return fmt.Errorf("open snapshot: %w", err)
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(w, f)
	return err
}

// The ids ride as one json_each parameter, since a scope is a whole search
// and SQLite caps parameters at 32766. nil means the whole gallery.
type exportScope struct {
	ids  []int64
	json string
}

func newExportScope(ids []int64) exportScope {
	if ids == nil {
		return exportScope{}
	}
	b, _ := json.Marshal(ids)
	return exportScope{ids: ids, json: string(b)}
}

func (sc exportScope) where(col string) string {
	if sc.ids == nil {
		return ""
	}
	return " WHERE " + col + " IN (SELECT value FROM json_each(?))"
}

func (sc exportScope) args() []any {
	if sc.ids == nil {
		return nil
	}
	return []any{sc.json}
}

// nil ids exports the whole gallery. A scoped export still carries the
// whole tag catalog, which its images reference.
func ExportGalleryJSON(cx files.Handle, w io.Writer, ids []int64) error {
	// One snapshot: a row committed between two sections would dangle in the import.
	tx, err := cx.DB.Read.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	sc := newExportScope(ids)

	bw := newJSONWriter(w)
	bw.objStart()
	bw.field("version", ExportVersion)
	bw.field("gallery_name", cx.Name)
	bw.field("gallery_path", cx.GalleryPath)

	appDocument()
	for _, t := range ExportTables {
		t.export(bw, tx, sc)
	}
	bw.objEnd()
	return bw.err
}

// A Section is one table of the document; Table is one.
type Section interface {
	key() string
	columns() string
	export(j *jsonWriter, tx *sql.Tx, sc exportScope)
	load(tx *sql.Tx, dec *json.Decoder) error
}

// cols is the SELECT and the INSERT column list, in fields' and args'
// order; scope names the column a scoped export filters on.
type Table[T any] struct {
	Name, Label, Cols, Scope, Order string
	OrIgnore                        bool
	Fields                          func(*T) []any
	args                            func(T) []any
}

func (t Table[T]) key() string { return t.Name }

func (t Table[T]) columns() string { return t.Cols }

func (t Table[T]) export(j *jsonWriter, tx *sql.Tx, sc exportScope) {
	query, args := `SELECT `+t.Cols+` FROM `+t.Name, []any(nil)
	if t.Scope != "" {
		query, args = query+sc.where(t.Scope), sc.args()
	}
	if t.Order != "" {
		query += ` ORDER BY ` + t.Order
	}
	streamRows(j, t.Name, tx, query, db.ScanRow(t.Fields), args...)
}

func (t Table[T]) load(tx *sql.Tx, dec *json.Decoder) error {
	verb := `INSERT`
	if t.OrIgnore {
		verb = `INSERT OR IGNORE`
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", strings.Count(t.Cols, ",")+1), ", ")
	args := t.args
	if args == nil {
		args = func(r T) []any { return t.Fields(&r) }
	}
	return insertStream(tx, dec, t.Label, verb+` INTO `+t.Name+` (`+t.Cols+`) VALUES (`+marks+`)`, args)
}

// In the document's section order.
var ExportTables = []Section{
	Table[tagCategoryRow]{Name: "tag_categories", Label: "tag_category", Cols: `id, name, color, is_builtin, position`, Order: `id`,
		Fields: func(r *tagCategoryRow) []any { return []any{&r.ID, &r.Name, &r.Color, &r.IsBuiltin, &r.Position} },
		args: func(r tagCategoryRow) []any {
			// The color lands in an inline style attribute: don't trust it.
			safeColor := tags.SafeCategoryColor(r.Color)
			if safeColor != r.Color {
				logx.Warnf("import: replaced invalid color %q for tag_category %q with %s", r.Color, r.Name, safeColor)
			}
			return []any{r.ID, r.Name, safeColor, r.IsBuiltin, r.Position}
		}},
	Table[tagRow]{Name: "tags", Label: "tag", Cols: `id, name, category_id, usage_count, is_alias, canonical_tag_id, created_at, origin, last_used_at, stale, rejected, rejected_drops, is_global`, Order: `id`,
		Fields: func(r *tagRow) []any {
			return []any{&r.ID, &r.Name, &r.CategoryID, &r.UsageCount, &r.IsAlias, &r.CanonicalTagID, &r.CreatedAt, &r.Origin, &r.LastUsedAt, &r.Stale, &r.Rejected, &r.RejectedDrops, &r.IsGlobal}
		}},
	Table[tagImplicationRow]{Name: "tag_implications", Label: "tag_implication", Cols: `parent_tag_id, implied_tag_id, created_at, origin, stale`, Order: `parent_tag_id, implied_tag_id`,
		Fields: func(r *tagImplicationRow) []any {
			return []any{&r.ParentTagID, &r.ImpliedTagID, &r.CreatedAt, &r.Origin, &r.Stale}
		}},
	Table[tagNoteRow]{Name: "tag_notes", Label: "tag_note", Cols: `tag_id, body, links`, Order: `tag_id`,
		Fields: func(r *tagNoteRow) []any { return []any{&r.TagID, &r.Body, &r.Links} }},
	Table[tagDistinctPairRow]{Name: "tag_distinct_pairs", Label: "tag_distinct_pair", Cols: `a_tag_id, b_tag_id, created_at`, Order: `a_tag_id, b_tag_id`, OrIgnore: true,
		Fields: func(r *tagDistinctPairRow) []any { return []any{&r.ATagID, &r.BTagID, &r.CreatedAt} },
		args: func(r tagDistinctPairRow) []any {
			return []any{min(r.ATagID, r.BTagID), max(r.ATagID, r.BTagID), r.CreatedAt}
		}},
	newImageTable(ImageColumns{}),
	Table[imageCollectionRow]{Name: "image_collections", Label: "image_collection", Cols: `image_id, name, position`, Scope: "image_id", Order: `image_id, name`, OrIgnore: true,
		Fields: func(r *imageCollectionRow) []any { return []any{&r.ImageID, &r.Name, &r.Position} }},
	Table[findRelationsRow]{Name: "collection_find_relations", Label: "collection_find_relations", Cols: `name`, Order: `name`, OrIgnore: true,
		Fields: func(r *findRelationsRow) []any { return []any{&r.Name} }},
	Table[imagePathRow]{Name: "image_paths", Label: "image_path", Cols: `id, image_id, path, is_canonical, mtime_unix, mtime_nsec`, Scope: "image_id", Order: `id`,
		Fields: func(r *imagePathRow) []any {
			return []any{&r.ID, &r.ImageID, &r.Path, &r.IsCanonical, &r.MtimeUnix, &r.MtimeNsec}
		}},
	Table[imageTagRow]{Name: "image_tags", Label: "image_tag", Cols: `image_id, tag_id, is_auto, is_implied, confidence, tagger_name, created_at, stale`, Scope: "image_id",
		Fields: func(r *imageTagRow) []any {
			return []any{&r.ImageID, &r.TagID, &r.IsAuto, &r.IsImplied, &r.Confidence, &r.TaggerName, &r.CreatedAt, &r.Stale}
		}},
	Table[imageTagSourceRow]{Name: "image_tag_sources", Label: "image_tag_source", Cols: `image_id, tag_id, source, created_at`, Scope: "image_id", Order: `image_id, tag_id, source`, OrIgnore: true,
		Fields: func(r *imageTagSourceRow) []any { return []any{&r.ImageID, &r.TagID, &r.Source, &r.CreatedAt} }},
	Table[dupGroupRow]{Name: "dup_groups", Label: "dup_group", Cols: `id, original_image_id, created_at`, Order: `id`,
		Fields: func(r *dupGroupRow) []any { return []any{&r.ID, &r.OriginalImageID, &r.CreatedAt} }},
	Table[dupGroupMemberRow]{Name: "dup_group_members", Label: "dup_group_member", Cols: `image_id, group_id, created_at`, Scope: "image_id", Order: `image_id`,
		Fields: func(r *dupGroupMemberRow) []any { return []any{&r.ImageID, &r.GroupID, &r.CreatedAt} }},
	Table[altGroupRow]{Name: "alt_groups", Label: "alt_group", Cols: `id, created_at`, Order: `id`,
		Fields: func(r *altGroupRow) []any { return []any{&r.ID, &r.CreatedAt} }},
	Table[altGroupMemberRow]{Name: "alt_group_members", Label: "alt_group_member", Cols: `image_id, group_id, created_at`, Scope: "image_id", Order: `image_id`,
		Fields: func(r *altGroupMemberRow) []any { return []any{&r.ImageID, &r.GroupID, &r.CreatedAt} }},
	Table[versionEdgeRow]{Name: "version_edges", Label: "version_edge", Cols: `child_image_id, parent_image_id, created_at`, Scope: "child_image_id", Order: `child_image_id`,
		Fields: func(r *versionEdgeRow) []any { return []any{&r.ChildImageID, &r.ParentImageID, &r.CreatedAt} }},
	Table[derivativeEdgeRow]{Name: "derivative_edges", Label: "derivative_edge", Cols: `derivative_image_id, source_image_id, created_at`, Scope: "derivative_image_id", Order: `derivative_image_id, source_image_id`,
		Fields: func(r *derivativeEdgeRow) []any { return []any{&r.DerivativeImageID, &r.SourceImageID, &r.CreatedAt} }},
	// The relations service only matches a < b, which an older or
	// hand-written document may not follow; OR IGNORE for one that names
	// both orientations.
	Table[notRelatedPairRow]{Name: "not_related_pairs", Label: "not_related_pair", Cols: `a_image_id, b_image_id, created_at`, Scope: "a_image_id", Order: `a_image_id, b_image_id`, OrIgnore: true,
		Fields: func(r *notRelatedPairRow) []any { return []any{&r.AImageID, &r.BImageID, &r.CreatedAt} },
		args: func(r notRelatedPairRow) []any {
			return []any{min(r.AImageID, r.BImageID), max(r.AImageID, r.BImageID), r.CreatedAt}
		}},
	Table[savedSearchRow]{Name: "saved_searches", Label: "saved_search", Cols: `id, name, query, sort, sort_order, seed, created_at`, Order: `id`,
		Fields: func(r *savedSearchRow) []any {
			return []any{&r.ID, &r.Name, &r.Query, &r.Sort, &r.Order, &r.Seed, &r.CreatedAt}
		}},
	Table[imagePluginDataRow]{Name: "image_plugin_data", Label: "image_plugin_data", Cols: `image_id, plugin, key, num, text`, Scope: "image_id", Order: `image_id, plugin, key`, OrIgnore: true,
		Fields: func(r *imagePluginDataRow) []any {
			return []any{&r.ImageID, &r.Plugin, &r.Key, &r.Num, &r.Text}
		}},
}

var TableByKey = func() map[string]Section {
	m := make(map[string]Section, len(ExportTables))
	for _, t := range ExportTables {
		m[t.key()] = t
	}
	return m
}()

// Document is the app's part of a gallery document. CopyProvenance carries
// what the app keeps of an image beside its tags from the source gallery's
// row to the target's on a transfer; it is required. The rest is optional:
// the medium's image columns, the app's own sections, each group after the
// core's section it names, the formats of other apps it imports, in the
// order Detect tries them, and UpgradeDocument, which brings the app's own
// rows of a document loaded at version up to the current one, between the
// core's upgrades.
type Document struct {
	ImageColumns    ImageColumns
	Sections        []Sections
	Providers       []Provider
	CopyProvenance  func(srcCx, dstCx files.Handle, srcID, dstID int64, note, originalSource string, isFav int) error
	UpgradeDocument func(tx *sql.Tx, version int) error
}

// Sections are an app's sections, put in the document after the one keyed
// After, in their order.
type Sections struct {
	After  string
	Tables []Section
}

var (
	copyProvenance  func(srcCx, dstCx files.Handle, srcID, dstID int64, note, originalSource string, isFav int) error
	upgradeDocument func(tx *sql.Tx, version int) error
)

// Wire sets the app's part of the document, once; library.Wire calls it.
func Wire(d Document) {
	if copyProvenance != nil {
		panic("galleryio: wired twice")
	}
	images := newImageTable(d.ImageColumns)
	i := slices.IndexFunc(ExportTables, func(e Section) bool { return e.key() == "images" })
	ExportTables[i] = images
	TableByKey["images"] = images
	for _, g := range d.Sections {
		at := slices.IndexFunc(ExportTables, func(t Section) bool { return t.key() == g.After })
		if at < 0 {
			panic("galleryio: no section " + g.After + " to put the app's after")
		}
		ExportTables = slices.Insert(ExportTables, at+1, g.Tables...)
		for _, t := range g.Tables {
			TableByKey[t.key()] = t
		}
	}
	providers = slices.Clone(d.Providers)
	copyProvenance, upgradeDocument = d.CopyProvenance, d.UpgradeDocument
}

func appDocument() {
	if copyProvenance == nil {
		panic("galleryio: not wired: the app calls library.Wire at start")
	}
}

func ExportGalleryArchive(cx files.Handle, format string, w io.Writer) error {
	switch format {
	case "db":
		return writeArchive(w, cx.Boundary(), db.AppName()+".db", func(inner io.Writer) error { return ExportGalleryDB(cx, inner) })
	case "json":
		return writeArchive(w, cx.Boundary(), db.AppName()+".json", func(inner io.Writer) error { return ExportGalleryJSON(cx, inner, nil) })
	}
	return fmt.Errorf("unknown archive format %q", format)
}

func writeArchive(w io.Writer, b *files.Boundary, inner string, write func(io.Writer) error) error {
	zw := zip.NewWriter(w)
	defer func() { _ = zw.Close() }()

	entry, err := zw.CreateHeader(&zip.FileHeader{Name: inner, Method: zip.Deflate})
	if err != nil {
		return err
	}
	if err := write(entry); err != nil {
		return err
	}
	if err := writeGalleryFilesToZip(zw, b); err != nil {
		return err
	}
	// Close writes the central directory, so its error must reach the
	// caller; the deferred Close covers the error paths.
	return zw.Close()
}

// An unreadable root is skipped so the db/json still exports.
func writeGalleryFilesToZip(zw *zip.Writer, b *files.Boundary) error {
	galleryPath := b.Root()
	if _, err := os.Stat(galleryPath); err != nil {
		logx.Warnf("export: gallery path %q unreadable; archive will not include gallery files: %v", galleryPath, err)
		return nil
	}
	return files.WalkTree(b, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			logx.Warnf("export: skip %q: %v", path, walkErr)
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(galleryPath, path)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			logx.Warnf("export: skip %q: %v", path, err)
			return nil
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			logx.Warnf("export: skip %q: %v", path, err)
			return nil
		}
		return storeEntry(zw, f, "gallery/"+filepath.ToSlash(rel), info)
	})
}

// Media is already compressed; a deflate pass would spend CPU for nothing.
func storeEntry(zw *zip.Writer, src io.Reader, name string, info fs.FileInfo) error {
	entry, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: info.ModTime()})
	if err != nil {
		return err
	}
	_, err = io.Copy(entry, src)
	return err
}

const (
	stepChecking  = "checking"
	stepDatabase  = "loading the database"
	stepUnpacking = "unpacking"
	stepReading   = "reading images"
)

type ReplaceRun struct {
	Ctx context.Context
	// Closes the target just before the first write, so a refusal before it
	// leaves the gallery open and no watcher ingests what is extracted; the
	// caller reopens it after.
	Quiesce  func() error
	Progress func(done, total int, step string)
}

func (r ReplaceRun) tick(done, total int, step string) {
	if r.Progress != nil {
		r.Progress(done, total, step)
	}
}

func (r ReplaceRun) err() error {
	if r.Ctx == nil {
		return nil
	}
	return r.Ctx.Err()
}

func (r ReplaceRun) CheckedQuiesce() error {
	if err := r.err(); err != nil {
		return err
	}
	return r.Quiesce()
}

// maxFileSizeMB <= 0 lifts the per-entry cap; the count is the entries b
// excludes.
func ApplyImport(format, tmpPath, dbPath, thumbsPath string, b *files.Boundary, maxFileSizeMB int, run ReplaceRun) (int, error) {
	switch format {
	case "db":
		return 0, replaceDBFromFile(tmpPath, dbPath, thumbsPath, b, run)
	case "json":
		isLight, err := isLightManifestJSON(tmpPath)
		if err != nil {
			return 0, fmt.Errorf("inspect json: %w", err)
		}
		if isLight {
			return 0, replaceFromLightManifest(tmpPath, dbPath, thumbsPath, b, run)
		}
		return 0, replaceDBFromJSON(tmpPath, dbPath, thumbsPath, b, run)
	case "zip":
		return replaceFromArchive(tmpPath, dbPath, thumbsPath, b, maxFileSizeMB, run)
	}
	return 0, fmt.Errorf("unknown import format %q", format)
}

// The first key that tells the two apart decides: a light manifest leads
// with its images, a full export with its name and categories.
func isLightManifestJSON(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	light := true
	err = DecodeSections(f, func(key string, dec *json.Decoder) error {
		switch key {
		case "images":
			return errStopSections
		case "gallery_name", "tag_categories":
			light = false
			return errStopSections
		}
		return SkipValue(dec)
	})
	if err != nil && !errors.Is(err, errStopSections) {
		return false, err
	}
	return light, nil
}

func replaceDBFromFile(srcPath, dbPath, thumbsPath string, b *files.Boundary, run ReplaceRun) error {
	run.tick(0, 0, stepDatabase)
	if err := validateSQLiteFile(srcPath); err != nil {
		return fmt.Errorf("uploaded file is not a valid %s database: %w", db.AppName(), err)
	}
	return LoadThenInstall(srcPath, dbPath, thumbsPath, "", run.CheckedQuiesce, func(database *db.DB) error {
		// Bootstrap first: a sanitiser may read a column an older snapshot lacks.
		if err := db.Bootstrap(database); err != nil {
			return fmt.Errorf("bootstrap imported db: %w", err)
		}
		if err := database.ResetEventLog(); err != nil {
			return fmt.Errorf("reset the event log: %w", err)
		}
		if err := sanitizeImportedCategoryColors(database); err != nil {
			return fmt.Errorf("sanitize colors: %w", err)
		}
		if err := SanitizeImportedAliasChains(database); err != nil {
			return fmt.Errorf("sanitize alias chains: %w", err)
		}
		return RebaseImagePaths(database, b)
	})
}

// The database at path is loaded and swapped in for dbPath only on
// success, so a failed load leaves the gallery untouched. newThumbs, when
// set, replaces thumbsPath after the database; otherwise thumbsPath is emptied.
func LoadThenInstall(path, dbPath, thumbsPath, newThumbs string, quiesce func() error, load func(*db.DB) error) error {
	defer func() {
		for _, p := range []string{path + "-wal", path + "-shm"} {
			_ = os.Remove(p)
		}
	}()
	database, err := db.Open(path)
	if err != nil {
		return fmt.Errorf("open new db: %w", err)
	}
	loadErr := load(database)
	if loadErr == nil {
		// Fold the WAL in so the rename below carries every committed page.
		if _, err := database.Write.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			loadErr = fmt.Errorf("checkpoint: %w", err)
		}
	}
	if err := database.Close(); err != nil && loadErr == nil {
		loadErr = fmt.Errorf("close new db: %w", err)
	}
	if loadErr != nil {
		return loadErr
	}
	if err := quiesce(); err != nil {
		return err
	}
	if err := removeSidecars(dbPath); err != nil {
		return err
	}
	if newThumbs == "" {
		if err := resetThumbs(thumbsPath); err != nil {
			return err
		}
	}
	// Rename replaces the old file, so a failure here keeps it.
	if err := os.Rename(path, dbPath); err != nil {
		return fmt.Errorf("install db: %w", err)
	}
	if newThumbs == "" {
		return nil
	}
	if err := os.RemoveAll(thumbsPath); err != nil {
		return fmt.Errorf("clear thumbnails: %w", err)
	}
	if err := os.Rename(newThumbs, thumbsPath); err != nil {
		return fmt.Errorf("install thumbnails: %w", err)
	}
	return nil
}

// A .db import skips every validator, so its colors are coerced after the fact.
func sanitizeImportedCategoryColors(database *db.DB) error {
	type row struct {
		id    int64
		color string
	}
	all, err := db.QueryAll(database.Read, db.ScanRow(func(r *row) []any {
		return []any{&r.id, &r.color}
	}), `SELECT id, color FROM tag_categories`)
	if err != nil {
		return err
	}
	for _, r := range all {
		if tags.IsValidCategoryColor(r.color) {
			continue
		}
		safe := tags.SafeCategoryColor(r.color)
		logx.Warnf("import: replaced invalid color %q on tag_category id=%d with %s", r.color, r.id, safe)
		if _, err := database.Write.Exec(
			`UPDATE tag_categories SET color = ? WHERE id = ?`, safe, r.id,
		); err != nil {
			return err
		}
	}
	return nil
}

// Resolvers follow COALESCE(canonical_tag_id, id) once, without an
// is_alias check, so an imported chain drops out of search and a plain
// tag's pointer misdirects it.
func SanitizeImportedAliasChains(database *db.DB) error {
	type node struct {
		alias     bool
		canonical int64
	}
	type idNode struct {
		id int64
		node
	}
	all, err := db.QueryAll(database.Read, func(rows *sql.Rows) (idNode, error) {
		var n idNode
		var alias int
		err := rows.Scan(&n.id, &alias, &n.canonical)
		n.alias = alias == 1
		return n, err
	}, `SELECT id, is_alias, COALESCE(canonical_tag_id, 0) FROM tags`)
	if err != nil {
		return err
	}
	nodes := make(map[int64]node, len(all))
	ids := make([]int64, 0, len(all))
	for _, n := range all {
		nodes[n.id] = n.node
		ids = append(ids, n.id)
	}
	// Sorted walk order keeps the promoted cycle member deterministic.
	slices.Sort(ids)

	// root[id] is where id's chain ends; a promoted row is its own root.
	root := make(map[int64]int64)
	promoted := make(map[int64]bool)
	for _, id := range ids {
		if n := nodes[id]; !n.alias {
			continue
		}
		if _, done := root[id]; done {
			continue
		}
		var path []int64
		onPath := make(map[int64]bool)
		cur := id
		var end int64
		for {
			n := nodes[cur]
			if !n.alias {
				end = cur
				break
			}
			if r, ok := root[cur]; ok {
				end = r
				break
			}
			if _, ok := nodes[n.canonical]; !ok || onPath[cur] {
				end = cur
				promoted[cur] = true
				break
			}
			onPath[cur] = true
			path = append(path, cur)
			cur = n.canonical
		}
		root[end] = end
		for _, p := range path {
			root[p] = end
		}
	}

	for _, id := range ids {
		n := nodes[id]
		switch {
		case !n.alias && n.canonical != 0:
			if _, err := database.Write.Exec(
				`UPDATE tags SET canonical_tag_id = NULL WHERE id = ?`, id,
			); err != nil {
				return err
			}
			logx.Warnf("import: cleared the canonical pointer on plain tag id=%d", id)
		case !n.alias:
		case promoted[id]:
			if _, err := database.Write.Exec(
				`UPDATE tags SET is_alias = 0, canonical_tag_id = NULL WHERE id = ?`, id,
			); err != nil {
				return err
			}
			logx.Warnf("import: promoted alias id=%d to a plain tag (alias cycle or missing canonical)", id)
		case root[id] != n.canonical:
			if _, err := database.Write.Exec(
				`UPDATE tags SET canonical_tag_id = ? WHERE id = ?`, root[id], id,
			); err != nil {
				return err
			}
			logx.Warnf("import: re-pointed alias id=%d through its alias chain to tag id=%d", id, root[id])
		}
	}
	return nil
}

func replaceDBFromJSON(srcPath, dbPath, thumbsPath string, b *files.Boundary, run ReplaceRun) error {
	run.tick(0, 0, stepDatabase)
	f, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("open json: %w", err)
	}
	defer func() { _ = f.Close() }()

	tmp, err := os.CreateTemp(filepath.Dir(dbPath), "import-*.db")
	if err != nil {
		return fmt.Errorf("create temp db: %w", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer func() { _ = os.Remove(tmpPath) }()
	return LoadThenInstall(tmpPath, dbPath, thumbsPath, "", run.CheckedQuiesce, func(database *db.DB) error {
		if err := db.Bootstrap(database); err != nil {
			return fmt.Errorf("bootstrap: %w", err)
		}
		if err := LoadExportStream(database, f); err != nil {
			return err
		}
		if err := db.BackfillTaggerRuns(database.Write); err != nil {
			return fmt.Errorf("backfill tagger runs: %w", err)
		}
		if err := SanitizeImportedAliasChains(database); err != nil {
			return fmt.Errorf("sanitize alias chains: %w", err)
		}
		return RebaseImagePaths(database, b)
	})
}

func archiveMissing() error {
	app := db.AppName()
	return fmt.Errorf("archive missing %s.db, %s.json, or tags.json", app, app)
}

func classifyArchive(files []*zip.File) (innerDB, innerJSON, innerLight *zip.File, gallery []TranslatedFile) {
	app := db.AppName()
	for _, f := range files {
		switch {
		case f.Name == app+".db":
			innerDB = f
		case f.Name == app+".json":
			innerJSON = f
		case f.Name == "tags.json":
			innerLight = f
		case strings.HasPrefix(f.Name, "gallery/") && !strings.HasSuffix(f.Name, "/"):
			gallery = append(gallery, TranslatedFile{Rel: strings.TrimPrefix(f.Name, "gallery/"), File: f})
		}
	}
	return innerDB, innerJSON, innerLight, gallery
}

func replaceFromArchive(srcPath, dbPath, thumbsPath string, b *files.Boundary, maxFileSizeMB int, run ReplaceRun) (int, error) {
	maxBytes := int64(maxFileSizeMB) * 1024 * 1024
	zr, err := zip.OpenReader(srcPath)
	if err != nil {
		return 0, fmt.Errorf("open zip: %w", err)
	}
	defer func() { _ = zr.Close() }()

	innerDB, innerJSON, innerLight, galleryFiles := classifyArchive(zr.File)
	if innerDB == nil && innerJSON == nil && innerLight == nil {
		if format := Detect(zr.File); format != "" {
			return replaceFromCompatArchive(zr.File, format, dbPath, thumbsPath, b, maxFileSizeMB, run)
		}
		return 0, archiveMissing()
	}
	if innerDB == nil && innerJSON == nil {
		return replaceFromLightArchive(innerLight, galleryFiles, dbPath, thumbsPath, b, maxFileSizeMB, run)
	}

	dsts, err := PlanExtraction(b, galleryFiles, maxBytes, run)
	if err != nil {
		return 0, err
	}

	var innerFile *zip.File
	var applyInner func(string, string, string, *files.Boundary, ReplaceRun) error
	if innerDB != nil {
		innerFile = innerDB
		applyInner = replaceDBFromFile
	} else {
		innerFile = innerJSON
		applyInner = replaceDBFromJSON
	}
	innerTmpPath, err := extractZipEntryToTemp(innerFile, filepath.Dir(dbPath))
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.Remove(innerTmpPath) }()
	if err := applyInner(innerTmpPath, dbPath, thumbsPath, b, run); err != nil {
		return 0, err
	}

	if len(galleryFiles) == 0 {
		return 0, nil
	}

	leftOut, err := extractPlanned(b, galleryFiles, dsts, maxBytes, run)
	// applyInner reconciled before these files existed, so reconcile again,
	// after a failed extraction too: the archive's rows are installed.
	database, openErr := db.Open(dbPath)
	if openErr != nil {
		if err == nil {
			err = fmt.Errorf("reopen db for reconcile: %w", openErr)
		}
		return leftOut, err
	}
	defer func() { _ = database.Close() }()
	if reconcileErr := reconcileMissingFiles(database, b); err == nil {
		err = reconcileErr
	}
	return leftOut, err
}

func slashed(p string) string { return strings.ReplaceAll(p, `\`, "/") }

// Not filepath.Base: a stored path carries the writing machine's separators.
func storedBasename(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

func RebaseImagePaths(database *db.DB, b *files.Boundary) error {
	root := strings.TrimRight(b.Root(), "/")
	tx, err := database.Write.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// A library written on Windows stores backslash folders: normalise
	// them before the scan reads folder_path, and before the rewrite
	// erases the backslashes that mark a Windows row.
	if _, err := tx.Exec(db.NormalizeWindowsFolderPathSQL); err != nil {
		return fmt.Errorf("normalize folder paths: %w", err)
	}

	// The source root, inferred from the first canonical row, lets an alias
	// keep its own folder instead of collapsing into the canonical's. It is
	// matched in slash form, whichever OS wrote the paths.
	sourceRoot := ""
	rootKnown := false
	err = eachImagePathChunk(tx, func(imgs []imgPathRow) error {
		for _, r := range imgs {
			if rootKnown || r.canonical == "" {
				continue
			}
			canonical := slashed(r.canonical)
			suffix := path.Join(r.folder, storedBasename(r.canonical))
			if src, ok := strings.CutSuffix(canonical, "/"+suffix); ok {
				sourceRoot = src
				rootKnown = true
			} else if canonical == suffix {
				rootKnown = true
			}
		}
		for _, r := range imgs {
			newCanonical := filepath.Join(root, r.folder, storedBasename(r.canonical))
			if newCanonical == r.canonical {
				continue
			}
			if _, err := tx.Exec(
				`UPDATE images SET canonical_path = ? WHERE id = ?`, newCanonical, r.id,
			); err != nil {
				return fmt.Errorf("update image %d: %w", r.id, err)
			}
		}
		return reconcileMissingFlags(tx, b, imgs)
	})
	if err != nil {
		return err
	}

	type pathRow struct {
		id, imageID int64
		path        string
		isCanonical bool
		folder      string
	}
	for after := int64(0); ; {
		paths, err := db.QueryAll(tx, func(rows *sql.Rows) (pathRow, error) {
			var r pathRow
			var isCanon int
			err := rows.Scan(&r.id, &r.imageID, &r.path, &isCanon, &r.folder)
			r.isCanonical = isCanon == 1
			return r, err
		},
			`SELECT ip.id, ip.image_id, ip.path, ip.is_canonical, i.folder_path
			 FROM image_paths ip
			 JOIN images i ON i.id = ip.image_id
			 WHERE ip.id > ? ORDER BY ip.id LIMIT ?`, after, rebaseChunk)
		if err != nil {
			return fmt.Errorf("scan image_paths for rebase: %w", err)
		}
		if len(paths) == 0 {
			break
		}
		for _, p := range paths {
			// Canonical rows rebuild exactly as images.canonical_path did.
			newPath := filepath.Join(root, p.folder, storedBasename(p.path))
			if rel, ok := strings.CutPrefix(slashed(p.path), sourceRoot+"/"); ok && !p.isCanonical && sourceRoot != "" {
				newPath = filepath.Join(root, filepath.FromSlash(rel))
			}
			if newPath == p.path {
				continue
			}
			if _, err := tx.Exec(
				`UPDATE image_paths SET path = ? WHERE id = ?`, newPath, p.id,
			); err != nil {
				return fmt.Errorf("update image_path %d: %w", p.id, err)
			}
		}
		after = paths[len(paths)-1].id
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	return recalcImportedTagCounts(database)
}

// The export's usage counts include images the reconcile just marked
// missing; left as they are, tags claim matches the gallery can't show.
func recalcImportedTagCounts(database *db.DB) error {
	if _, err := tags.RecalcDBCount(database); err != nil {
		return fmt.Errorf("recalculate tag counts: %w", err)
	}
	return nil
}

type imgPathRow struct {
	id        int64
	folder    string
	canonical string
}

const rebaseChunk = 1000

func eachImagePathChunk(q db.Querier, fn func([]imgPathRow) error) error {
	for after := int64(0); ; {
		imgs, err := db.QueryAll(q, db.ScanRow(func(r *imgPathRow) []any {
			return []any{&r.id, &r.folder, &r.canonical}
		}), `SELECT id, folder_path, canonical_path FROM images WHERE id > ? ORDER BY id LIMIT ?`, after, rebaseChunk)
		if err != nil {
			return fmt.Errorf("scan images: %w", err)
		}
		if len(imgs) == 0 {
			return nil
		}
		if err := fn(imgs); err != nil {
			return err
		}
		after = imgs[len(imgs)-1].id
	}
}

// Both directions: an absent file is flagged, and a row exported missing
// but present here is cleared, since an import queues no Sync.
func reconcileMissingFlags(x db.Execer, b *files.Boundary, imgs []imgPathRow) error {
	for _, r := range imgs {
		flag := FileMissingFlag(b, r.folder, r.canonical)
		if _, err := x.Exec(`UPDATE images SET is_missing = ? WHERE id = ?`, flag, r.id); err != nil {
			return fmt.Errorf("reconcile is_missing for image %d: %w", r.id, err)
		}
	}
	return nil
}

func FileMissingFlag(b *files.Boundary, folder, canonical string) int {
	path := filepath.Join(b.Root(), folder, storedBasename(canonical))
	if files.CanonicalGone(b, path) {
		return 1
	}
	return 0
}

func reconcileMissingFiles(database *db.DB, b *files.Boundary) error {
	err := eachImagePathChunk(database.Read, func(imgs []imgPathRow) error {
		return reconcileMissingFlags(database.Write, b, imgs)
	})
	if err != nil {
		return err
	}
	return recalcImportedTagCounts(database)
}

func validateSQLiteFile(path string) error {
	database, err := db.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = database.Close() }()
	for _, tbl := range []string{"tag_categories", "tags", "images", "image_tags"} {
		var n int
		if err := database.Read.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl,
		).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("missing table %q", tbl)
		}
	}
	return nil
}

// The error names the first two arguments: the pair-keyed tables are the
// ones that collide.
func insertStream[T any](tx *sql.Tx, dec *json.Decoder, label, query string, args func(T) []any) error {
	stmt, err := tx.Prepare(query)
	if err != nil {
		return fmt.Errorf("prepare %s: %w", label, err)
	}
	defer func() { _ = stmt.Close() }()
	return streamArray(dec, func(r T) error { return insertRow(stmt, label, args(r)) })
}

func insertRow(stmt *sql.Stmt, label string, a []any) error {
	if _, err := stmt.Exec(a...); err != nil {
		key := make([]any, min(2, len(a)))
		for i := range key {
			key[i] = reflect.Indirect(reflect.ValueOf(a[i])).Interface()
		}
		return fmt.Errorf("insert %s %v: %w", label, key, err)
	}
	return nil
}

func LoadExportStream(database *db.DB, r io.Reader) error {
	return db.InWriteTx(database.Write, func(tx *sql.Tx) error { return loadExportTx(tx, r) })
}

func loadExportTx(tx *sql.Tx, r io.Reader) error {
	appDocument()
	// Deferred: an alias created before its canonical has the lower id.
	if _, err := tx.Exec(`PRAGMA defer_foreign_keys = ON`); err != nil {
		return fmt.Errorf("defer fk: %w", err)
	}

	// Clears what Bootstrap seeded, which would collide with the imported ids.
	for i := len(ExportTables) - 1; i >= 0; i-- {
		if _, err := tx.Exec(`DELETE FROM ` + ExportTables[i].key()); err != nil {
			return fmt.Errorf("reset table: %w", err)
		}
	}

	version := 0
	seen := map[string]bool{}
	// The image_tags and image_collections insert triggers read images,
	// tags and categories, so rows streamed ahead of those are re-derived.
	rederive := false
	err := DecodeSections(r, func(key string, dec *json.Decoder) error {
		seen[key] = true
		switch key {
		case "version":
			if err := decodeValue(dec, &version); err != nil {
				return err
			}
			return checkExportVersion(version)
		case "image_collections":
			rederive = rederive || !seen["images"]
		case "image_tags":
			rederive = rederive || !seen["images"] || !seen["tags"] || !seen["tag_categories"]
		}
		if t, ok := TableByKey[key]; ok {
			return t.load(tx, dec)
		}
		return SkipValue(dec)
	})
	if err != nil {
		return err
	}
	if err := checkExportVersion(version); err != nil {
		return err
	}

	if version < 3 {
		if err := seedCollectionsFromSeries(tx); err != nil {
			return fmt.Errorf("seed image_collections: %w", err)
		}
	}
	if upgradeDocument != nil {
		if err := upgradeDocument(tx, version); err != nil {
			return err
		}
	}
	if version < 11 {
		// Pre-v11 documents carry no ledger, so derive one.
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO image_tag_sources (image_id, tag_id, source, created_at)
			 SELECT image_id, tag_id, COALESCE(NULLIF(tagger_name, ''), 'user'), created_at
			 FROM image_tags WHERE is_implied = 0`,
		); err != nil {
			return fmt.Errorf("backfill image_tag_sources: %w", err)
		}
	}
	if version < 14 {
		if _, err := tx.Exec(db.ResetCategoryPositions()); err != nil {
			return fmt.Errorf("order tag_categories: %w", err)
		}
	}
	if rederive {
		if err := db.RederiveTriggerColumns(tx); err != nil {
			return err
		}
	}
	return nil
}

// Pre-v3 documents hold collections only in images.series. A case variant
// of a spelling seeded first joins it, home mirror included.
func seedCollectionsFromSeries(tx *sql.Tx) error {
	spellings, err := db.QueryStrings(tx, `SELECT series FROM images WHERE series != '' GROUP BY series ORDER BY MIN(id)`)
	if err != nil {
		return err
	}
	for _, spelling := range spellings {
		label, err := collections.ExistingLabelTx(tx, spelling)
		if err != nil {
			return err
		}
		if label != spelling {
			if _, err := tx.Exec(`UPDATE images SET series = ? WHERE series = ?`, label, spelling); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO image_collections (image_id, name, position)
			 SELECT id, ?, series_order FROM images WHERE series = ?`, label, label); err != nil {
			return err
		}
	}
	return nil
}

// jsonWriter streams so an export holds one row in memory, never a whole table.
type jsonWriter struct {
	w     io.Writer
	err   error
	first bool
}

func newJSONWriter(w io.Writer) *jsonWriter { return &jsonWriter{w: w} }

func (j *jsonWriter) writeStr(s string) {
	if j.err != nil {
		return
	}
	_, j.err = j.w.Write([]byte(s))
}

func (j *jsonWriter) objStart() {
	j.writeStr("{")
	j.first = true
}

func (j *jsonWriter) objEnd() { j.writeStr("}\n") }

func (j *jsonWriter) comma() {
	if j.first {
		j.first = false
	} else {
		j.writeStr(",")
	}
}

func (j *jsonWriter) field(name string, value any) {
	j.comma()
	j.marshalAndWrite(name)
	j.writeStr(":")
	j.marshalAndWrite(value)
}

func (j *jsonWriter) arrayStart(name string) {
	j.comma()
	j.marshalAndWrite(name)
	j.writeStr(":[")
}

func (j *jsonWriter) arrayEnd() { j.writeStr("]") }

func (j *jsonWriter) arrayItem(first *bool, value any) {
	if !*first {
		j.writeStr(",")
	}
	*first = false
	j.marshalAndWrite(value)
}

func (j *jsonWriter) marshalAndWrite(value any) {
	if j.err != nil {
		return
	}
	b, err := json.Marshal(value)
	if err != nil {
		j.err = err
		return
	}
	_, j.err = j.w.Write(b)
}

func streamRows[T any](j *jsonWriter, key string, q db.Querier, query string, scan func(*sql.Rows) (T, error), args ...any) {
	if j.err != nil {
		return
	}
	j.arrayStart(key)
	first := true
	rows, err := q.Query(query, args...)
	if err != nil {
		j.arrayEnd()
		j.err = err
		return
	}
	defer func() { _ = rows.Close() }()
	defer j.arrayEnd()
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			j.err = err
			return
		}
		j.arrayItem(&first, v)
		if j.err != nil {
			return
		}
	}
	if err := rows.Err(); err != nil && j.err == nil {
		j.err = err
	}
}

var importFormats = map[string]string{
	".db":     "db",
	".sqlite": "db",
	".json":   "json",
	".zip":    "zip",
}

func FormatFromExt(filename string) string {
	return importFormats[strings.ToLower(filepath.Ext(filename))]
}
