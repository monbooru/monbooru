package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
)

func postServerImport(t *testing.T, srv *Server, path string, fields map[string]string) string {
	t.Helper()
	fields["_csrf"] = srv.Sessions.CSRFToken("anon")
	body, ct := buildMultipart(t, fields, "file", "", nil)
	w := postMultipart(t, srv, path, body, ct)
	if !srv.jobs.WaitIdle(30 * time.Second) {
		t.Fatal("the import did not end")
	}
	return w.Body.String()
}

func TestImportFolder_ReplacesAndMergesWithoutAnUpload(t *testing.T) {
	for _, format := range []string{"zip", "db", "json"} {
		t.Run(format, func(t *testing.T) {
			srv := newMultiGalleryServer(t)
			writeImportedImage(t, srv, "stock")
			p := filepath.Join(srv.importDir(), "backup."+format)
			mustWriteFile(t, p, mustExport(t, srv, "stock", format).Bytes(), 0o644)
			before, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}

			wantIn(t, do(srv, "GET", "/internal/import-files").Body.String(), `value="backup.`+format+`"`)
			wantIn(t, postServerImport(t, srv, "/settings/galleries/stock/import", map[string]string{"mode": "merge", "server_file": "backup." + format}), "merged: 0 images added")
			wantIn(t, postServerImport(t, srv, "/settings/galleries/stock/import", map[string]string{"mode": "replace", "confirm_name": "stock", "server_file": "backup." + format}), "imported and now active")

			if after, err := os.ReadFile(p); err != nil || string(after) != string(before) {
				t.Errorf("the import changed the file it read (%v)", err)
			}
			entries, err := os.ReadDir(srv.importDir())
			if err != nil || len(entries) != 1 {
				t.Errorf("import folder holds %v (%v), want the file alone", entries, err)
			}
		})
	}
}

func TestImportFolder_AddsAGalleryFromIt(t *testing.T) {
	srv := newMultiGalleryServer(t)
	writeImportedImage(t, srv, "stock")
	mustWriteFile(t, filepath.Join(srv.importDir(), "backup.zip"), mustExport(t, srv, "stock", "zip").Bytes(), 0o644)
	dir := filepath.Join(t.TempDir(), "fresh")
	mustMkdirAll(t, dir, 0o755)

	wantIn(t, postServerImport(t, srv, "/settings/galleries", map[string]string{"name": "fresh", "gallery_path": dir, "server_file": "backup.zip"}), "added and imported")

	if _, err := os.Stat(filepath.Join(dir, "one.png")); err != nil {
		t.Errorf("the archive's file was not extracted: %v", err)
	}
}

func TestImportFolder_OffersOnlyItsOwnFiles(t *testing.T) {
	srv := newMultiGalleryServer(t)
	dir := srv.importDir()
	secret := filepath.Join(filepath.Dir(dir), "secret.zip")
	mustWriteFile(t, secret, []byte("x"), 0o644)
	mustWriteFile(t, filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)
	mustMkdirAll(t, filepath.Join(dir, "folder.zip"), 0o755)
	if err := os.Symlink(secret, filepath.Join(dir, "link.zip")); err != nil {
		t.Skip(err)
	}

	listed := do(srv, "GET", "/internal/import-files").Body.String()
	if strings.Contains(listed, "<option") || !strings.Contains(listed, dir) {
		t.Errorf("listing = %q, want the folder named and no file", listed)
	}
	for _, name := range []string{"../secret.zip", secret, "link.zip", "folder.zip", "gone.zip"} {
		got := postServerImport(t, srv, "/settings/galleries/stock/import", map[string]string{"mode": "merge", "server_file": name})
		wantIn(t, got, "is not in the import folder")
	}
}

func TestImportFolder_StaysOffAGalleryOfThatName(t *testing.T) {
	srv := newMultiGalleryServer(t)
	if err := srv.addGallery("import", t.TempDir()); err == nil || !strings.Contains(err.Error(), "import folder") {
		t.Errorf("adding a gallery named import: err = %v, want it refused", err)
	}
	if err := srv.renameGallery("stock", "import"); err == nil {
		t.Error("a gallery was renamed onto the import folder")
	}

	taken := newTestServerWith(t, false, func(c *config.Config) {
		g := filepath.Join(filepath.Dir(c.Paths.DataPath), "g2")
		mustMkdirAll(t, g, 0o755)
		c.Galleries = append(c.Galleries, config.Gallery{GalleryEntry: gallery.GalleryEntry{Name: "import", GalleryPath: g,
			DBPath:         filepath.Join(c.Paths.DataPath, "import", "monbooru.db"),
			ThumbnailsPath: filepath.Join(c.Paths.DataPath, "import", "thumbnails")}})
	})
	if dir := taken.importDir(); dir != "" {
		t.Errorf("import folder = %q beside a gallery named import, want none", dir)
	}
	if got := do(taken, "GET", "/internal/import-files").Body.String(); strings.Contains(got, "monbooru.db") {
		t.Errorf("the gallery's own database is offered: %q", got)
	}
}
