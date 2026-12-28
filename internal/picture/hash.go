package picture

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"slices"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/models"
)

func MagicFileType(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", files.ErrUnsupportedType
	}
	defer func() { _ = f.Close() }()

	// Enough for the longest ftyp brand list in practice; every other
	// signature fits in 12.
	buf := make([]byte, 64)
	n, _ := io.ReadFull(f, buf)
	buf = buf[:n]

	return detectMagic(buf)
}

func detectMagic(buf []byte) (string, error) {
	if len(buf) < 4 {
		return "", files.ErrUnsupportedType
	}

	if bytes.HasPrefix(buf, []byte{0xFF, 0xD8, 0xFF}) {
		return models.FileTypeJPEG, nil
	}
	if bytes.HasPrefix(buf, []byte("\x89PNG\r\n\x1a\n")) {
		return models.FileTypePNG, nil
	}
	if bytes.HasPrefix(buf, []byte("GIF8")) {
		return models.FileTypeGIF, nil
	}
	if len(buf) >= 12 && string(buf[:4]) == "RIFF" && string(buf[8:12]) == "WEBP" {
		return models.FileTypeWEBP, nil
	}
	if bytes.HasPrefix(buf, []byte{0xFF, 0x0A}) || bytes.HasPrefix(buf, jxlContainer) {
		return models.FileTypeJXL, nil
	}
	// Brands, not the bare ftyp box: .mov, .heic and .3gp would pass as
	// MP4 and fail in the browser. AVIF is asked first, by its own
	// brands: the mif1 it also lists is HEIC's too.
	if len(buf) >= 12 && string(buf[4:8]) == "ftyp" {
		if hasFtypBrand(buf, "avif", "avis") {
			return models.FileTypeAVIF, nil
		}
		if hasFtypBrand(buf, "mp42", "mp41", "isom", "iso2", "avc1", "M4V ") {
			return models.FileTypeMP4, nil
		}
	}
	if bytes.HasPrefix(buf, []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		return models.FileTypeWEBM, nil
	}
	if bytes.HasPrefix(buf, []byte("PK\x03\x04")) || bytes.HasPrefix(buf, []byte("PK\x05\x06")) {
		return models.FileTypeCBZ, nil
	}

	return "", files.ErrUnsupportedType
}

var jxlContainer = []byte{0x00, 0x00, 0x00, 0x0C, 'J', 'X', 'L', ' ', 0x0D, 0x0A, 0x87, 0x0A}

// Compatible brands count as much as the major one: danbooru's mp4s are
// major iso5 and name mp41 only there.
func hasFtypBrand(buf []byte, brands ...string) bool {
	end := min(int(binary.BigEndian.Uint32(buf[:4])), len(buf))
	for off := 8; off+4 <= end; off += 4 {
		if off == 12 {
			continue // minor_version
		}
		if slices.Contains(brands, string(buf[off:off+4])) {
			return true
		}
	}
	return false
}

func IsVideoType(fileType string) bool {
	ft, _ := item.LookupFileType(fileType)
	return models.PictureTypeOf(ft).Video
}

// IsFFmpegStill reports the still types Go's image packages cannot decode.
func IsFFmpegStill(fileType string) bool {
	ft, _ := item.LookupFileType(fileType)
	return models.PictureTypeOf(ft).FFmpegStill
}
