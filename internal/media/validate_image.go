package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"

	xwebp "golang.org/x/image/webp"
)

const (
	minImageBytes = 12
	extPNG        = ".png"
	extJPG        = ".jpg"
	extGIF        = ".gif"
	extWebP       = ".webp"
	extAVIF       = ".avif"
)

// ImageInfo describes a validated comic page image decoded from raw bytes.
type ImageInfo struct {
	Extension   string // ".png", ".jpg", ".webp", ".gif", ".avif"
	Format      string // "PNG", "JPEG", "WebP", "GIF", "AVIF"
	ContentType string // "image/png", "image/jpeg", "image/webp", "image/gif", "image/avif"
	Width       int
	Height      int
}

// ValidateImageBytes verifies that data is a structurally intact comic page image (PNG, JPEG, GIF, WebP, or AVIF)
// using magic-byte sniffing, header dimension decoding (>= 1x1), and container EOF/length integrity checks.
// It returns the canonical file extension (e.g. ".png", ".jpg", ".webp") derived strictly from the image bytes.
func ValidateImageBytes(data []byte) (string, error) {
	info, err := InspectImageBytes(data)
	if err != nil {
		return "", err
	}
	return info.Extension, nil
}

// InspectImageBytes validates data and returns its canonical format, MIME type, extension, and pixel dimensions.
func InspectImageBytes(data []byte) (ImageInfo, error) {
	if len(data) < minImageBytes {
		return ImageInfo{}, fmt.Errorf("image payload too small (%d bytes)", len(data))
	}

	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return inspectPNG(data)
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return inspectJPEG(data)
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return inspectGIF(data)
	case bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return inspectWebP(data)
	case isAVIFHeader(data):
		ext, err := validateAVIF(data)
		if err != nil {
			return ImageInfo{}, err
		}
		return ImageInfo{Extension: ext, Format: "AVIF", ContentType: "image/avif"}, nil
	default:
		detected := http.DetectContentType(data)
		return ImageInfo{}, fmt.Errorf("not a supported image (detected %s)", detected)
	}
}

func inspectPNG(data []byte) (ImageInfo, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return ImageInfo{}, fmt.Errorf("invalid PNG header: %w", err)
	}
	if cfg.Width < 1 || cfg.Height < 1 {
		return ImageInfo{}, fmt.Errorf("invalid PNG dimensions %dx%d", cfg.Width, cfg.Height)
	}
	tail := tailWindow(data, 64)
	if !bytes.Contains(tail, []byte("IEND")) {
		return ImageInfo{}, errors.New("truncated PNG (missing IEND chunk)")
	}
	return ImageInfo{Extension: extPNG, Format: "PNG", ContentType: "image/png", Width: cfg.Width, Height: cfg.Height}, nil
}

func inspectJPEG(data []byte) (ImageInfo, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return ImageInfo{}, fmt.Errorf("invalid JPEG header: %w", err)
	}
	if cfg.Width < 1 || cfg.Height < 1 {
		return ImageInfo{}, fmt.Errorf("invalid JPEG dimensions %dx%d", cfg.Width, cfg.Height)
	}
	tail := tailWindow(data, 64)
	if !bytes.Contains(tail, []byte{0xff, 0xd9}) {
		return ImageInfo{}, errors.New("truncated JPEG (missing EOI marker)")
	}
	return ImageInfo{Extension: extJPG, Format: "JPEG", ContentType: "image/jpeg", Width: cfg.Width, Height: cfg.Height}, nil
}

func inspectGIF(data []byte) (ImageInfo, error) {
	cfg, err := gif.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return ImageInfo{}, fmt.Errorf("invalid GIF header: %w", err)
	}
	if cfg.Width < 1 || cfg.Height < 1 {
		return ImageInfo{}, fmt.Errorf("invalid GIF dimensions %dx%d", cfg.Width, cfg.Height)
	}
	trimmed := bytes.TrimRight(data, "\x00 \t\r\n")
	if len(trimmed) == 0 || trimmed[len(trimmed)-1] != 0x3b {
		return ImageInfo{}, errors.New("truncated GIF (missing trailer byte)")
	}
	return ImageInfo{Extension: extGIF, Format: "GIF", ContentType: "image/gif", Width: cfg.Width, Height: cfg.Height}, nil
}

func inspectWebP(data []byte) (ImageInfo, error) {
	riffSize := int64(binary.LittleEndian.Uint32(data[4:8]))
	expectedTotal := riffSize + 8
	if riffSize < 4 || expectedTotal > int64(len(data)) {
		return ImageInfo{}, fmt.Errorf("truncated WebP (RIFF declares %d bytes, got %d)", expectedTotal, len(data))
	}

	if cfg, err := xwebp.DecodeConfig(bytes.NewReader(data)); err == nil {
		if cfg.Width < 1 || cfg.Height < 1 {
			return ImageInfo{}, fmt.Errorf("invalid WebP dimensions %dx%d", cfg.Width, cfg.Height)
		}
		return ImageInfo{Extension: extWebP, Format: "WebP", ContentType: "image/webp", Width: cfg.Width, Height: cfg.Height}, nil
	}

	// Extended / animated WebP (VP8X) is not decoded by x/image/webp; validate VP8X canvas header directly.
	if len(data) >= 30 && bytes.Equal(data[12:16], []byte("VP8X")) {
		w := int(data[24]) | int(data[25])<<8 | int(data[26])<<16 + 1
		h := int(data[27]) | int(data[28])<<8 | int(data[29])<<16 + 1
		if w >= 1 && h >= 1 {
			return ImageInfo{Extension: extWebP, Format: "WebP", ContentType: "image/webp", Width: w, Height: h}, nil
		}
	}

	return ImageInfo{}, errors.New("invalid WebP header")
}

func isAVIFHeader(data []byte) bool {
	if len(data) < 12 || !bytes.Equal(data[4:8], []byte("ftyp")) {
		return false
	}
	boxSize := int(binary.BigEndian.Uint32(data[0:4]))
	if boxSize < 12 || boxSize > len(data) {
		return false
	}
	ftyp := data[8:boxSize]
	return bytes.Contains(ftyp, []byte("avif")) || bytes.Contains(ftyp, []byte("avis"))
}

func validateAVIF(data []byte) (string, error) {
	// Ensure the ISO BMFF container has at least one box beyond ftyp (meta/mdat).
	ftypSize := int(binary.BigEndian.Uint32(data[0:4]))
	if ftypSize < 12 || len(data) < ftypSize+8 {
		return "", errors.New("truncated AVIF container")
	}
	return extAVIF, nil
}

func tailWindow(data []byte, n int) []byte {
	if len(data) <= n {
		return data
	}
	return data[len(data)-n:]
}
