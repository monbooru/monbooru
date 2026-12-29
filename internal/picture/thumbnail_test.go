package picture

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/color/palette"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/models"
)

func createTestJPEG(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	path := filepath.Join(dir, name)
	f := mustCreate(t, path)
	defer func() { _ = f.Close() }()
	if err := jpeg.Encode(f, img, nil); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGenerate_JPEG(t *testing.T) {
	dir := t.TempDir()
	srcPath := createTestJPEG(t, dir, "test.jpg", 600, 400)

	dstDir := filepath.Join(dir, "thumbs")
	if err := generate(srcPath, dstDir, 1, "jpeg"); err != nil {
		t.Fatal(err)
	}

	dstPath := ThumbnailPath(dstDir, 1)
	if _, err := os.Stat(dstPath); err != nil {
		t.Errorf("thumbnail not created: %v", err)
	}

	if w, h := imageSize(t, dstPath, "jpeg"); w > 300 || h > 300 {
		t.Errorf("thumbnail too large: %dx%d", w, h)
	}
}

func TestGenerate_PNG(t *testing.T) {
	dir := t.TempDir()
	srcPath := createTestPNGFileSize(t, dir, "test.png", 200, 200)

	dstDir := filepath.Join(dir, "thumbs")
	if err := generate(srcPath, dstDir, 2, "png"); err != nil {
		t.Fatal(err)
	}

	dstPath := ThumbnailPath(dstDir, 2)
	if _, err := os.Stat(dstPath); err != nil {
		t.Errorf("thumbnail not created: %v", err)
	}
}

func TestGenerate_SmallImage_NoUpscale(t *testing.T) {
	dir := t.TempDir()
	srcPath := createTestJPEG(t, dir, "small.jpg", 100, 80)

	dstDir := filepath.Join(dir, "thumbs")
	if err := generate(srcPath, dstDir, 3, "jpeg"); err != nil {
		t.Fatalf("generate: %v", err)
	}

	if w, h := imageSize(t, ThumbnailPath(dstDir, 3), "jpeg"); w != 100 || h != 80 {
		t.Errorf("small image dimensions changed: %dx%d (want 100x80)", w, h)
	}
}

func TestHoverPath(t *testing.T) {
	got := hoverPath("/thumbs", 42)
	want := "/thumbs/42_hover.webp"
	if got != want {
		t.Errorf("hoverPath = %q, want %q", got, want)
	}
}

func createTestGIF(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, w, h), palette.Plan9)
	path := filepath.Join(dir, name)
	f := mustCreate(t, path)
	defer func() { _ = f.Close() }()
	if err := gif.Encode(f, img, nil); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGenerate_GIF(t *testing.T) {
	dir := t.TempDir()
	srcPath := createTestGIF(t, dir, "test.gif", 500, 200)

	dstDir := filepath.Join(dir, "thumbs")
	if err := generate(srcPath, dstDir, 1, "gif"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ThumbnailPath(dstDir, 1)); err != nil {
		t.Errorf("thumbnail not created: %v", err)
	}
}

func TestGenerate_GIF_HonoursDecodeCap(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "huge.gif")
	header := []byte("GIF89a\xff\xff\xff\xff\x80\x00\x00\x00\x00\x00\xff\xff\xff;")
	mustWriteFile(t, srcPath, header, 0o644)

	err := generate(srcPath, filepath.Join(dir, "thumbs"), 1, "gif")
	if err == nil {
		t.Fatal("a 65535x65535 GIF must be refused, not decoded")
	}
	if !strings.Contains(err.Error(), "decode cap") {
		t.Errorf("want the decode-cap refusal, got %v", err)
	}
}

func pngHeader(w, h int, bitDepth, colorType byte) []byte {
	ihdr := []byte("IHDR")
	ihdr = binary.BigEndian.AppendUint32(ihdr, uint32(w))
	ihdr = binary.BigEndian.AppendUint32(ihdr, uint32(h))
	ihdr = append(ihdr, bitDepth, colorType, 0, 0, 0)

	var buf bytes.Buffer
	buf.WriteString("\x89PNG\r\n\x1a\n")
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(ihdr)-4))
	buf.Write(ihdr)
	_ = binary.Write(&buf, binary.BigEndian, crc32.ChecksumIEEE(ihdr))
	return buf.Bytes()
}

func TestDecodeImageWithCap_BudgetsBytesNotPixels(t *testing.T) {
	const w, h = 25954, 25910

	if _, err := DecodeImageWithCap(bytes.NewReader(pngHeader(w, h, 8, 0))); err != nil &&
		strings.Contains(err.Error(), "decode cap") {
		t.Errorf("greyscale %dx%d must clear the budget, got %v", w, h, err)
	}

	_, err := DecodeImageWithCap(bytes.NewReader(pngHeader(w, h, 16, 6)))
	if err == nil || !strings.Contains(err.Error(), "decode cap") {
		t.Errorf("16-bit RGBA %dx%d must be refused, got %v", w, h, err)
	}
}

func TestDecodedBytes_TracksTheColourModel(t *testing.T) {
	const w, h = 3000, 2000

	if got := decodedBytes(image.NewGray(image.Rect(0, 0, w, h))); got >= largeDecodeBytes {
		t.Errorf("greyscale %dx%d = %d bytes, must stay under the release threshold", w, h, got)
	}
	if got := decodedBytes(image.NewNRGBA64(image.Rect(0, 0, w, h))); got < largeDecodeBytes {
		t.Errorf("16-bit RGBA %dx%d = %d bytes, must reach the release threshold", w, h, got)
	}
}

const animatedWebP1x1 = "UklGRlIAAABXRUJQVlA4WAoAAAASAAAAAAAAAAAAQU5JTQYAAAD/////AABBTk1GJgAAAAAAAAAAAAAAAAAAAGQAAABWUDhMDQAAAC8AAAAQBxAREYiI/gcA"

func animatedWebPFrames(t *testing.T, frames int) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(animatedWebP1x1)
	if err != nil {
		t.Fatal(err)
	}
	anmf := slices.Clone(b[len(b)-46:])
	for range frames - 1 {
		b = append(b, anmf...)
	}
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	return b
}

func TestDecodeImageWithCap_AnimatedWebP(t *testing.T) {
	for _, frames := range []int{1, 2} {
		img, err := DecodeImageWithCap(bytes.NewReader(animatedWebPFrames(t, frames)))
		if err != nil {
			t.Errorf("%d frame(s): %v", frames, err)
			continue
		}
		if img.Bounds() != image.Rect(0, 0, 1, 1) {
			t.Errorf("%d frame(s): bounds %v, want the 1x1 canvas", frames, img.Bounds())
		}
	}
}

func TestDecodeImageWithCap_AnimatedWebPPlacesItsFrame(t *testing.T) {
	if !FFmpegAvailable() {
		t.Skip("ffmpeg not available")
	}

	dir := t.TempDir()
	red := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for i := range red.Pix {
		red.Pix[i] = []byte{255, 0, 0, 255}[i%4]
	}
	var src bytes.Buffer
	if err := jpeg.Encode(&src, red, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(dir, "red.jpg"), src.Bytes(), 0o644)
	out := filepath.Join(dir, "red.webp")
	cmd := fixtureFFmpeg("-y", "-loglevel", "quiet", "-i", filepath.Join(dir, "red.jpg"),
		"-frames:v", "1", "-c:v", "libwebp", "-lossless", "1", "--", out)
	if err := cmd.Run(); err != nil {
		t.Skipf("ffmpeg cannot encode libwebp: %v", err)
	}
	still := mustReadFile(t, out)
	vp8l := still[12:]

	var anim bytes.Buffer
	anim.WriteString("RIFF\x00\x00\x00\x00WEBP")
	anim.Write([]byte{'V', 'P', '8', 'X', 10, 0, 0, 0, 0x12, 0, 0, 0, 3, 0, 0, 3, 0, 0})
	anmf := []byte{'A', 'N', 'M', 'F', 0, 0, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 100, 0, 0, 0}
	binary.LittleEndian.PutUint32(anmf[4:], uint32(16+len(vp8l)))
	anim.Write(anmf)
	anim.Write(vp8l)
	b := anim.Bytes()
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))

	img, err := DecodeImageWithCap(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 4, 4) {
		t.Fatalf("bounds %v, want the 4x4 canvas", img.Bounds())
	}
	if r, _, _, a := img.At(3, 3).RGBA(); a>>8 != 255 || r>>8 < 200 {
		t.Errorf("(3,3) = r%d a%d, want the frame's opaque red", r>>8, a>>8)
	}
	if _, _, _, a := img.At(1, 1).RGBA(); a != 0 {
		t.Errorf("(1,1) alpha = %d, want the canvas left transparent outside the frame", a>>8)
	}
}

func TestGenerate_AnimatedWebPThumbnailsFromItsFirstFrame(t *testing.T) {
	src := filepath.Join(t.TempDir(), "anim.webp")
	mustWriteFile(t, src, animatedWebPFrames(t, 2), 0o644)
	thumbs := t.TempDir()
	if err := generate(src, thumbs, 1, "webp"); err != nil {
		t.Fatalf("generate: %v", err)
	}
	if w, h := imageSize(t, ThumbnailPath(thumbs, 1), "jpeg"); w != 1 || h != 1 {
		t.Errorf("thumbnail %dx%d, want 1x1", w, h)
	}
}

func TestDecodeImageWithCap_DrawsASmallGIFFrameOnTheCanvas(t *testing.T) {
	pal := color.Palette{color.Black, color.White}
	frame := image.NewPaletted(image.Rect(80, 80, 120, 100), pal)
	frame.SetColorIndex(80, 80, 1)
	encode := func(w, h int) []byte {
		var buf bytes.Buffer
		if err := gif.EncodeAll(&buf, &gif.GIF{
			Config: image.Config{Width: w, Height: h, ColorModel: pal},
			Image:  []*image.Paletted{frame}, Delay: []int{10},
		}); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	img, err := DecodeImageWithCap(bytes.NewReader(encode(200, 160)))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 200, 160) {
		t.Fatalf("bounds %v, want the 200x160 canvas", img.Bounds())
	}
	if r, _, _, a := img.At(80, 80).RGBA(); r>>8 != 255 || a>>8 != 255 {
		t.Errorf("(80,80) = r%d a%d, want the frame's white corner", r>>8, a>>8)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Errorf("(0,0) alpha = %d, want the canvas left transparent outside the frame", a>>8)
	}

	if _, err := DecodeImageWithCap(bytes.NewReader(encode(50000, 50000))); err == nil || !strings.Contains(err.Error(), "decode cap") {
		t.Errorf("a small frame on a 50000x50000 canvas: err = %v, want it refused by the cap", err)
	}
}

func jpegHeader(sof byte, w, h int, factors ...byte) []byte {
	b := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0}
	b = append(b, 0xFF, sof, 0, byte(8+3*len(factors)), 8, byte(h>>8), byte(h), byte(w>>8), byte(w), byte(len(factors)))
	for i, hv := range factors {
		b = append(b, byte(i+1), hv, byte(min(i, 1)))
	}
	return b
}

func TestDecodeImageWithCap_CountsProgressiveCoefficients(t *testing.T) {
	for _, tc := range []struct {
		name    string
		header  []byte
		refused bool
	}{

		{"progressive 4:4:4", jpegHeader(0xC2, 30000, 30000, 0x11, 0x11, 0x11), true},

		{"progressive 4:2:0", jpegHeader(0xC2, 20000, 20000, 0x22, 0x11, 0x11), true},
		{"baseline 4:2:0", jpegHeader(0xC0, 20000, 20000, 0x22, 0x11, 0x11), false},
		{"progressive 4:4:4 behind a junk byte", behindAPP0(jpegHeader(0xC2, 30000, 30000, 0x11, 0x11, 0x11), 0x00), true},
		{"progressive 4:4:4 behind a stuffed zero", behindAPP0(jpegHeader(0xC2, 30000, 30000, 0x11, 0x11, 0x11), 0xFF, 0x00), true},
		{"progressive 4:4:4 behind a restart marker", behindAPP0(jpegHeader(0xC2, 30000, 30000, 0x11, 0x11, 0x11), 0xFF, 0xD0), true},
	} {
		_, err := DecodeImageWithCap(bytes.NewReader(tc.header))
		capped := err != nil && strings.Contains(err.Error(), "decode cap")
		if capped != tc.refused {
			t.Errorf("%s: err = %v, want refused by the cap: %v", tc.name, err, tc.refused)
		}
	}
}

func TestProgressiveJPEGCoefficientBytes_AZeroSamplingFactorCountsNothing(t *testing.T) {
	for _, hv := range []byte{0x00, 0x01, 0x10} {
		if got := progressiveJPEGCoefficientBytes(jpegHeader(0xC2, 16, 16, hv, 0x11, 0x11)); got != 0 {
			t.Errorf("first component factors %#02x: %d bytes, want 0", hv, got)
		}
	}
}

func behindAPP0(header []byte, between ...byte) []byte {
	return slices.Concat(header[:20], between, header[20:])
}

func TestDecodeImageWithCap_SurvivesAFakeSOF2BehindARestartMarker(t *testing.T) {

	head := slices.Concat(jpegHeader(0xC0, 16, 16, 0x11)[:20],
		[]byte{0xFF, 0xD0, 0x00, 0x0A},
		[]byte{0xFF, 0xE1, 0x00, 0x0A, 0, 0, 0, 0, 0xFF, 0xC2, 0x00, 0x00},
		jpegHeader(0xC0, 16, 16, 0x11)[20:])
	if _, _, err := image.DecodeConfig(bytes.NewReader(head)); err != nil {
		t.Fatalf("the fixture is not a header image/jpeg accepts: %v", err)
	}
	if _, err := DecodeImageWithCap(bytes.NewReader(head)); err == nil {
		t.Error("a header with no image data decoded")
	}
}

func TestDecodeImageWithCap_AnimatedWebPWithAnOversizedFrameChunk(t *testing.T) {
	still := animatedWebPFrames(t, 1)
	anmf := len(still) - 46
	vp8l := anmf + 8 + 16 + 8
	wide := slices.Clone(still)
	dims := binary.LittleEndian.Uint32(wide[vp8l+1:])
	binary.LittleEndian.PutUint32(wide[vp8l+1:], dims&^0x0FFFFFFF|0x3FFF|0x3FFF<<14)
	for _, tc := range []struct {
		name string
		file []byte
	}{
		{"a chunk claiming 1 GiB", slices.Concat(still[:anmf], []byte("ANMF"), binary.LittleEndian.AppendUint32(nil, 1<<30), make([]byte, 24))},
		{"a 16384x16384 frame on a 1x1 canvas", wide},
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := DecodeImageWithCap(bytes.NewReader(tc.file))
		runtime.ReadMemStats(&after)
		if err == nil {
			t.Errorf("%s: decoded", tc.name)
		}
		if grew := after.TotalAlloc - before.TotalAlloc; grew > 8<<20 {
			t.Errorf("%s: allocated %d MiB", tc.name, grew>>20)
		}
	}
}

func TestDecodeImageWithCap_BoundsTheHeaderItKeeps(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{color.Black, color.White})); err != nil {
		t.Fatal(err)
	}
	const ihdrEnd = 33
	page := buf.Bytes()
	chunkHead := func(size uint32) []byte {
		return append(binary.BigEndian.AppendUint32(nil, size), "zzZz"...)
	}

	const kept = 20 << 20
	crc := crc32.NewIEEE()
	_, _ = crc.Write(append([]byte("zzZz"), make([]byte, kept)...))
	large := slices.Concat(page[:ihdrEnd], chunkHead(kept), make([]byte, kept), binary.BigEndian.AppendUint32(nil, crc.Sum32()), page[ihdrEnd:])
	if _, err := DecodeImageWithCap(bytes.NewReader(large)); err != nil {
		t.Errorf("a PNG with 20 MiB before its palette: %v", err)
	}

	endless := io.MultiReader(bytes.NewReader(page[:ihdrEnd]), bytes.NewReader(chunkHead(1<<30)), io.LimitReader(zeros{}, 1<<30))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := DecodeImageWithCap(endless)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Error("a PNG with 1 GiB before its palette decoded")
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 512<<20 {
		t.Errorf("allocated %d MiB", grew>>20)
	}
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) {
	clear(b)
	return len(b), nil
}

func TestPreviewRefusal_NamesAnOversizedProgressiveJPEG(t *testing.T) {
	path := filepath.Join(t.TempDir(), "huge.jpg")
	mustWriteFile(t, path, jpegHeader(0xC2, 20000, 20000, 0x22, 0x11, 0x11), 0o644)
	if got := PreviewRefusal(path, "jpeg"); !strings.Contains(got, "decode cap") {
		t.Errorf("PreviewRefusal = %q, want the decode cap named", got)
	}
}

func TestRebuildThumbnails_WritesEveryPageThumbBeforeReturning(t *testing.T) {
	dir := t.TempDir()
	pages := map[string][]byte{}
	for i := 1; i <= 5; i++ {
		pages[fmt.Sprintf("%02d.png", i)] = solidPNG(t, 16, 16, [3]uint8{uint8(40 * i), 20, 20})
	}
	cbz := writeTestZip(t, dir, "book.cbz", pages)
	thumbs := filepath.Join(t.TempDir(), "thumbnails")

	for len(mangaThumbQueue) < cap(mangaThumbQueue) {
		queueMangaPageThumbs(filepath.Join(dir, "absent.cbz"), dir)
	}

	if err := Rebuild(cbz, thumbs, 7, "cbz"); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	for n := 1; n <= 5; n++ {
		if _, err := os.Stat(mangaPageThumbPath(mangaImageDir(thumbs, 7), n)); err != nil {
			t.Errorf("page %d thumb missing when Rebuild returned: %v", n, err)
		}
	}
}

func gifScreen(w, h byte) []byte {
	b := []byte("GIF89a")
	b = append(b, w, 0, h, 0, 0x80, 0, 0, 0, 0, 0, 255, 255, 255)
	b = append(b, 0x2C, 0, 0, 0, 0, w, 0, h, 0, 0)
	return append(b, 2, 1, 0x2C, 0, 0x3B)
}

func noPixelImages(t *testing.T) map[string][]byte {
	t.Helper()
	jpegOf := func(w, h int) []byte {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	return map[string][]byte{
		"0x0.gif":  gifScreen(0, 0),
		"10x0.gif": gifScreen(10, 0),
		"0x0.jpg":  jpegOf(0, 0),
		"10x0.jpg": jpegOf(10, 0),
	}
}

func TestDecodeImageWithCap_RefusesAnImageWithNoPixels(t *testing.T) {
	for name, data := range noPixelImages(t) {
		if img, err := DecodeImageWithCap(bytes.NewReader(data)); err == nil {
			t.Errorf("%s: decoded to %v", name, img.Bounds())
		}
	}
}

func TestPreviewRefusal_NamesAnImageWithNoPixels(t *testing.T) {
	dir := t.TempDir()
	for name, data := range noPixelImages(t) {
		path := filepath.Join(dir, name)
		mustWriteFile(t, path, data, 0o644)
		if got := PreviewRefusal(path, item.ExtFileType(name)); !strings.Contains(got, "no pixels") {
			t.Errorf("%s: PreviewRefusal = %q, want the empty bitmap named", name, got)
		}
	}
}

func TestIngest_AnImageWithNoPixelsGetsNoSizeThumbnailOrPhash(t *testing.T) {
	for name, data := range noPixelImages(t) {
		database, env, galleryDir := setupSyncTest(t)
		path := filepath.Join(galleryDir, name)
		mustWriteFile(t, path, data, 0o644)
		img, _ := mustIngest(t, database, env.galleryPath, env.thumbnailsPath, path, item.OriginIngest)

		var w, h, phash sql.NullInt64
		if err := database.Read.QueryRow(`SELECT width, height, phash FROM images WHERE id = ?`, img.ID).Scan(&w, &h, &phash); err != nil {
			t.Fatal(err)
		}
		if w.Valid || h.Valid || phash.Valid {
			t.Errorf("%s: width %v, height %v, phash %v, want all NULL", name, w, h, phash)
		}
		if _, err := os.Stat(ThumbnailPath(env.thumbnailsPath, img.ID)); err == nil {
			t.Errorf("%s: a thumbnail was written for an image with no pixels", name)
		}
	}
}

func TestIngest_CBZWithANoPixelCoverGetsNoSize(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	cbz := writeTestZip(t, galleryDir, "vol.cbz", map[string][]byte{
		"01.gif": gifScreen(10, 0),
		"02.png": solidPNG(t, 16, 16, [3]uint8{0, 0, 0}),
	})
	img, _ := mustIngest(t, database, env.galleryPath, env.thumbnailsPath, cbz, item.OriginIngest)
	if models.PictureOf(*img).Width != nil || models.PictureOf(*img).Height != nil {
		t.Error("a cover with no pixels gave the row a size")
	}
}

func orientedJPEG(t *testing.T, o int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := range 20 {
		for x := range 40 {
			img.Set(x, y, color.RGBA{0, 0, 255, 255})
			if x < 20 && y < 10 {
				img.Set(x, y, color.RGBA{255, 0, 0, 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	exif := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00")
	exif[25] = byte(o)
	app1 := append([]byte{0xff, 0xe1, 0, byte(len(exif) + 2)}, exif...)
	return slices.Concat(buf.Bytes()[:2], app1, buf.Bytes()[2:])
}

var orientedCorner = map[int]string{1: "tl", 2: "tr", 3: "br", 4: "bl", 5: "tl", 6: "tr", 7: "br", 8: "bl"}

func redCorner(t *testing.T, path string) (string, int, int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	corners := map[string]image.Point{"tl": {2, 2}, "tr": {w - 3, 2}, "bl": {2, h - 3}, "br": {w - 3, h - 3}}
	for name, p := range corners {
		if r, _, bl, _ := img.At(p.X, p.Y).RGBA(); r > bl {
			return name, w, h
		}
	}
	return "", w, h
}

func TestGenerate_TurnsTheThumbnailByEXIFOrientation(t *testing.T) {
	for o := 1; o <= 8; o++ {
		t.Run(strconv.Itoa(o), func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "turned.jpg")
			mustWriteFile(t, src, orientedJPEG(t, o), 0o644)
			if err := generate(src, dir, 1, "jpeg"); err != nil {
				t.Fatal(err)
			}
			wantW, wantH := 40, 20
			if o >= 5 {
				wantW, wantH = 20, 40
			}
			if corner, w, h := redCorner(t, ThumbnailPath(dir, 1)); corner != orientedCorner[o] || w != wantW || h != wantH {
				t.Errorf("thumbnail %dx%d red at %q, want %dx%d red at %q", w, h, corner, wantW, wantH, orientedCorner[o])
			}
		})
	}
}

func TestIngest_StoresATurnedStillsSizeAsShown(t *testing.T) {
	database, env, galleryDir := setupSyncTest(t)
	size := func(img *item.Image) string {
		if models.PictureOf(*img).Width == nil || models.PictureOf(*img).Height == nil {
			return "none"
		}
		return strconv.Itoa(*models.PictureOf(*img).Width) + "x" + strconv.Itoa(*models.PictureOf(*img).Height)
	}
	for o := 1; o <= 8; o++ {
		src := filepath.Join(galleryDir, "turned"+strconv.Itoa(o)+".jpg")
		mustWriteFile(t, src, orientedJPEG(t, o), 0o644)
		img, _ := mustIngest(t, database, env.galleryPath, env.thumbnailsPath, src, item.OriginIngest)
		want := "40x20"
		if o >= 5 {
			want = "20x40"
		}
		if got := size(img); got != want {
			t.Errorf("orientation %d: size %s, want %s", o, got, want)
		}
	}

	cbz := writeTestZip(t, galleryDir, "turned.cbz", map[string][]byte{"01.jpg": orientedJPEG(t, 6), "02.jpg": orientedJPEG(t, 1)})
	img, _ := mustIngest(t, database, env.galleryPath, env.thumbnailsPath, cbz, item.OriginIngest)
	if got := size(img); got != "20x40" {
		t.Errorf("cbz with a turned cover: size %s, want 20x40", got)
	}
}

func TestEnsureViewRendition_TurnsByEXIFOrientation(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "turned.jpg")
	mustWriteFile(t, src, orientedJPEG(t, 6), 0o644)
	dst, err := EnsureViewRendition(context.Background(), src, dir, 1, "jpeg", 30)
	if err != nil {
		t.Fatal(err)
	}
	if corner, w, h := redCorner(t, dst); corner != "tr" || w != 15 || h != 30 {
		t.Errorf("rendition %dx%d red at %q, want 15x30 red at \"tr\"", w, h, corner)
	}
}

type goneWhileWaiting struct {
	context.Context
	looks atomic.Int32
}

func (c *goneWhileWaiting) Err() error {
	if c.looks.Add(1) > 1 {
		return context.Canceled
	}
	return nil
}

func TestEnsureMidRendition_BuildsNothingForARequestGoneWhileItWaited(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "wide.png")
	mustWriteFile(t, src, solidPNG(t, 1440, 900, [3]uint8{200, 30, 30}), 0o644)
	ctx := &goneWhileWaiting{Context: context.Background()}
	if _, err := EnsureMidRendition(ctx, src, dir, 1, "png"); !errors.Is(err, context.Canceled) {
		t.Errorf("EnsureMidRendition = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(midRenditionPath(dir, 1)); err == nil {
		t.Error("a rendition was built for a request that was gone")
	}
}

func TestEnsureMidRendition_DoesNotBringBackAGoneDataFolder(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "wide.png")
	mustWriteFile(t, src, solidPNG(t, 1440, 900, [3]uint8{200, 30, 30}), 0o644)
	gone := filepath.Join(dir, "removed", "thumbnails")
	if _, err := EnsureMidRendition(context.Background(), src, gone, 1, "png"); err == nil {
		t.Error("a build into a removed gallery's folder succeeded")
	}
	if _, err := os.Stat(filepath.Dir(gone)); err == nil {
		t.Error("the removed gallery's data folder came back")
	}
}

func TestEnsureMidRendition_FitsWithinItsSizeAndGoesWithTheImage(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "wide.png")
	mustWriteFile(t, src, solidPNG(t, 1440, 900, [3]uint8{200, 30, 30}), 0o644)
	dst, err := EnsureMidRendition(context.Background(), src, dir, 1, "png")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(f)
	_ = f.Close()
	if w, h := MidRenditionSize(1440, 900); err != nil || cfg.Width != w || cfg.Height != h || w != 720 || h != 450 {
		t.Errorf("rendition %dx%d (%v), want %dx%d and that 720x450", cfg.Width, cfg.Height, err, w, h)
	}
	if !NeedsMidRendition(721, 10) || !NeedsMidRendition(10, 721) || NeedsMidRendition(720, 720) {
		t.Error("an image needs the rendition when a side is past 720")
	}
	RemoveImageArtifacts(dir, 1, "png")
	if fileExists(dst) {
		t.Error("the rendition outlived its image")
	}
}

func TestGenerate_TurnsCBZPageThumbnailsByTheirEXIF(t *testing.T) {
	dir := t.TempDir()
	cbz := writeTestZip(t, dir, "m.cbz", map[string][]byte{"01.jpg": orientedJPEG(t, 6), "02.jpg": orientedJPEG(t, 8)})
	if err := generateMangaThumbnails(cbz, dir, 1, true); err != nil {
		t.Fatal(err)
	}
	imgDir := mangaImageDir(dir, 1)
	for _, c := range []struct{ path, corner string }{
		{ThumbnailPath(dir, 1), "tr"},
		{mangaPageThumbPath(imgDir, 1), "tr"},
		{mangaPageThumbPath(imgDir, 2), "bl"},
	} {
		if corner, w, h := redCorner(t, c.path); corner != c.corner || w != 20 || h != 40 {
			t.Errorf("%s: %dx%d red at %q, want 20x40 red at %q", filepath.Base(c.path), w, h, corner, c.corner)
		}
	}

	if err := os.Remove(mangaPageThumbPath(imgDir, 2)); err != nil {
		t.Fatal(err)
	}
	lazy, err := EnsureMangaPageThumb(dir, cbz, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if corner, w, h := redCorner(t, lazy); corner != "bl" || w != 20 || h != 40 {
		t.Errorf("lazy page thumb %dx%d red at %q, want 20x40 red at \"bl\"", w, h, corner)
	}
}

func TestThumbnailPath(t *testing.T) {
	got := ThumbnailPath("/thumbs", 42)
	want := "/thumbs/42.jpg"
	if got != want {
		t.Errorf("ThumbnailPath = %q, want %q", got, want)
	}
}
