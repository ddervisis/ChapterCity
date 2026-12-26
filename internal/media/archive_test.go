package media_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/media"
)

func makeSamplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 24))
	img.Set(0, 0, color.RGBA{R: 150, G: 200, B: 250, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestPackageCBZInspectWebPAndComicInfo(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = root.Close() })

	pngBytes := makeSamplePNG(t)
	err = media.PackageCBZ(root, "Starlight Almanac/Ch.001.cbz", []media.PageInput{
		{Extension: ".png", Data: pngBytes},
		{Extension: ".png", Data: pngBytes},
	}, media.PackageOptions{
		ImageFormat:  domain.CBZImageFormatWebP,
		ImageQuality: 80,
		ComicInfo: &media.ComicInfo{
			Series:      "Starlight Almanac: Paper Moon",
			Number:      "1",
			Volume:      "1",
			Title:       "The First Bell",
			Writer:      "A. Author",
			LanguageISO: "en",
			Year:        2020,
		},
	})
	if err != nil {
		t.Fatalf("PackageCBZ: %v", err)
	}

	info, err := media.InspectArchive(root, "Starlight Almanac/Ch.001.cbz", media.DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("InspectArchive: %v", err)
	}
	if info.Format != domain.FileFormatCBZ || info.PageCount != 2 {
		t.Fatalf("InspectArchive = %+v, want cbz with 2 pages", info)
	}
	if info.ComicInfo == nil || info.ComicInfo.Series != "Starlight Almanac: Paper Moon" || info.ComicInfo.Number != "1" {
		t.Fatalf("ComicInfo = %+v", info.ComicInfo)
	}

	// Extract safely into separate os.Root and confirm WebP pages were produced.
	dstDir := t.TempDir()
	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		t.Fatalf("OpenRoot dst: %v", err)
	}
	t.Cleanup(func() { _ = dstRoot.Close() })

	extracted, err := media.ExtractArchiveSafe(root, "Starlight Almanac/Ch.001.cbz", dstRoot, media.DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("ExtractArchiveSafe: %v", err)
	}
	if len(extracted) != 3 {
		t.Fatalf("extracted count = %d (%v), want 3 (2 webp + ComicInfo.xml)", len(extracted), extracted)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "0001.webp")); err != nil {
		t.Fatalf("expected transcoded 0001.webp: %v", err)
	}
}

func TestArchiveZipSlipAndZipBombRejected(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = root.Close() })

	// 1. Zip-Slip traversal entry rejected.
	writeCustomZip(t, filepath.Join(dir, "slip.cbz"), func(zw *zip.Writer) {
		w, _ := zw.Create("../escape.txt")
		_, _ = w.Write([]byte("pwned"))
	})
	if _, err := media.InspectArchive(root, "slip.cbz", media.DefaultArchiveLimits()); !errors.Is(err, media.ErrZipSlip) {
		t.Fatalf("InspectArchive(slip) err = %v, want ErrZipSlip", err)
	}

	// 2. Symlink entry rejected.
	writeCustomZip(t, filepath.Join(dir, "symlink.cbz"), func(zw *zip.Writer) {
		hdr := &zip.FileHeader{Name: "link.jpg"}
		hdr.SetMode(os.ModeSymlink | 0o777)
		w, _ := zw.CreateHeader(hdr)
		_, _ = w.Write([]byte("/etc/passwd"))
	})
	if _, err := media.InspectArchive(root, "symlink.cbz", media.DefaultArchiveLimits()); !errors.Is(err, media.ErrZipSlip) {
		t.Fatalf("InspectArchive(symlink) err = %v, want ErrZipSlip", err)
	}

	// 3. Zip-Bomb per-entry byte cap rejected during inspection and extraction.
	writeCustomZip(t, filepath.Join(dir, "bomb.cbz"), func(zw *zip.Writer) {
		w, _ := zw.Create("0001.jpg")
		_, _ = w.Write(bytes.Repeat([]byte("A"), 4096))
	})
	tinyLimits := media.ArchiveLimits{MaxEntryBytes: 1024, MaxTotalBytes: 2048, MaxEntries: 10}
	if _, err := media.InspectArchive(root, "bomb.cbz", tinyLimits); !errors.Is(err, media.ErrZipBomb) {
		t.Fatalf("InspectArchive(bomb) err = %v, want ErrZipBomb", err)
	}

	dstRoot, _ := os.OpenRoot(t.TempDir())
	t.Cleanup(func() { _ = dstRoot.Close() })
	if _, err := media.ExtractArchiveSafe(root, "bomb.cbz", dstRoot, tinyLimits); !errors.Is(err, media.ErrZipBomb) {
		t.Fatalf("ExtractArchiveSafe(bomb) err = %v, want ErrZipBomb", err)
	}
}

func TestInspectPDFAndWriteSidecars(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vol1.pdf"), []byte("%PDF-1.7\nbody"), 0o600); err != nil {
		t.Fatalf("write pdf: %v", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = root.Close() })

	info, err := media.InspectArchive(root, "vol1.pdf", media.DefaultArchiveLimits())
	if err != nil || info.Format != domain.FileFormatPDF {
		t.Fatalf("InspectArchive(pdf) = %+v, %v", info, err)
	}

	err = media.WriteSeriesSidecars(root, "Starlight Almanac", media.SeriesSidecarMeta{
		Metadata: media.SeriesSidecarBody{
			Type: "comicSeries",
			Name: "Starlight Almanac: Paper Moon",
			Year: 2020,
		},
	}, []byte("RIFFxxxxWEBP"))
	if err != nil {
		t.Fatalf("WriteSeriesSidecars: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Starlight Almanac", "series.json")); err != nil {
		t.Fatalf("expected series.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Starlight Almanac", "cover.webp")); err != nil {
		t.Fatalf("expected cover.webp: %v", err)
	}
}

func writeCustomZip(t *testing.T, dst string, fn func(*zip.Writer)) {
	t.Helper()
	f, err := os.Create(dst) //nolint:gosec // test writes fixture zip inside t.TempDir().
	if err != nil {
		t.Fatalf("os.Create(%q): %v", dst, err)
	}
	zw := zip.NewWriter(f)
	fn(zw)
	if err := zw.Close(); err != nil {
		t.Fatalf("zw.Close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("f.Close: %v", err)
	}
}

func TestInspectAndExtractRejectSymlinkArchive(t *testing.T) {
	t.Parallel()

	srcDir := t.TempDir()
	dstDir := t.TempDir()
	writeCustomZip(t, filepath.Join(srcDir, "real.cbz"), func(zw *zip.Writer) {
		w, _ := zw.Create("001.png")
		_, _ = w.Write(makeSamplePNG(t))
	})
	if err := os.Symlink(filepath.Join(srcDir, "real.cbz"), filepath.Join(srcDir, "link.cbz")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	srcRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		t.Fatalf("OpenRoot src: %v", err)
	}
	t.Cleanup(func() { _ = srcRoot.Close() })

	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		t.Fatalf("OpenRoot dst: %v", err)
	}
	t.Cleanup(func() { _ = dstRoot.Close() })

	if _, err := media.InspectArchive(srcRoot, "link.cbz", media.DefaultArchiveLimits()); !errors.Is(err, media.ErrZipSlip) {
		t.Fatalf("InspectArchive(symlink) = %v, want ErrZipSlip", err)
	}
	if _, err := media.ExtractArchiveSafe(srcRoot, "link.cbz", dstRoot, media.DefaultArchiveLimits()); !errors.Is(err, media.ErrZipSlip) {
		t.Fatalf("ExtractArchiveSafe(symlink) = %v, want ErrZipSlip", err)
	}
}

func TestInspectEnforcesLimitsOnComicInfo(t *testing.T) {
	t.Parallel()

	srcDir := t.TempDir()
	writeCustomZip(t, filepath.Join(srcDir, "bigci.cbz"), func(zw *zip.Writer) {
		w, _ := zw.Create("ComicInfo.xml")
		_, _ = w.Write([]byte("<ComicInfo><Series>" + strings.Repeat("A", 2048) + "</Series></ComicInfo>"))
	})

	srcRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = srcRoot.Close() })

	tight := media.ArchiveLimits{MaxEntries: 10, MaxEntryBytes: 512, MaxTotalBytes: 512}
	if _, err := media.InspectArchive(srcRoot, "bigci.cbz", tight); !errors.Is(err, media.ErrZipBomb) {
		t.Fatalf("InspectArchive(oversized ComicInfo) = %v, want ErrZipBomb", err)
	}
}
