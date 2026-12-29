package tagger

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/metadata"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/monwire/worker"
	"golang.org/x/image/draw"
)

// prepareFrame decodes a frame file once and returns it as RGB8, once per
// input.
func prepareFrame(path, fileType string, inputs []worker.Input) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	img, err := picture.DecodeImageWithCap(f)
	if err != nil {
		return nil, err
	}
	if img.Bounds().Empty() {
		return nil, fmt.Errorf("image has no pixels (%dx%d)", img.Bounds().Dx(), img.Bounds().Dy())
	}

	o := frameOrientation(path, fileType)
	out := make([][]byte, len(inputs))
	// Turned after the padding: the square is centred, so it turns the
	// same, and the full-size frame is never copied.
	for i, in := range inputs {
		out[i] = rgb8(picture.Orient(padAndResize(img, in.Size, in.Fill), o).(*image.RGBA))
	}
	return out, nil
}

// A still image is read as the type sniffed at ingest, which can differ
// from its extension; an extracted frame or page has its own name.
func frameOrientation(path, fileType string) int {
	switch fileType {
	case "", models.FileTypeMP4, models.FileTypeWEBM, models.FileTypeAVIF, models.FileTypeJXL, models.FileTypeCBZ:
		fileType = item.ExtFileType(path)
	}
	o, _ := metadata.EXIFOrientation(path, fileType)
	return o
}

var (
	ErrNoPicture = errors.New("a video or an archive is no single picture")
	// ErrFrameTooLarge is a picture whose upscaled copy would pass what a
	// worker makes.
	ErrFrameTooLarge = errors.New("too large")
)

// UpscaleFrame writes the picture at path to dst as the PNG an upscaler
// takes: turned upright, at its own size, its transparency flattened on fill.
func UpscaleFrame(dst io.Writer, path, fileType string, scale int, fill [3]uint8) error {
	if picture.IsVideoType(fileType) || fileType == models.FileTypeCBZ {
		return ErrNoPicture
	}
	if picture.IsFFmpegStill(fileType) {
		frame, err := picture.RenderStillFrame(context.Background(), path, os.TempDir(), 0)
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(frame) }()
		path = frame
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return err
	}
	if !worker.UpscaleFits(cfg.Width, cfg.Height, scale) {
		return fmt.Errorf("%w: the picture is %dx%d, and %dx takes %d px a side at most", ErrFrameTooLarge, cfg.Width, cfg.Height, scale, worker.MaxUpscaleSide/scale)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	src, err := picture.DecodeImageWithCap(f)
	if err != nil {
		return err
	}
	b := src.Bounds()
	flat := filled(b.Dx(), b.Dy(), fill)
	draw.Draw(flat, flat.Bounds(), src, b.Min, draw.Over)
	return encodeRGB(dst, picture.Orient(flat, frameOrientation(path, fileType)))
}

// An image without transparency is written as 8-bit RGB.
func encodeRGB(w io.Writer, img image.Image) error {
	return (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(w, img)
}

func filled(width, height int, fill [3]uint8) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(dst.Pix); i += 4 {
		dst.Pix[i+0] = fill[0]
		dst.Pix[i+1] = fill[1]
		dst.Pix[i+2] = fill[2]
		dst.Pix[i+3] = 0xFF
	}
	return dst
}

func rgb8(img *image.RGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	out := make([]byte, 0, w*h*3)
	for y := range h {
		row := img.Pix[y*img.Stride:]
		for x := range w {
			out = append(out, row[4*x], row[4*x+1], row[4*x+2])
		}
	}
	return out
}

func padAndResize(src image.Image, size int, fill [3]uint8) *image.RGBA {
	scaled, offX, offY := resizeAspect(src, size)

	dst := filled(size, size, fill)
	// Over composites a (half-)transparent pixel onto the fill, as WD14's
	// reference does onto white.
	draw.Draw(dst, scaled.Bounds().Add(image.Pt(offX, offY)), scaled, image.Point{}, draw.Over)
	return dst
}

// Resizing before padding bounds each transient buffer by size^2, which keeps
// a parallel burst on huge sources inside small container memory caps.
func resizeAspect(src image.Image, size int) (scaled *image.RGBA, offX, offY int) {
	b := src.Bounds()
	w, h := b.Max.X-b.Min.X, b.Max.Y-b.Min.Y
	scaleW, scaleH := size, size
	if w >= h {
		scaleH = max(1, h*size/w)
	} else {
		scaleW = max(1, w*size/h)
	}
	scaled = image.NewRGBA(image.Rect(0, 0, scaleW, scaleH))
	// Not ApproxBiLinear: it reads four source pixels at any ratio, and
	// the aliasing it leaves gets tagged as pixel art.
	draw.BiLinear.Scale(scaled, scaled.Bounds(), src, b, draw.Src, nil)
	return scaled, (size - scaleW) / 2, (size - scaleH) / 2
}
