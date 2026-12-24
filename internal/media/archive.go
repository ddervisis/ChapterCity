package media

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nwaples/rardecode/v2"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

const (
	// DefaultMaxEntryBytes caps any single decompressed archive entry (50 MiB).
	DefaultMaxEntryBytes int64 = 50 << 20
	// DefaultMaxTotalBytes caps total uncompressed bytes across an archive (2 GiB).
	DefaultMaxTotalBytes int64 = 2 << 30
	// DefaultMaxEntries caps the number of entries in any inspected or extracted archive.
	DefaultMaxEntries = 2000
)

var (
	// ErrZipSlip is returned when an archive entry attempts path traversal, absolute paths, drive prefixes, or symlinks.
	ErrZipSlip = errors.New("unsafe archive entry path rejected")
	// ErrZipBomb is returned when an archive exceeds entry-count, per-entry, or total uncompressed size limits.
	ErrZipBomb = errors.New("archive exceeds safety decompression limits")
	// ErrUnsupportedFormat is returned when a file extension is not cbz, cbr, epub, or pdf.
	ErrUnsupportedFormat = errors.New("unsupported archive format")
)

// ArchiveLimits defines Zip-Bomb bounds enforced during inspection and extraction.
type ArchiveLimits struct {
	MaxEntryBytes int64
	MaxTotalBytes int64
	MaxEntries    int
}

// DefaultArchiveLimits returns Chapter City's standard Zip-Bomb safety bounds.
func DefaultArchiveLimits() ArchiveLimits {
	return ArchiveLimits{
		MaxEntryBytes: DefaultMaxEntryBytes,
		MaxTotalBytes: DefaultMaxTotalBytes,
		MaxEntries:    DefaultMaxEntries,
	}
}

func (l ArchiveLimits) normalized() ArchiveLimits {
	if l.MaxEntryBytes <= 0 {
		l.MaxEntryBytes = DefaultMaxEntryBytes
	}
	if l.MaxTotalBytes <= 0 {
		l.MaxTotalBytes = DefaultMaxTotalBytes
	}
	if l.MaxEntries <= 0 {
		l.MaxEntries = DefaultMaxEntries
	}

	return l
}

// ArchiveInfo summarizes metadata discovered by safely inspecting a comic file inside os.Root.
type ArchiveInfo struct {
	Format     domain.FileFormat
	SizeBytes  int64
	PageCount  int
	ComicInfo  *ComicInfo
	EntryCount int
}

// ValidateArchiveEntryPath validates and normalizes an archive member path, rejecting
// Zip-Slip traversal (".."), absolute paths, Windows drive letters, NUL bytes, and control chars.
func ValidateArchiveEntryPath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: empty or NUL path", ErrZipSlip)
	}

	normalized := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("%w: absolute path %q", ErrZipSlip, raw)
	}

	// Reject Windows drive prefixes such as "C:/foo" or "C:foo".
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", fmt.Errorf("%w: drive prefix in %q", ErrZipSlip, raw)
	}

	if slices.Contains(strings.Split(normalized, "/"), "..") {
		return "", fmt.Errorf("%w: parent traversal in %q", ErrZipSlip, raw)
	}

	cleaned := path.Clean(normalized)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: normalized path %q escapes root", ErrZipSlip, raw)
	}

	return cleaned, nil
}

// FormatFromFilename identifies a supported comic FileFormat by extension.
func FormatFromFilename(name string) (domain.FileFormat, bool) {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".cbz", ".zip":
		return domain.FileFormatCBZ, true
	case ".cbr", ".rar":
		return domain.FileFormatCBR, true
	case ".epub":
		return domain.FileFormatEPUB, true
	case ".pdf":
		return domain.FileFormatPDF, true
	default:
		return "", false
	}
}

// InspectArchive safely inspects a .cbz, .cbr, .epub, or .pdf file strictly confined within root.
func InspectArchive(root *os.Root, relPath string, limits ArchiveLimits) (*ArchiveInfo, error) {
	cleanRel, err := ValidateArchiveEntryPath(relPath)
	if err != nil {
		return nil, err
	}

	format, ok := FormatFromFilename(cleanRel)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedFormat, cleanRel)
	}

	lim := limits.normalized()

	f, stat, err := openRegularFileInRoot(root, cleanRel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	switch format {
	case domain.FileFormatCBZ, domain.FileFormatEPUB:
		return inspectZIP(f, stat.Size(), format, lim)
	case domain.FileFormatCBR:
		return inspectRAR(f, stat.Size(), lim)
	case domain.FileFormatPDF:
		return inspectPDF(f, stat.Size())
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedFormat, cleanRel)
	}
}

func openRegularFileInRoot(root *os.Root, cleanRel string) (*os.File, os.FileInfo, error) {
	lstat, err := root.Lstat(cleanRel)
	if err != nil {
		return nil, nil, fmt.Errorf("lstat archive %q: %w", cleanRel, err)
	}
	if lstat.Mode()&os.ModeSymlink != 0 || lstat.IsDir() {
		return nil, nil, fmt.Errorf("%w: %q is not a regular file", ErrZipSlip, cleanRel)
	}

	f, err := root.Open(cleanRel)
	if err != nil {
		return nil, nil, fmt.Errorf("open archive %q: %w", cleanRel, err)
	}

	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("stat archive %q: %w", cleanRel, err)
	}
	if !stat.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: %q is not a regular file", ErrZipSlip, cleanRel)
	}

	return f, stat, nil
}

func inspectZIP(f *os.File, size int64, format domain.FileFormat, lim ArchiveLimits) (*ArchiveInfo, error) {
	zr, err := zip.NewReader(f, size)
	if err != nil {
		return nil, fmt.Errorf("open zip archive: %w", err)
	}
	if len(zr.File) > lim.MaxEntries {
		return nil, fmt.Errorf("%w: %d entries exceeds limit %d", ErrZipBomb, len(zr.File), lim.MaxEntries)
	}

	info := &ArchiveInfo{
		Format:     format,
		SizeBytes:  size,
		EntryCount: len(zr.File),
	}

	var totalUncompressed int64
	for _, entry := range zr.File {
		beforeTotal := totalUncompressed
		if err := validateZIPEntry(entry, lim, &totalUncompressed); err != nil {
			return nil, err
		}
		if entry.FileInfo().IsDir() {
			continue
		}

		cleanName, _ := ValidateArchiveEntryPath(entry.Name)
		if isImageEntry(cleanName) {
			info.PageCount++
		}
		if info.ComicInfo == nil && isComicInfoEntry(cleanName) {
			maxRead := min(lim.MaxEntryBytes, lim.MaxTotalBytes-beforeTotal)
			ci, readBytes, ciErr := readZIPComicInfo(entry, maxRead)
			if ciErr != nil {
				return nil, ciErr
			}
			// Guard against spoofed ZIP header UncompressedSize64 < actual stream size.
			if readBytes > int64(entry.UncompressedSize64) { //nolint:gosec // UncompressedSize64 already bounded by lim.MaxEntryBytes.
				totalUncompressed = beforeTotal + readBytes
				if totalUncompressed > lim.MaxTotalBytes {
					return nil, fmt.Errorf("%w: total uncompressed bytes exceed cap %d", ErrZipBomb, lim.MaxTotalBytes)
				}
			}
			info.ComicInfo = ci
		}
	}

	return info, nil
}

func validateZIPEntry(entry *zip.File, lim ArchiveLimits, total *int64) error {
	if _, err := ValidateArchiveEntryPath(entry.Name); err != nil {
		return err
	}
	if entry.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: symlink entry %q rejected", ErrZipSlip, entry.Name)
	}
	if entry.FileInfo().IsDir() {
		return nil
	}
	if entry.UncompressedSize64 > uint64(lim.MaxEntryBytes) { //nolint:gosec // lim.MaxEntryBytes is guaranteed positive by normalized().
		return fmt.Errorf("%w: entry %q exceeds per-entry cap %d", ErrZipBomb, entry.Name, lim.MaxEntryBytes)
	}

	*total += int64(entry.UncompressedSize64) //nolint:gosec // bounded above by lim.MaxEntryBytes.
	if *total > lim.MaxTotalBytes {
		return fmt.Errorf("%w: total uncompressed bytes exceed cap %d", ErrZipBomb, lim.MaxTotalBytes)
	}

	return nil
}

func readZIPComicInfo(entry *zip.File, maxBytes int64) (*ComicInfo, int64, error) {
	rc, err := entry.Open()
	if err != nil {
		return nil, 0, fmt.Errorf("open ComicInfo.xml in zip: %w", err)
	}
	defer func() { _ = rc.Close() }()

	return UnmarshalComicInfoLimited(rc, maxBytes)
}

func inspectRAR(f *os.File, size int64, lim ArchiveLimits) (*ArchiveInfo, error) {
	rr, err := rardecode.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("open rar archive: %w", err)
	}

	info := &ArchiveInfo{
		Format:    domain.FileFormatCBR,
		SizeBytes: size,
	}

	var totalBytes int64
	for {
		hdr, err := rr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read rar header: %w", err)
		}

		if err := inspectRAREntry(rr, hdr, lim, info, &totalBytes); err != nil {
			return nil, err
		}
	}

	return info, nil
}

func inspectRAREntry(rr *rardecode.Reader, hdr *rardecode.FileHeader, lim ArchiveLimits, info *ArchiveInfo, totalBytes *int64) error {
	info.EntryCount++
	if info.EntryCount > lim.MaxEntries {
		return fmt.Errorf("%w: rar entry count exceeds %d", ErrZipBomb, lim.MaxEntries)
	}

	cleanName, err := ValidateArchiveEntryPath(hdr.Name)
	if err != nil {
		return err
	}
	if hdr.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: symlink entry %q rejected", ErrZipSlip, hdr.Name)
	}
	if hdr.IsDir {
		return nil
	}

	if hdr.UnPackedSize > lim.MaxEntryBytes {
		return fmt.Errorf("%w: rar entry %q exceeds per-entry cap", ErrZipBomb, hdr.Name)
	}

	if isImageEntry(cleanName) {
		info.PageCount++
	}

	remaining := min(lim.MaxEntryBytes, lim.MaxTotalBytes-*totalBytes)
	if info.ComicInfo == nil && isComicInfoEntry(cleanName) {
		return inspectRARComicInfo(rr, hdr, lim, info, totalBytes, remaining)
	}

	return accountRAREntryBytes(rr, hdr, lim, totalBytes, remaining)
}

func inspectRARComicInfo(rr *rardecode.Reader, hdr *rardecode.FileHeader, lim ArchiveLimits, info *ArchiveInfo, totalBytes *int64, remaining int64) error {
	ci, readBytes, ciErr := UnmarshalComicInfoLimited(rr, remaining)
	if ciErr != nil {
		return ciErr
	}
	*totalBytes += max(hdr.UnPackedSize, readBytes)
	if *totalBytes > lim.MaxTotalBytes {
		return fmt.Errorf("%w: rar total size exceeds cap", ErrZipBomb)
	}
	info.ComicInfo = ci
	return nil
}

func accountRAREntryBytes(rr *rardecode.Reader, hdr *rardecode.FileHeader, lim ArchiveLimits, totalBytes *int64, remaining int64) error {
	if hdr.UnPackedSize > 0 {
		*totalBytes += hdr.UnPackedSize
		if *totalBytes > lim.MaxTotalBytes {
			return fmt.Errorf("%w: rar total size exceeds cap", ErrZipBomb)
		}
		return nil
	}

	// Unknown/zero unpacked size in RAR header: stream-bound actual payload to enforce Zip-Bomb caps.
	if remaining < 0 {
		return fmt.Errorf("%w: rar total size exceeds cap", ErrZipBomb)
	}
	n, copyErr := io.Copy(io.Discard, io.LimitReader(rr, remaining+1))
	if copyErr != nil {
		return fmt.Errorf("read rar entry %q: %w", hdr.Name, copyErr)
	}
	if n > remaining {
		return fmt.Errorf("%w: rar entry %q exceeds byte cap", ErrZipBomb, hdr.Name)
	}
	*totalBytes += n

	return nil
}

func inspectPDF(f *os.File, size int64) (*ArchiveInfo, error) {
	var magic [5]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return nil, fmt.Errorf("read pdf header: %w", err)
	}
	if string(magic[:]) != "%PDF-" {
		return nil, fmt.Errorf("%w: file lacks PDF header", ErrUnsupportedFormat)
	}

	return &ArchiveInfo{
		Format:    domain.FileFormatPDF,
		SizeBytes: size,
	}, nil
}

// ExtractArchiveSafe extracts a .cbz/.zip or .cbr/.rar archive from srcRoot into dstRoot,
// strictly enforcing os.Root containment, Zip-Slip/symlink rejection, and io.LimitReader Zip-Bomb caps.
func ExtractArchiveSafe(srcRoot *os.Root, relPath string, dstRoot *os.Root, limits ArchiveLimits) ([]string, error) {
	cleanRel, err := ValidateArchiveEntryPath(relPath)
	if err != nil {
		return nil, err
	}

	format, ok := FormatFromFilename(cleanRel)
	if !ok || (format != domain.FileFormatCBZ && format != domain.FileFormatCBR) {
		return nil, fmt.Errorf("%w: cannot extract %q", ErrUnsupportedFormat, cleanRel)
	}

	lim := limits.normalized()
	f, stat, err := openRegularFileInRoot(srcRoot, cleanRel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	if format == domain.FileFormatCBZ {
		return extractZIP(f, stat.Size(), dstRoot, lim)
	}

	return extractRAR(f, dstRoot, lim)
}

func extractZIP(f *os.File, size int64, dstRoot *os.Root, lim ArchiveLimits) ([]string, error) {
	zr, err := zip.NewReader(f, size)
	if err != nil {
		return nil, fmt.Errorf("open zip for extraction: %w", err)
	}
	if len(zr.File) > lim.MaxEntries {
		return nil, fmt.Errorf("%w: %d entries exceeds limit %d", ErrZipBomb, len(zr.File), lim.MaxEntries)
	}

	var totalWritten int64
	var extracted []string

	for _, entry := range zr.File {
		cleanName, err := ValidateArchiveEntryPath(entry.Name)
		if err != nil {
			return nil, err
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink entry %q rejected", ErrZipSlip, entry.Name)
		}
		if entry.FileInfo().IsDir() {
			continue
		}

		written, err := extractOneZIPEntry(entry, cleanName, dstRoot, lim, totalWritten)
		if err != nil {
			return nil, err
		}
		totalWritten += written
		extracted = append(extracted, cleanName)
	}

	return extracted, nil
}

func extractOneZIPEntry(entry *zip.File, cleanName string, dstRoot *os.Root, lim ArchiveLimits, alreadyWritten int64) (int64, error) {
	rc, err := entry.Open()
	if err != nil {
		return 0, fmt.Errorf("open zip entry %q: %w", cleanName, err)
	}
	defer func() { _ = rc.Close() }()

	return writeLimitedToRoot(dstRoot, cleanName, rc, lim, alreadyWritten)
}

func extractRAR(f *os.File, dstRoot *os.Root, lim ArchiveLimits) ([]string, error) {
	rr, err := rardecode.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("open rar for extraction: %w", err)
	}

	var totalWritten int64
	var extracted []string
	entries := 0

	for {
		hdr, err := rr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read rar entry: %w", err)
		}

		entries++
		if entries > lim.MaxEntries {
			return nil, fmt.Errorf("%w: rar entry count exceeds %d", ErrZipBomb, lim.MaxEntries)
		}

		cleanName, pathErr := ValidateArchiveEntryPath(hdr.Name)
		if pathErr != nil {
			return nil, pathErr
		}
		if hdr.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink entry %q rejected", ErrZipSlip, hdr.Name)
		}
		if hdr.IsDir {
			continue
		}

		written, wErr := writeLimitedToRoot(dstRoot, cleanName, rr, lim, totalWritten)
		if wErr != nil {
			return nil, wErr
		}
		totalWritten += written
		extracted = append(extracted, cleanName)
	}

	return extracted, nil
}

func writeLimitedToRoot(dstRoot *os.Root, cleanName string, r io.Reader, lim ArchiveLimits, alreadyWritten int64) (int64, error) {
	if dir := path.Dir(cleanName); dir != "." && dir != "" {
		if err := dstRoot.MkdirAll(dir, 0o750); err != nil {
			return 0, fmt.Errorf("mkdir %q inside root: %w", dir, err)
		}
	}

	out, err := dstRoot.OpenFile(cleanName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return 0, fmt.Errorf("create extracted file %q: %w", cleanName, err)
	}

	remaining := min(lim.MaxEntryBytes, lim.MaxTotalBytes-alreadyWritten)
	if remaining < 0 {
		_ = out.Close()
		_ = dstRoot.Remove(cleanName)
		return 0, fmt.Errorf("%w: total uncompressed cap exceeded", ErrZipBomb)
	}

	written, copyErr := io.Copy(out, io.LimitReader(r, remaining+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = dstRoot.Remove(cleanName)
		return 0, fmt.Errorf("extract entry %q: %w", cleanName, copyErr)
	}
	if closeErr != nil {
		_ = dstRoot.Remove(cleanName)
		return 0, fmt.Errorf("close extracted entry %q: %w", cleanName, closeErr)
	}
	if written > remaining {
		_ = dstRoot.Remove(cleanName)
		return 0, fmt.Errorf("%w: entry %q exceeded decompression byte cap", ErrZipBomb, cleanName)
	}

	return written, nil
}

func isImageEntry(name string) bool {
	base := path.Base(name)
	if strings.HasPrefix(base, ".") || strings.HasPrefix(name, "__MACOSX/") {
		return false
	}

	switch strings.ToLower(path.Ext(base)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif":
		return true
	default:
		return false
	}
}

func isComicInfoEntry(name string) bool {
	return strings.EqualFold(path.Base(name), "ComicInfo.xml")
}
