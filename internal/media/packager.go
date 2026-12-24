package media

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"os"
	"path"
	"strings"

	"github.com/gen2brain/webp"
)

// PageInput holds one raw image page to pack into a CBZ archive.
type PageInput struct {
	Extension string // e.g. ".jpg", ".png", ".webp"
	Data      []byte
}

// PackageOptions controls optional WebP transcoding and ComicInfo.xml injection during CBZ assembly.
type PackageOptions struct {
	TranscodeWebP bool
	WebPQuality   int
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
	quality := opts.WebPQuality
	if quality < 50 || quality > 100 {
		quality = 85
	}

	for i, page := range pages {
		ext := strings.ToLower(strings.TrimSpace(page.Extension))
		if ext == "" {
			ext = ".jpg"
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}

		data := page.Data
		if opts.TranscodeWebP && ext != ".webp" {
			transcoded, err := transcodeImageWebP(data, quality)
			if err != nil {
				return fmt.Errorf("transcode page %d to webp: %w", i+1, err)
			}
			data = transcoded
			ext = ".webp"
		}

		entryName := fmt.Sprintf("%04d%s", i+1, ext)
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
