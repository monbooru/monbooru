package picture

import (
	"context"
	"database/sql"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/item"
)

func TestColorBucketForRGB_Palette(t *testing.T) {
	for _, tc := range []struct {
		name    string
		r, g, b uint8
		want    int
	}{
		{"red", 255, 0, 0, item.ColorRed},
		{"orange", 255, 165, 0, item.ColorOrange},
		{"brown", 139, 69, 19, item.ColorBrown},
		{"yellow", 255, 255, 0, item.ColorYellow},
		{"green", 0, 255, 0, item.ColorGreen},
		{"cyan", 0, 255, 255, item.ColorCyan},
		{"blue", 0, 0, 255, item.ColorBlue},
		{"purple", 128, 0, 128, item.ColorPurple},
		{"pink", 255, 192, 203, item.ColorPink},
		{"grey", 128, 128, 128, item.ColorNeutral},
		{"black", 5, 5, 5, item.ColorNeutral},
		{"white", 250, 250, 250, item.ColorNeutral},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := colorBucketForRGB(tc.r, tc.g, tc.b); got != tc.want {
				t.Errorf("colorBucketForRGB(%d,%d,%d) = %d, want %d", tc.r, tc.g, tc.b, got, tc.want)
			}
		})
	}
}

func TestColorBucketOfImage_SkipsTransparentPixels(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := 10; y < 30; y++ {
		for x := 10; x < 30; x++ {
			img.SetNRGBA(x, y, color.NRGBA{0, 0, 255, 255})
		}
	}
	if got, ok := colorBucketOfImage(img); !ok || got != item.ColorBlue {
		t.Errorf("transparent image = bucket %d, ok=%v; want blue", got, ok)
	}
	if _, ok := colorBucketOfImage(image.NewNRGBA(image.Rect(0, 0, 0, 0))); ok {
		t.Error("empty image had a colour")
	}
}

func colorAt(t *testing.T, database *db.DB, id int64) sql.NullInt64 {
	t.Helper()
	var bucket sql.NullInt64
	if err := database.Read.QueryRow(`SELECT color_bucket FROM images WHERE id = ?`, id).Scan(&bucket); err != nil {
		t.Fatalf("color bucket of %d: %v", id, err)
	}
	return bucket
}

func TestColor_IngestBackfillAndReplace(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	path := filepath.Join(galleryDir, "red.png")
	mustWriteFile(t, path, solidPNG(t, 40, 40, [3]uint8{255, 0, 0}), 0o644)
	rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, path, "")
	if got := colorAt(t, database, rec.ID); !got.Valid || got.Int64 != item.ColorRed {
		t.Fatalf("ingest colour = %v, want red", got)
	}

	mustExec(t, database.Write, `UPDATE images SET color_bucket = NULL WHERE id = ?`, rec.ID)
	pending, err := ColorsPending(database)
	if err != nil || pending != 1 {
		t.Fatalf("pending colours = %d, %v; want 1", pending, err)
	}
	processed, updated, err := BackfillColors(context.Background(), database, env.thumbnailsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 || updated != 1 {
		t.Errorf("backfill processed/updated = %d/%d, want 1/1", processed, updated)
	}
	if got := colorAt(t, database, rec.ID); !got.Valid || got.Int64 != item.ColorRed {
		t.Errorf("backfilled colour = %v, want red", got)
	}

	staged := filepath.Join(t.TempDir(), "blue.png")
	mustWriteFile(t, staged, solidPNG(t, 40, 40, [3]uint8{0, 0, 255}), 0o644)
	sha, sum := mustDigests(t, staged)
	if _, err := files.ApplyReplacedFile(boundHandle(database, env.boundary(), env.thumbnailsPath), rec.ID, staged, sha, sum, "png"); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got := colorAt(t, database, rec.ID); !got.Valid || got.Int64 != item.ColorBlue {
		t.Errorf("replaced colour = %v, want blue", got)
	}
}

func TestColor_MissingThumbnailStaysUnknown(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	path := filepath.Join(galleryDir, "red.png")
	mustWriteFile(t, path, solidPNG(t, 40, 40, [3]uint8{255, 0, 0}), 0o644)
	rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, path, "")
	mustExec(t, database.Write, `UPDATE images SET color_bucket = NULL WHERE id = ?`, rec.ID)
	if err := os.Remove(ThumbnailPath(env.thumbnailsPath, rec.ID)); err != nil {
		t.Fatal(err)
	}
	processed, updated, err := BackfillColors(context.Background(), database, env.thumbnailsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 || updated != 0 {
		t.Errorf("missing-thumbnail backfill = %d processed, %d updated; want 1/0", processed, updated)
	}
	if got := colorAt(t, database, rec.ID); got.Valid {
		t.Errorf("missing thumbnail got colour %d, want unknown", got.Int64)
	}
}

func TestColor_VideoPosterAndCBZCover(t *testing.T) {
	t.Run("video", func(t *testing.T) {
		database, env, galleryDir := setupSyncTest(t)
		path := filepath.Join(galleryDir, "clip.mp4")
		generateTinyMP4(t, path)
		rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, path, "")
		if got := colorAt(t, database, rec.ID); !got.Valid || got.Int64 != item.ColorNeutral {
			t.Errorf("video poster colour = %v, want neutral", got)
		}
	})

	t.Run("cbz", func(t *testing.T) {
		database, env, galleryDir := setupSyncTest(t)
		path := writeTestZip(t, galleryDir, "red.cbz", map[string][]byte{
			"01.png": solidPNG(t, 40, 40, [3]uint8{255, 0, 0}),
		})
		rec, _ := mustIngest(t, database, galleryDir, env.thumbnailsPath, path, "")
		if got := colorAt(t, database, rec.ID); !got.Valid || got.Int64 != item.ColorRed {
			t.Errorf("CBZ cover colour = %v, want red", got)
		}
	})
}
