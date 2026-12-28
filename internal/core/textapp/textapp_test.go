package textapp_test

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/galleryio"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/monbooru/internal/core/textapp"
)

func TestMain(m *testing.M) {
	textapp.Wire()
	os.Exit(m.Run())
}

func TestATextLibraryAddsTagsSearchesCollectsAndDeletes(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	texts := filepath.Join(root, "texts")
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(texts, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(texts, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tale.txt", "A Tale\nby Alice\n\nOnce upon a time.\n")
	write("notes/notes.txt", "Field Notes\n\nby Bob\nRain all day.\n")
	write("untitled.txt", "Nothing to say\n")
	write("blob.bin", "\x00\x01\x02")

	data := filepath.Join(root, "data", "texts")
	cx, err := gallery.Open(gallery.GalleryEntry{Name: "texts", GalleryPath: texts,
		DBPath: filepath.Join(data, textapp.Name+".db"), ThumbnailsPath: filepath.Join(data, "thumbnails")})
	if err != nil {
		t.Fatal(err)
	}
	defer cx.Close()

	res, err := cx.Sync(ctx, 0, files.Naming{}, func(int, int, string) {}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 3 {
		t.Fatalf("sync added %d files, want the 3 texts", res.Added)
	}
	byName := map[string]item.Image{}
	for _, img := range find(t, cx, "") {
		byName[filepath.Base(img.CanonicalPath)] = img
	}
	for name, want := range map[string]textapp.Text{
		"tale.txt":     {Title: "A Tale", Author: "Alice"},
		"notes.txt":    {Title: "Field Notes", Author: "Bob"},
		"untitled.txt": {Title: "Nothing to say"},
	} {
		img, ok := byName[name]
		if !ok || img.FileType != "txt" || textapp.TextOf(img) != want {
			t.Errorf("%s: read as %+v (%q), want %+v", name, textapp.TextOf(img), img.FileType, want)
		}
	}
	tale, notes := byName["tale.txt"].ID, byName["notes.txt"].ID

	fable, err := cx.TagSvc.GetOrCreateTag("fable", cx.GeneralCategoryID)
	if err != nil {
		t.Fatal(err)
	}
	if err := cx.TagSvc.AddTagToImage(tale, fable.ID, false, nil); err != nil {
		t.Fatal(err)
	}
	rating, _, err := tags.CategoryIDByName(cx.DB, "rating")
	if err != nil {
		t.Fatal(err)
	}
	older, err := cx.TagSvc.GetOrCreateTag("older", rating)
	if err != nil {
		t.Fatal(err)
	}
	if err := cx.TagSvc.AddTagToImage(notes, older.ID, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := collections.AddCollectionMembership(cx.DB, tale, "shelf", nil); err != nil {
		t.Fatal(err)
	}
	if err := collections.AddCollectionMembership(cx.DB, notes, "shelf", nil); err != nil {
		t.Fatal(err)
	}
	cx.InvalidateCaches()

	for q, want := range map[string][]int64{
		"fable":                 {tale},
		"author:bob":            {notes},
		"-fable author:alice":   nil,
		"rating:older":          {notes},
		"collection:shelf":      {tale, notes},
		"type:text mime:txt":    {tale, notes, byName["untitled.txt"].ID},
		"folder:notes":          {notes},
		"fable collection:none": nil,
	} {
		if got := ids(find(t, cx, q)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
			t.Errorf("%q found %v, want %v", q, got, want)
		}
	}

	del, err := cx.DeleteImages(ctx, []int64{notes}, gallery.DeleteOptions{}, nil)
	if err != nil || len(del.Deleted) != 1 {
		t.Fatalf("delete: %+v, %v", del, err)
	}
	if _, err := os.Stat(filepath.Join(texts, "notes", "notes.txt")); !os.IsNotExist(err) {
		t.Errorf("the deleted text is still on disk: %v", err)
	}
	if got := ids(find(t, cx, "collection:shelf")); !slices.Equal(got, []int64{tale}) {
		t.Errorf("the shelf holds %v after the delete, want %v", got, []int64{tale})
	}
}

func find(t *testing.T, cx *gallery.Gallery, q string) []item.Image {
	t.Helper()
	res, err := search.Execute(context.Background(), cx.Source(), search.Query{Expr: search.Parse(q), Page: 1, Limit: 50})
	if err != nil {
		t.Fatalf("%q: %v", q, err)
	}
	return res.Results
}

func ids(imgs []item.Image) []int64 {
	var out []int64
	for _, img := range imgs {
		out = append(out, img.ID)
	}
	slices.Sort(out)
	return out
}

func openTexts(t *testing.T, root, name string, texts map[string]string) *gallery.Gallery {
	t.Helper()
	entry := textEntry(root, name)
	for file, body := range texts {
		if err := os.WriteFile(filepath.Join(entry.GalleryPath, file), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cx, err := gallery.Open(entry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cx.Close)
	if _, err := cx.Sync(context.Background(), 0, files.Naming{}, func(int, int, string) {}, func() {}); err != nil {
		t.Fatal(err)
	}
	return cx
}

func textEntry(root, name string) gallery.GalleryEntry {
	folder := filepath.Join(root, name)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		panic(err)
	}
	data := filepath.Join(root, "data", name)
	return gallery.GalleryEntry{Name: name, GalleryPath: folder,
		DBPath: filepath.Join(data, textapp.Name+".db"), ThumbnailsPath: filepath.Join(data, "thumbnails")}
}

func texts(t *testing.T, cx *gallery.Gallery) map[string]textapp.Text {
	t.Helper()
	out := map[string]textapp.Text{}
	for _, img := range find(t, cx, "") {
		out[filepath.Base(img.CanonicalPath)] = textapp.TextOf(img)
	}
	return out
}

func TestAnExportKeepsTheTitlesAndAuthorsOnImport(t *testing.T) {
	root := t.TempDir()
	src := openTexts(t, root, "src", map[string]string{"tale.txt": "A Tale\nby Alice\n", "notes.txt": "Field Notes\nby Bob\n"})
	var doc bytes.Buffer
	if err := galleryio.ExportGalleryJSON(src.Handle, &doc, nil); err != nil {
		t.Fatal(err)
	}
	dst := openTexts(t, root, "dst", nil)
	if err := galleryio.LoadExportStream(dst.DB, &doc); err != nil {
		t.Fatal(err)
	}
	dst.InvalidateCaches()
	want := map[string]textapp.Text{"tale.txt": {Title: "A Tale", Author: "Alice"}, "notes.txt": {Title: "Field Notes", Author: "Bob"}}
	if got := texts(t, dst); !maps.Equal(got, want) {
		t.Errorf("imported %v, want %v", got, want)
	}
}

func TestATransferKeepsTheTitleTheAuthorAndTheNote(t *testing.T) {
	root := t.TempDir()
	src := openTexts(t, root, "src", map[string]string{"tale.txt": "A Tale\nby Alice\n"})
	dst := openTexts(t, root, "dst", nil)
	tale := find(t, src, "")[0]
	if _, err := src.DB.Write.Exec(`UPDATE images SET note = 'kept', is_favorited = 1 WHERE id = ?`, tale.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := galleryio.TransferOneImage(src, dst, tale.ID, true); err != nil {
		t.Fatal(err)
	}
	got := find(t, dst, "")
	if len(got) != 1 || textapp.TextOf(got[0]) != (textapp.Text{Title: "A Tale", Author: "Alice"}) || got[0].Note != "kept" || !got[0].IsFavorited {
		t.Fatalf("transferred %+v, want A Tale by Alice, noted and a favorite", got)
	}
	if left := find(t, src, ""); len(left) != 0 {
		t.Errorf("the source still holds %d texts after the move", len(left))
	}
}

func TestTextsSharingTheirTagsArePaired(t *testing.T) {
	cx := openTexts(t, t.TempDir(), "texts", map[string]string{"a.txt": "One\n", "b.txt": "Two\n", "c.txt": "Three\n"})
	byName := map[string]int64{}
	for _, img := range find(t, cx, "") {
		byName[filepath.Base(img.CanonicalPath)] = img.ID
	}
	for i := range relations.TagPairMinShared + 2 {
		tag, err := cx.TagSvc.GetOrCreateTag(fmt.Sprintf("theme_%d", i), cx.GeneralCategoryID)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"a.txt", "b.txt"} {
			if err := cx.TagSvc.AddTagToImage(byName[name], tag.ID, false, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	added, err := relations.FindTagPairs(context.Background(), cx.DB, 3, 0.5, nil)
	if err != nil {
		t.Fatal(err)
	}
	var a, b int64
	if err := cx.DB.Read.QueryRow(`SELECT a_image_id, b_image_id FROM potential_relation_pairs`).Scan(&a, &b); err != nil || added != 1 {
		t.Fatalf("added %d pairs (%v)", added, err)
	}
	if lo, hi := relations.CanonicalPair(byName["a.txt"], byName["b.txt"]); a != lo || b != hi {
		t.Errorf("paired %d and %d, want a.txt and b.txt", a, b)
	}
}

type passHost struct{ plan schedule.SchedulePlan }

func (h passHost) View() (schedule.SchedulePlan, []string) { return h.plan, []string{"texts"} }
func (passHost) MaxFileSizeMB() int                        { return 0 }
func (passHost) Naming(string) files.Naming                { return files.Naming{} }
func (passHost) MemoryMark() func(string)                  { return func(string) {} }
func (passHost) PhaseLabel(action string) string           { return action }
func (passHost) RunPhase(context.Context, string, string, string, func(int, int, string)) error {
	return nil
}

type setHost struct{}

func (setHost) Layout() gallery.Layout                       { return gallery.Layout{} }
func (setHost) Background(string) gallery.Background         { return gallery.Background{} }
func (setHost) DefaultGallery() string                       { return "texts" }
func (setHost) Added(gallery.GalleryEntry) error             { return nil }
func (setHost) Removed(string) error                         { return nil }
func (setHost) Repointed(string, string) error               { return nil }
func (setHost) Renamed(string, string, string, string) error { return nil }

func TestTheNightlyPassSyncsATextLibrary(t *testing.T) {
	root := t.TempDir()
	entry := textEntry(root, "texts")
	jm := jobs.NewManager()
	set, err := gallery.OpenSet(setHost{}, jm, []gallery.GalleryEntry{entry}, "texts")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { set.Get("texts").Close() })
	if err := os.WriteFile(filepath.Join(entry.GalleryPath, "late.txt"), []byte("Late Arrival\nby Carol\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := schedule.SchedulePlan{Time: "01:00", Mode: schedule.ScheduleAtTime,
		Actions: []string{schedule.ActionSyncGallery, schedule.ActionRemoveOrphans},
		On:      []string{schedule.ActionSyncGallery, schedule.ActionRemoveOrphans}}
	s := schedule.New(set, jm, passHost{plan: plan}, filepath.Join(root, "state.toml"), nil)
	if !s.RunNow() {
		t.Fatal("the pass did not run")
	}
	if st := s.Status(); st.LastRun.IsZero() || st.LastInfo != "OK" {
		t.Errorf("the pass recorded %v %q, want a run that went OK", st.LastRun, st.LastInfo)
	}
	if got := texts(t, set.Get("texts")); got["late.txt"] != (textapp.Text{Title: "Late Arrival", Author: "Carol"}) {
		t.Errorf("the pass synced %v, want late.txt by Carol", got)
	}
	if _, err := os.Stat(entry.ThumbnailsPath); !os.IsNotExist(err) {
		t.Errorf("a medium that draws nothing got a thumbnails folder: %v", err)
	}
}
