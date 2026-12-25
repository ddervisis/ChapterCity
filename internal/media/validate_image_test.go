package media_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gen2brain/webp"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/media"
)

const testExtWebP = ".webp"

func makeTinyImage() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 120, G: 80, B: 200, A: 255})
	return img
}

func TestValidateImageBytesValidFormats(t *testing.T) {
	t.Parallel()
	img := makeTinyImage()

	var pngBuf, jpgBuf, gifBuf, webpBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	if err := jpeg.Encode(&jpgBuf, img, nil); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	if err := gif.Encode(&gifBuf, img, nil); err != nil {
		t.Fatalf("gif.Encode: %v", err)
	}
	if err := webp.Encode(&webpBuf, img, webp.Options{Quality: 80}); err != nil {
		t.Fatalf("webp.Encode: %v", err)
	}

	// Minimal valid VP8X animated WebP header + complete RIFF length.
	vp8x := make([]byte, 30)
	copy(vp8x[0:4], "RIFF")
	binary.LittleEndian.PutUint32(vp8x[4:8], 22)
	copy(vp8x[8:12], "WEBP")
	copy(vp8x[12:16], "VP8X")
	binary.LittleEndian.PutUint32(vp8x[16:20], 10)
	vp8x[24] = 9 // width = 10
	vp8x[27] = 9 // height = 10

	// Minimal AVIF ftyp + meta box.
	avif := make([]byte, 24)
	binary.BigEndian.PutUint32(avif[0:4], 16)
	copy(avif[4:8], "ftyp")
	copy(avif[8:12], "avif")
	binary.BigEndian.PutUint32(avif[16:20], 8)
	copy(avif[20:24], "meta")

	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"png", pngBuf.Bytes(), ".png"},
		{"jpeg", jpgBuf.Bytes(), ".jpg"},
		{"gif", gifBuf.Bytes(), ".gif"},
		{"webp", webpBuf.Bytes(), testExtWebP},
		{"vp8x", vp8x, testExtWebP},
		{"avif", avif, ".avif"},
	}
	for _, tc := range cases {
		ext, err := media.ValidateImageBytes(tc.data)
		if err != nil || ext != tc.want {
			t.Fatalf("%s: ValidateImageBytes = (%q, %v), want (%q, nil)", tc.name, ext, err, tc.want)
		}
	}
}

func TestValidateImageBytesRejectsHTMLAndTruncated(t *testing.T) {
	t.Parallel()
	img := makeTinyImage()

	var pngBuf, jpgBuf, gifBuf, webpBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	_ = jpeg.Encode(&jpgBuf, img, nil)
	_ = gif.Encode(&gifBuf, img, nil)
	_ = webp.Encode(&webpBuf, img, webp.Options{Quality: 80})

	badCases := []struct {
		name    string
		data    []byte
		wantSub string
	}{
		{"empty", nil, "too small"},
		{"html_cloudflare", []byte("<!DOCTYPE html><html><body>Just a moment...</body></html>"), "text/html"},
		{"json_error", []byte(`{"error":"forbidden","status":403}`), "not a supported image"},
		{"truncated_png", pngBuf.Bytes()[:len(pngBuf.Bytes())-12], "truncated PNG"},
		{"truncated_jpeg", jpgBuf.Bytes()[:len(jpgBuf.Bytes())-4], "truncated JPEG"},
		{"truncated_gif", gifBuf.Bytes()[:len(gifBuf.Bytes())-1], "truncated GIF"},
		{"truncated_webp", webpBuf.Bytes()[:len(webpBuf.Bytes())-4], "truncated WebP"},
	}

	for _, tc := range badCases {
		if ext, err := media.ValidateImageBytes(tc.data); err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Fatalf("%s: ValidateImageBytes = (%q, %v), want error containing %q", tc.name, ext, err, tc.wantSub)
		}
	}
}

func TestPackageCBZImageFormatModes(t *testing.T) {
	t.Parallel()

	var webpBuf bytes.Buffer
	if err := webp.Encode(&webpBuf, makeTinyImage(), webp.Options{Quality: 85}); err != nil {
		t.Fatalf("webp.Encode: %v", err)
	}
	pages := []media.PageInput{
		{Extension: testExtWebP, Data: webpBuf.Bytes()},
		{Extension: testExtWebP, Data: webpBuf.Bytes()},
	}

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = root.Close() })

	// jpeg_first converts page 1 to .jpg and keeps page 2 as .webp.
	if err := media.PackageCBZ(root, "first.cbz", pages, media.PackageOptions{
		ImageFormat:  domain.CBZImageFormatJPEGFirst,
		ImageQuality: 90,
	}); err != nil {
		t.Fatalf("PackageCBZ jpeg_first: %v", err)
	}
	zr1, err := zip.OpenReader(filepath.Join(dir, "first.cbz"))
	if err != nil {
		t.Fatalf("zip.OpenReader first.cbz: %v", err)
	}
	defer func() { _ = zr1.Close() }()
	if len(zr1.File) != 2 || zr1.File[0].Name != "0001.jpg" || zr1.File[1].Name != "0002.webp" {
		t.Fatalf("jpeg_first entries = %q, %q; want 0001.jpg, 0002.webp", zr1.File[0].Name, zr1.File[1].Name)
	}

	// jpeg converts all pages to .jpg.
	if err := media.PackageCBZ(root, "all.cbz", pages, media.PackageOptions{
		ImageFormat:  domain.CBZImageFormatJPEG,
		ImageQuality: 90,
	}); err != nil {
		t.Fatalf("PackageCBZ jpeg: %v", err)
	}
	zr2, err := zip.OpenReader(filepath.Join(dir, "all.cbz"))
	if err != nil {
		t.Fatalf("zip.OpenReader all.cbz: %v", err)
	}
	defer func() { _ = zr2.Close() }()
	if len(zr2.File) != 2 || zr2.File[0].Name != "0001.jpg" || zr2.File[1].Name != "0002.jpg" {
		t.Fatalf("jpeg entries = %q, %q; want 0001.jpg, 0002.jpg", zr2.File[0].Name, zr2.File[1].Name)
	}
}
