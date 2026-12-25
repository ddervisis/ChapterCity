package media

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path"
	"strings"

	"github.com/gen2brain/webp"
	_ "golang.org/x/image/webp"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

// PageInput holds one raw image page to pack into a CBZ archive.
type PageInput struct {
	Extension string // e.g. ".jpg", ".png", ".webp"
	Data      []byte
}

// PackageOptions controls optional image transcoding and ComicInfo.xml injection during CBZ assembly.
type PackageOptions struct {
	ImageFormat   domain.CBZImageFormat
	ImageQuality  int
	TranscodeWebP bool // legacy flag honored when ImageFormat is empty
	WebPQuality   int  // legacy quality honored when ImageQuality is 0
	ComicInfo     *ComicInfo
}

// SeriesSidecarMeta represents a Komga/Kavita/Mylar-compatible series.json sidecar payload.
type SeriesSidecarMeta struct {
	Metadata SeriesSidecarBody `json:"metadata"`
}

// SeriesSidecarBody holds the nested metadata block of series.json.
type SeriesSidecarBody struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Year        int    `json:"year,omitempty"`
	Status      string `json:"status,omitempty"`
	Publisher   string `json:"publisher,omitempty"`
	ComicID     string `json:"comicid,omitempty"`
}

// PackageCBZ assembles pages and optional ComicInfo.xml into a valid .cbz archive strictly inside dstRoot,
// optionally transcoding images to pure-Go WebP when opts.TranscodeWebP is enabled.
func PackageCBZ(dstRoot *os.Root, relPath string, pages []PageInput, opts PackageOptions) error {
	cleanRel, err := ValidateArchiveEntryPath(relPath)
	if err != nil {
		return err
	}

	return WriteAtomicRoot(dstRoot, cleanRel, func(w io.Writer) error {
		return writeCBZContents(w, pages, opts)
	})
}

func writeCBZContents(w io.Writer, pages []PageInput, opts PackageOptions) error {
	zw := zip.NewWriter(w)
	if err := writeCBZPages(zw, pages, opts); err != nil {
		_ = zw.Close()
		return err
	}

	if err := writeCBZComicInfo(zw, len(pages), opts.ComicInfo); err != nil {
		_ = zw.Close()
		return err
	}

	return zw.Close()
}

func writeCBZComicInfo(zw *zip.Writer, pageCount int, comicInfo *ComicInfo) error {
	if comicInfo == nil {
		return nil
	}

	ci := *comicInfo
	if ci.PageCount == 0 {
		ci.PageCount = pageCount
	}
	xmlBytes, err := MarshalComicInfo(ci)
	if err != nil {
		return err
	}

	w, err := zw.Create("ComicInfo.xml")
	if err != nil {
		return fmt.Errorf("create ComicInfo.xml entry: %w", err)
	}
	if _, err := w.Write(xmlBytes); err != nil {
		return fmt.Errorf("write ComicInfo.xml entry: %w", err)
	}

	return nil
}

func writeCBZPages(zw *zip.Writer, pages []PageInput, opts PackageOptions) error {
	format, quality := resolvePackageImageSettings(opts)

	for i, page := range pages {
		ext := strings.ToLower(strings.TrimSpace(page.Extension))
		if ext == "" {
			ext = extJPG
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}

		data, outExt, err := maybeTranscodePage(page.Data, ext, i, format, quality)
		if err != nil {
			return fmt.Errorf("transcode page %d: %w", i+1, err)
		}

		entryName := fmt.Sprintf("%04d%s", i+1, outExt)
		hdr := &zip.FileHeader{
			Name:   entryName,
			Method: zip.Store, // Images are already compressed; Store avoids wasted CPU and speeds reader access.
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return fmt.Errorf("create cbz page %q: %w", entryName, err)
		}
		if _, err := w.Write(data); err != nil {
			return fmt.Errorf("write cbz page %q: %w", entryName, err)
		}
	}

	return nil
}

func resolvePackageImageSettings(opts PackageOptions) (domain.CBZImageFormat, int) {
	format := opts.ImageFormat
	if format == "" {
		if opts.TranscodeWebP {
			format = domain.CBZImageFormatWebP
		} else {
			format = domain.CBZImageFormatOriginal
		}
	}
	quality := opts.ImageQuality
	if quality == 0 {
		quality = opts.WebPQuality
	}
	if quality < 50 || quality > 100 {
		quality = 85
	}
	return format, quality
}

func maybeTranscodePage(data []byte, ext string, pageIdx int, format domain.CBZImageFormat, quality int) ([]byte, string, error) {
	switch format {
	case domain.CBZImageFormatWebP:
		if ext == extWebP {
			return data, ext, nil
		}
		out, err := transcodeImageWebP(data, quality)
		if err != nil {
			return nil, "", err
		}
		return out, extWebP, nil

	case domain.CBZImageFormatJPEG, domain.CBZImageFormatJPEGFirst:
		if format == domain.CBZImageFormatJPEGFirst && pageIdx > 0 {
			return data, ext, nil
		}
		if ext == extJPG || ext == ".jpeg" {
			return data, extJPG, nil
		}
		out, err := transcodeImageJPEG(data, quality)
		if err != nil {
			// Gracefully preserve formats stdlib cannot decode (e.g. AVIF / animated WebP) without failing packaging.
			return data, ext, nil //nolint:nilerr // deliberate fallback to original image bytes when JPEG decode is unsupported.
		}
		return out, extJPG, nil

	case domain.CBZImageFormatOriginal:
		return data, ext, nil
	default:
		return data, ext, nil
	}
}

func transcodeImageJPEG(raw []byte, quality int) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode image for jpeg: %w", err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("encode jpeg: %w", err)
	}
	return buf.Bytes(), nil
}

func transcodeImageWebP(raw []byte, quality int) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}

	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, webp.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("encode webp: %w", err)
	}

	return buf.Bytes(), nil
}

// InjectComicInfoCBZ atomically rewrites an existing .cbz inside root, preserving all non-ComicInfo entries
// under Zip-Slip/Zip-Bomb limits and injecting or replacing ComicInfo.xml.
func InjectComicInfoCBZ(root *os.Root, relPath string, ci ComicInfo, limits ArchiveLimits) error {
	cleanRel, err := ValidateArchiveEntryPath(relPath)
	if err != nil {
		return err
	}
	lim := limits.normalized()

	srcFile, stat, err := openRegularFileInRoot(root, cleanRel)
	if err != nil {
		return err
	}
	defer func() { _ = srcFile.Close() }()

	zr, err := zip.NewReader(srcFile, stat.Size())
	if err != nil {
		return fmt.Errorf("open cbz for ComicInfo injection: %w", err)
	}
	if len(zr.File) > lim.MaxEntries {
		return fmt.Errorf("%w: %d entries exceeds limit %d", ErrZipBomb, len(zr.File), lim.MaxEntries)
	}

	return WriteAtomicRoot(root, cleanRel, func(w io.Writer) error {
		zw := zip.NewWriter(w)
		pageCount, copyErr := copyCBZEntriesWithoutComicInfo(zw, zr, lim)
		if copyErr != nil {
			_ = zw.Close()
			return copyErr
		}
		if err := writeCBZComicInfo(zw, pageCount, &ci); err != nil {
			_ = zw.Close()
			return err
		}
		return zw.Close()
	})
}

func copyCBZEntriesWithoutComicInfo(zw *zip.Writer, zr *zip.Reader, lim ArchiveLimits) (int, error) {
	var (
		totalBytes int64
		pageCount  int
	)
	for _, entry := range zr.File {
		if err := validateZIPEntry(entry, lim, &totalBytes); err != nil {
			return 0, err
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		cleanName, err := ValidateArchiveEntryPath(entry.Name)
		if err != nil {
			return 0, err
		}
		if isComicInfoEntry(cleanName) {
			continue
		}
		if isImageEntry(cleanName) {
			pageCount++
		}
		if err := copySingleZIPEntry(zw, entry, cleanName, lim.MaxEntryBytes); err != nil {
			return 0, err
		}
	}
	return pageCount, nil
}

func copySingleZIPEntry(zw *zip.Writer, entry *zip.File, cleanName string, maxBytes int64) error {
	rc, err := entry.Open()
	if err != nil {
		return fmt.Errorf("open cbz entry %q: %w", cleanName, err)
	}
	defer func() { _ = rc.Close() }()

	hdr := &zip.FileHeader{
		Name:   cleanName,
		Method: entry.Method,
	}
	dst, err := zw.CreateHeader(hdr)
	if err != nil {
		return fmt.Errorf("create cbz entry %q: %w", cleanName, err)
	}
	n, err := io.Copy(dst, io.LimitReader(rc, maxBytes+1))
	if err != nil {
		return fmt.Errorf("copy cbz entry %q: %w", cleanName, err)
	}
	if n > maxBytes {
		return fmt.Errorf("%w: entry %q exceeds per-entry cap %d", ErrZipBomb, cleanName, maxBytes)
	}

	return nil
}

// WriteSeriesSidecars atomically writes series.json and optional cover.webp inside seriesFolder via os.Root.
func WriteSeriesSidecars(libRoot *os.Root, seriesFolder string, meta SeriesSidecarMeta, coverWebP []byte) error {
	cleanFolder, err := ValidateArchiveEntryPath(seriesFolder)
	if err != nil {
		return err
	}

	jsonBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal series.json: %w", err)
	}
	jsonBytes = append(jsonBytes, '\n')

	if err := WriteAtomicBytesRoot(libRoot, path.Join(cleanFolder, "series.json"), jsonBytes); err != nil {
		return err
	}

	if len(coverWebP) > 0 {
		if err := WriteAtomicBytesRoot(libRoot, path.Join(cleanFolder, "cover.webp"), coverWebP); err != nil {
			return err
		}
	}

	return nil
}

// WriteAtomicBytesRoot atomically writes data to relPath inside root via sibling temp file + Rename.
func WriteAtomicBytesRoot(root *os.Root, relPath string, data []byte) error {
	return WriteAtomicRoot(root, relPath, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// WriteAtomicRoot creates parent directories inside root, streams bytes from writeFn into a sibling temp file,
// closes it, and atomically renames it into relPath.
func WriteAtomicRoot(root *os.Root, relPath string, writeFn func(w io.Writer) error) error {
	cleanRel, err := ValidateArchiveEntryPath(relPath)
	if err != nil {
		return err
	}

	if dir := path.Dir(cleanRel); dir != "." && dir != "" {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("mkdir %q inside root: %w", dir, err)
		}
	}

	tmp := path.Join(path.Dir(cleanRel), ".tmp-"+path.Base(cleanRel))
	if path.Dir(cleanRel) == "." {
		tmp = ".tmp-" + path.Base(cleanRel)
	}

	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return fmt.Errorf("create temp file %q: %w", cleanRel, err)
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmp)
		}
	}()

	if err := writeFn(f); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %q: %w", cleanRel, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %q: %w", cleanRel, err)
	}

	if err := root.Rename(tmp, cleanRel); err != nil {
		return fmt.Errorf("commit %q: %w", cleanRel, err)
	}
	cleanup = false

	return nil
}
