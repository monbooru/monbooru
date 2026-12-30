package picture

import (
	"context"
	"database/sql"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/moncore/logx"
)

const colorSampleSide = 48

// ColorBucketFromThumb reads the standard thumbnail and returns its dominant
// palette bucket. ok is false when the thumbnail has no pixels to sample.
func ColorBucketFromThumb(path string) (bucket int, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false, fmt.Errorf("open thumbnail: %w", err)
	}
	defer func() { _ = f.Close() }()
	img, err := jpeg.Decode(f)
	if err != nil {
		return 0, false, fmt.Errorf("decode thumbnail: %w", err)
	}
	bucket, ok = colorBucketOfImage(img)
	return bucket, ok, nil
}

func colorBucketOfImage(img image.Image) (int, bool) {
	b := img.Bounds()
	if b.Empty() {
		return 0, false
	}
	step := max(1, max(b.Dx(), b.Dy())/colorSampleSide)
	var counts [item.ColorNeutral + 1]int
	total := 0
	for y := b.Min.Y; y < b.Max.Y; y += step {
		for x := b.Min.X; x < b.Max.X; x += step {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			if c.A == 0 {
				continue
			}
			counts[colorBucketForRGB(c.R, c.G, c.B)]++
			total++
		}
	}
	if total == 0 {
		return 0, false
	}
	best := 0
	for i := 1; i < len(counts); i++ {
		if counts[i] > counts[best] {
			best = i
		}
	}
	return best, true
}

func colorBucketForRGB(r, g, b uint8) int {
	rf, gf, bf := float64(r)/255, float64(g)/255, float64(b)/255
	maxc, minc := max(rf, gf, bf), min(rf, gf, bf)
	value := maxc
	saturation := 0.0
	if maxc > 0 {
		saturation = (maxc - minc) / maxc
	}
	if saturation < 0.18 || value < 0.12 {
		return item.ColorNeutral
	}
	delta := maxc - minc
	hue := 0.0
	switch maxc {
	case rf:
		hue = 60 * math.Mod((gf-bf)/delta, 6)
	case gf:
		hue = 60 * ((bf-rf)/delta + 2)
	case bf:
		hue = 60 * ((rf-gf)/delta + 4)
	}
	if hue < 0 {
		hue += 360
	}
	if hue >= 15 && hue < 55 && value < 0.55 && saturation > 0.2 {
		return item.ColorBrown
	}
	if value > 0.72 && saturation < 0.55 && (hue >= 300 || hue < 15) {
		return item.ColorPink
	}
	switch {
	case hue >= 345 || hue < 15:
		return item.ColorRed
	case hue < 45:
		return item.ColorOrange
	case hue < 70:
		return item.ColorYellow
	case hue < 165:
		return item.ColorGreen
	case hue < 200:
		return item.ColorCyan
	case hue < 250:
		return item.ColorBlue
	case hue < 310:
		return item.ColorPurple
	case hue < 345:
		return item.ColorPink
	default:
		return item.ColorRed
	}
}

// RecomputeAndStoreColor derives the colour bucket from the standard thumbnail
// and stores it on the image. A thumbnail with no pixels clears the value.
func RecomputeAndStoreColor(ctx context.Context, database *db.DB, imageID int64, thumbnailsPath string) (bool, error) {
	bucket, ok, err := ColorBucketFromThumb(ThumbnailPath(thumbnailsPath, imageID))
	if err != nil {
		return false, err
	}
	var result sql.Result
	if ok {
		result, err = database.Write.ExecContext(ctx, `UPDATE images SET color_bucket = ? WHERE id = ?`, bucket, imageID)
	} else {
		result, err = database.Write.ExecContext(ctx, `UPDATE images SET color_bucket = NULL WHERE id = ?`, imageID)
	}
	if err != nil {
		return false, fmt.Errorf("update color bucket: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("color bucket rows: %w", err)
	}
	return n > 0, nil
}

// ColorsPending counts images whose colour has not been derived.
func ColorsPending(database *db.DB) (int, error) {
	var n int
	err := database.Read.QueryRow(`SELECT COUNT(*) FROM images WHERE color_bucket IS NULL`).Scan(&n)
	return n, err
}

// BackfillColors derives colour buckets for images that do not have one yet.
// It reads only thumbnails and keeps small batches so a large library does not
// become a request-time or all-at-once operation.
func BackfillColors(ctx context.Context, database *db.DB, thumbnailsPath string, onUpdated func()) (processed, updated int, err error) {
	const batchSize = 500
	var after int64
	for {
		if ctx.Err() != nil {
			return processed, updated, ctx.Err()
		}
		type pendingImage struct{ id int64 }
		rows, err := db.QueryAll(database.Read, db.ScanRow(func(p *pendingImage) []any {
			return []any{&p.id}
		}), `SELECT id FROM images WHERE color_bucket IS NULL AND id > ? ORDER BY id LIMIT ?`, after, batchSize)
		if err != nil {
			return processed, updated, err
		}
		if len(rows) == 0 {
			return processed, updated, nil
		}
		batchUpdated := 0
		for _, row := range rows {
			if ctx.Err() != nil {
				return processed, updated, ctx.Err()
			}
			after = row.id
			processed++
			changed, err := RecomputeAndStoreColor(ctx, database, row.id, thumbnailsPath)
			if err != nil {
				logx.Debugf("color backfill image %d: %v", row.id, err)
				continue
			}
			if changed {
				updated++
				batchUpdated++
			}
		}
		if batchUpdated > 0 && onUpdated != nil {
			onUpdated()
		}
		if len(rows) < batchSize {
			return processed, updated, nil
		}
	}
}
