// Package textapp is an app over a folder of plain text files, built on
// the core alone: the first line of a file is its title, a line "by NAME"
// after it its author. The core's tests run on it.
package textapp

import (
	"bufio"
	"bytes"
	"database/sql"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/galleryio"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/library"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/search/keys"
)

const Name = "textapp"

var Levels = []string{"everyone", "teen", "adult"}

// Text is the medium's part of an item.
type Text struct {
	Title, Author string
}

func TextOf(img item.Image) Text {
	t, _ := img.Ext.(Text)
	return t
}

// Wire hands the app to the core, once.
var Wire = sync.OnceFunc(func() { library.Wire(App()) })

// App is every part of the app.
func App() library.App {
	return library.App{
		DB: db.App{
			Name:          Name,
			AfterSchema:   afterSchema,
			RatingLevels:  Levels,
			RatingRank:    ratingRank,
			CategoryOrder: []string{"rating", "author"},
			EventTypes: db.EventTypes{
				ImageAdded: "text.added", ImageDeleted: "text.deleted", ImageMoved: "text.moved", ImageReplaced: "text.replaced",
				ImageMissing: "text.missing", ImageFound: "text.found", ImageChanged: "text.changed", ImageTags: "text.tags",
				CollectionCreated: "collection.created", CollectionRenamed: "collection.renamed",
				CollectionMembers: "collection.members", CollectionDissolved: "collection.dissolved",
				TagRenamed: "tag.renamed", TagMerged: "tag.merged", TagDeleted: "tag.deleted", TagAliased: "tag.aliased", TagImplied: "tag.implied",
				RelationChanged: "relation.changed",
			},
		},
		FileTypes: []item.FileType{{Name: "txt", Exts: []string{".txt"}, MIME: "text/plain", Kind: "text"}},
		Medium:    medium{},
		ImageRow:  item.ImageRow{Cols: `i.title, i.author`, Ext: func() item.RowExt { return &textRow{} }},
		Document: galleryio.Document{
			ImageColumns:   galleryio.ImageColumns{Cols: "title, author", Row: textDoc{}},
			CopyProvenance: copyProvenance,
		},
		Keys: []search.Key{{Key: keys.Key{Name: "author", Desc: "author of the text"},
			FilterKey: search.FilterKey{Build: buildAuthorFilter, PerRow: true}}},
	}
}

func afterSchema(b *db.Bootstrapper) {
	b.Exec("seed the categories", `INSERT OR IGNORE INTO tag_categories (name, color, is_builtin) VALUES
		('general', '#3d90e3', 1), ('rating', '#996666', 1), ('author', '#cc0000', 1)`)
	b.Exec("seed the ratings", `INSERT OR IGNORE INTO tags (name, category_id)
		SELECT v.name, (SELECT id FROM tag_categories WHERE name = 'rating')
		FROM (SELECT 'everyone' AS name UNION ALL SELECT 'teen' UNION ALL SELECT 'adult') v`)
	b.EnsureColumn("images", "title", `ALTER TABLE images ADD COLUMN title TEXT NOT NULL DEFAULT ''`)
	b.EnsureColumn("images", "author", `ALTER TABLE images ADD COLUMN author TEXT NOT NULL DEFAULT ''`)
}

func ratingRank(imageIDCol string) string {
	return `COALESCE((
				SELECT MAX(CASE t.name WHEN 'everyone' THEN 0 WHEN 'teen' THEN 1 WHEN 'adult' THEN 2 ELSE -1 END)
				FROM image_tags it
				JOIN tags t ON t.id = it.tag_id
				JOIN tag_categories tc ON tc.id = t.category_id
				WHERE it.image_id = ` + imageIDCol + ` AND tc.name = 'rating'
			), -1)`
}

func buildAuthorFilter(b *search.WhereBuilder, e search.FilterExpr) string {
	b.Args = append(b.Args, e.Val)
	return "i.author = ? COLLATE NOCASE"
}

type textDoc struct {
	Title  string `json:"title"`
	Author string `json:"author"`
}

type textRow struct{ t Text }

func (r *textRow) Dests() []any { return []any{&r.t.Title, &r.t.Author} }
func (r *textRow) Value() any   { return r.t }

type medium struct{}

func (medium) Sniff(path string) (string, error) {
	b, err := readHead(path)
	if err != nil || bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
		return "", files.ErrUnsupportedType
	}
	return "txt", nil
}

func readHead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, 4096)
	n, err := io.ReadFull(f, b)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	if n < len(b) {
		return b[:n], nil
	}
	// A full head may end inside a rune.
	for i := 0; i < utf8.UTFMax-1 && !utf8.Valid(b); i++ {
		b = b[:len(b)-1]
	}
	return b, nil
}

func (medium) Probe(path, _, _ string) (files.Facts, error) {
	f, err := os.Open(path)
	if err != nil {
		return files.Facts{}, &files.ProbeError{What: "text", Err: err}
	}
	defer func() { _ = f.Close() }()
	var t Text
	sc := bufio.NewScanner(f)
	for t.Author == "" && sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "":
		case t.Title == "":
			t.Title = line
		case strings.HasPrefix(line, "by "):
			t.Author = strings.TrimSpace(strings.TrimPrefix(line, "by "))
		}
	}
	return files.Facts{Ext: t}, nil
}

func (medium) Placeholder() files.Facts { return files.Facts{Ext: Text{}} }

func (medium) WriteFacts(tx *sql.Tx, imageID int64, f files.Facts, _ bool) error {
	t, _ := f.Ext.(Text)
	_, err := tx.Exec(`UPDATE images SET title = ?, author = ? WHERE id = ?`, t.Title, t.Author, imageID)
	return err
}

func (medium) Derive(files.Handle, string, int64, string, string, bool) *int64 { return nil }
func (medium) OnBytesReplaced(*sql.Tx, int64, bool, files.Facts) error         { return nil }
func (m medium) OnReplaced(tx *sql.Tx, id int64, _, f files.Facts) error {
	return m.WriteFacts(tx, id, f, false)
}
func (medium) ImageExt(f files.Facts, _ *int64) any { t, _ := f.Ext.(Text); return t }
func (medium) Derived(*item.Image) *int64           { return nil }

func (medium) NameTokens() []files.NameToken {
	return []files.NameToken{
		{Name: "title", Column: "title", Format: text},
		{Name: "author", Column: "author", Format: text},
		{Name: "sender"},
	}
}

func text(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	}
	return ""
}

func copyProvenance(_, dst files.Handle, _, dstID int64, note, _ string, isFav int) error {
	_, err := dst.DB.Write.Exec(`UPDATE images SET note = ?, is_favorited = ? WHERE id = ?`, note, isFav, dstID)
	return err
}
