package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/appsetting"
	"github.com/ddervisis/ChapterCity/internal/ent/scheduledtask"
	"github.com/ddervisis/ChapterCity/internal/media"
)

// MediaManagementSettings configures hardlinking, Recycle Bin, CBZ image format, decimal chapter visibility, and default naming templates persisted in AppSetting.
type MediaManagementSettings struct {
	UseHardlinks           bool
	HideDecimalChapters    bool
	RecycleBinPath         string
	RecycleBinCleanupDays  int
	DefaultChapterTemplate string
	DefaultVolumeTemplate  string
	CBZImageFormat         domain.CBZImageFormat
	CBZImageQuality        int
}

// ImportFileOptions describes a safe file placement from srcRoot/srcRel into dstRoot/dstRel.
type ImportFileOptions struct {
	SrcRoot      *os.Root
	SrcRelPath   string
	DstRoot      *os.Root
	DstRelPath   string
	UseHardlinks bool
	MoveSource   bool
}

// ImportMethod reports how a file was placed into a Library root.
type ImportMethod string

const (
	// ImportMethodHardlink indicates zero-copy os.Link (preserves torrent seeding).
	ImportMethodHardlink ImportMethod = "hardlink"
	// ImportMethodCopy indicates an atomic copy + rename (fallback across mounts or when hardlinks disabled).
	ImportMethodCopy ImportMethod = "copy"
	// ImportMethodMove indicates a copy/rename followed by removing the source file (Usenet / built-in CBZ).
	ImportMethodMove ImportMethod = "move"
)

// GetMediaManagementSettings loads hardlink, Recycle Bin, and default naming templates from AppSetting.
func (s *Service) GetMediaManagementSettings(ctx context.Context) (MediaManagementSettings, error) {
	defaults := MediaManagementSettings{
		UseHardlinks:           true,
		RecycleBinPath:         "",
		RecycleBinCleanupDays:  7,
		DefaultChapterTemplate: domain.DefaultChapterNamingTemplate,
		DefaultVolumeTemplate:  domain.DefaultVolumeNamingTemplate,
		CBZImageFormat:         domain.CBZImageFormatOriginal,
		CBZImageQuality:        85,
	}

	row, err := s.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return defaults, nil
		}

		return MediaManagementSettings{}, fmt.Errorf("load media management settings: %w", err)
	}

	chTmpl := strings.TrimSpace(row.DefaultChapterTemplate)
	if chTmpl == "" {
		chTmpl = defaults.DefaultChapterTemplate
	}
	volTmpl := strings.TrimSpace(row.DefaultVolumeTemplate)
	if volTmpl == "" {
		volTmpl = defaults.DefaultVolumeTemplate
	}
	imgQual := row.CbzImageQuality
	if imgQual < 50 || imgQual > 100 {
		imgQual = 85
	}

	return MediaManagementSettings{
		UseHardlinks:           row.UseHardlinks,
		HideDecimalChapters:    row.HideDecimalChapters,
		RecycleBinPath:         row.RecycleBinPath,
		RecycleBinCleanupDays:  row.RecycleBinCleanupDays,
		DefaultChapterTemplate: chTmpl,
		DefaultVolumeTemplate:  volTmpl,
		CBZImageFormat:         domain.ParseCBZImageFormat(row.CbzImageFormat),
		CBZImageQuality:        imgQual,
	}, nil
}

// GetHideDecimalChapters returns the global Hide Decimal Chapters (.x) setting (default false).
func (s *Service) GetHideDecimalChapters(ctx context.Context) bool {
	row, err := s.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		return false
	}
	return row.HideDecimalChapters
}

// UpdateMediaManagementSettings validates and persists hardlink, Recycle Bin, CBZ image format, decimal chapter visibility, and naming templates.
func (s *Service) UpdateMediaManagementSettings(ctx context.Context, in MediaManagementSettings) error {
	clean, err := validateMediaManagementSettings(in)
	if err != nil {
		return err
	}

	row, err := s.store.WriteClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		if !ent.IsNotFound(err) {
			return fmt.Errorf("query app settings: %w", err)
		}

		if _, cErr := s.store.WriteClient().AppSetting.Create().
			SetSingletonKey(defaultSingletonKey).
			SetUseHardlinks(clean.UseHardlinks).
			SetHideDecimalChapters(clean.HideDecimalChapters).
			SetRecycleBinPath(clean.RecycleBinPath).
			SetRecycleBinCleanupDays(clean.RecycleBinCleanupDays).
			SetDefaultChapterTemplate(clean.DefaultChapterTemplate).
			SetDefaultVolumeTemplate(clean.DefaultVolumeTemplate).
			SetCbzImageFormat(string(clean.CBZImageFormat)).
			SetCbzImageQuality(clean.CBZImageQuality).
			Save(ctx); cErr != nil {
			return fmt.Errorf("create media management settings: %w", cErr)
		}

		return nil
	}

	if _, uErr := s.store.WriteClient().AppSetting.UpdateOneID(row.ID).
		SetUseHardlinks(clean.UseHardlinks).
		SetHideDecimalChapters(clean.HideDecimalChapters).
		SetRecycleBinPath(clean.RecycleBinPath).
		SetRecycleBinCleanupDays(clean.RecycleBinCleanupDays).
		SetDefaultChapterTemplate(clean.DefaultChapterTemplate).
		SetDefaultVolumeTemplate(clean.DefaultVolumeTemplate).
		SetCbzImageFormat(string(clean.CBZImageFormat)).
		SetCbzImageQuality(clean.CBZImageQuality).
		Save(ctx); uErr != nil {
		return fmt.Errorf("update media management settings: %w", uErr)
	}

	return nil
}

func validateMediaManagementSettings(in MediaManagementSettings) (MediaManagementSettings, error) {
	cleanPath := strings.TrimSpace(in.RecycleBinPath)
	if cleanPath != "" {
		if !filepath.IsAbs(cleanPath) {
			return MediaManagementSettings{}, fmt.Errorf("%w: recycle bin path must be an absolute path", domain.ErrInvalidInput)
		}
		cleanPath = filepath.Clean(cleanPath)
		if err := validateWritableDir(cleanPath); err != nil {
			return MediaManagementSettings{}, err
		}
	}

	if in.RecycleBinCleanupDays < 0 || in.RecycleBinCleanupDays > 3650 {
		return MediaManagementSettings{}, fmt.Errorf("%w: recycle bin cleanup days must be between 0 and 3650", domain.ErrInvalidInput)
	}

	chTmpl := strings.TrimSpace(in.DefaultChapterTemplate)
	if chTmpl == "" {
		chTmpl = domain.DefaultChapterNamingTemplate
	}
	volTmpl := strings.TrimSpace(in.DefaultVolumeTemplate)
	if volTmpl == "" {
		volTmpl = domain.DefaultVolumeNamingTemplate
	}

	imgQuality := in.CBZImageQuality
	if imgQuality == 0 {
		imgQuality = 85
	}
	if imgQuality < 50 || imgQuality > 100 {
		return MediaManagementSettings{}, fmt.Errorf("%w: CBZ image quality must be between 50 and 100", domain.ErrInvalidInput)
	}

	return MediaManagementSettings{
		UseHardlinks:           in.UseHardlinks,
		HideDecimalChapters:    in.HideDecimalChapters,
		RecycleBinPath:         cleanPath,
		RecycleBinCleanupDays:  in.RecycleBinCleanupDays,
		DefaultChapterTemplate: chTmpl,
		DefaultVolumeTemplate:  volTmpl,
		CBZImageFormat:         domain.ParseCBZImageFormat(string(in.CBZImageFormat)),
		CBZImageQuality:        imgQuality,
	}, nil
}

// GetBackupSettings loads the BackupDatabase interval (days) and backup retention count.
func (s *Service) GetBackupSettings(ctx context.Context) (intervalDays, retentionCount int, err error) {
	intervalDays = 7
	retentionCount = 10

	if row, qErr := s.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx); qErr == nil && row.BackupRetentionCount > 0 {
		retentionCount = row.BackupRetentionCount
	}
	if task, tErr := s.store.ReadClient().ScheduledTask.Query().
		Where(scheduledtask.NameEQ("BackupDatabase")).
		Only(ctx); tErr == nil && task.IntervalMinutes >= 1440 {
		intervalDays = max(1, task.IntervalMinutes/1440)
	}
	return intervalDays, retentionCount, nil
}

// UpdateBackupSettings persists backup retention count in AppSetting and BackupDatabase interval in ScheduledTask.
func (s *Service) UpdateBackupSettings(ctx context.Context, intervalDays, retentionCount int) error {
	if intervalDays < 1 || intervalDays > 365 {
		return fmt.Errorf("%w: backup interval must be between 1 and 365 days", domain.ErrInvalidInput)
	}
	if retentionCount < 1 || retentionCount > 365 {
		return fmt.Errorf("%w: backup retention must be between 1 and 365 backups", domain.ErrInvalidInput)
	}

	existing, err := s.store.WriteClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		if !ent.IsNotFound(err) {
			return fmt.Errorf("query app settings: %w", err)
		}
		if _, cErr := s.store.WriteClient().AppSetting.Create().
			SetSingletonKey(defaultSingletonKey).
			SetBackupRetentionCount(retentionCount).
			Save(ctx); cErr != nil {
			return fmt.Errorf("create backup retention setting: %w", cErr)
		}
	} else if _, uErr := s.store.WriteClient().AppSetting.UpdateOneID(existing.ID).
		SetBackupRetentionCount(retentionCount).
		Save(ctx); uErr != nil {
		return fmt.Errorf("update backup retention setting: %w", uErr)
	}

	return s.updateBackupTaskInterval(ctx, intervalDays)
}

func (s *Service) updateBackupTaskInterval(ctx context.Context, intervalDays int) error {
	task, err := s.store.WriteClient().ScheduledTask.Query().
		Where(scheduledtask.NameEQ("BackupDatabase")).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("query backup task: %w", err)
	}

	intervalMin := intervalDays * 1440
	now := time.Now().UTC()
	nextExec := computeNextScheduledRun(now, task.LastExecutionAt, intervalMin)
	if _, err := s.store.WriteClient().ScheduledTask.UpdateOneID(task.ID).
		SetIntervalMinutes(intervalMin).
		SetNextExecutionAt(nextExec).
		Save(ctx); err != nil {
		return fmt.Errorf("update backup task interval: %w", err)
	}
	return nil
}

func computeNextScheduledRun(now time.Time, lastExec *time.Time, intervalMinutes int) time.Time {
	dur := time.Duration(intervalMinutes) * time.Minute
	if lastExec == nil {
		return now.Add(dur)
	}
	if candidate := lastExec.Add(dur); candidate.After(now) {
		return candidate
	}
	return now
}

// ImportFile places SrcRoot/SrcRelPath into DstRoot/DstRelPath safely:
//   - Hardlink-first when UseHardlinks && !MoveSource (never mutating active torrent seeding files),
//     automatically falling back to atomic temp copy + os.Root.Rename across filesystems.
//   - When MoveSource is true (e.g. Usenet / built-in CBZ), copies atomically and removes source.
func ImportFile(opts ImportFileOptions) (ImportMethod, error) {
	cleanSrc, cleanDst, err := validateImportFileOpts(opts)
	if err != nil {
		return "", err
	}

	if dstDir := path.Dir(cleanDst); dstDir != "." && dstDir != "" {
		if err := opts.DstRoot.MkdirAll(dstDir, 0o750); err != nil {
			return "", fmt.Errorf("create destination directory %q: %w", dstDir, err)
		}
	}

	if opts.UseHardlinks && !opts.MoveSource && tryHardlink(opts.SrcRoot, cleanSrc, opts.DstRoot, cleanDst) {
		return ImportMethodHardlink, nil
	}

	if err := copyFileAtomicBetweenRoots(opts.SrcRoot, cleanSrc, opts.DstRoot, cleanDst); err != nil {
		return "", err
	}

	if opts.MoveSource {
		if err := opts.SrcRoot.Remove(cleanSrc); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("remove moved source %q: %w", cleanSrc, err)
		}
		return ImportMethodMove, nil
	}

	return ImportMethodCopy, nil
}

func validateImportFileOpts(opts ImportFileOptions) (cleanSrc, cleanDst string, err error) {
	if opts.SrcRoot == nil || opts.DstRoot == nil {
		return "", "", fmt.Errorf("%w: source and destination os.Root are required", domain.ErrInvalidInput)
	}

	cleanSrc, err = media.ValidateArchiveEntryPath(opts.SrcRelPath)
	if err != nil {
		return "", "", err
	}
	cleanDst, err = media.ValidateArchiveEntryPath(opts.DstRelPath)
	if err != nil {
		return "", "", err
	}

	srcInfo, err := opts.SrcRoot.Lstat(cleanSrc)
	if err != nil {
		return "", "", fmt.Errorf("stat source file %q: %w", cleanSrc, err)
	}
	if srcInfo.IsDir() || srcInfo.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("%w: source %q must be a regular file", media.ErrZipSlip, cleanSrc)
	}

	return cleanSrc, cleanDst, nil
}

// RecycleOrDeleteFile moves relPath from libRoot into <recycle_bin_path>/<seriesFolder>/<filename>
// when a Recycle Bin is configured, or removes it directly via libRoot.Remove otherwise.
func (s *Service) RecycleOrDeleteFile(ctx context.Context, libRoot *os.Root, seriesFolder, relPath string) error {
	cleanRel, err := media.ValidateArchiveEntryPath(relPath)
	if err != nil {
		return err
	}

	settings, err := s.GetMediaManagementSettings(ctx)
	if err != nil {
		return err
	}

	if settings.RecycleBinPath == "" {
		if rmErr := libRoot.Remove(cleanRel); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("delete file %q: %w", cleanRel, rmErr)
		}
		return nil
	}

	binRoot, err := os.OpenRoot(settings.RecycleBinPath)
	if err != nil {
		return fmt.Errorf("open recycle bin root %q: %w", settings.RecycleBinPath, err)
	}
	defer func() { _ = binRoot.Close() }()

	safeFolder := domain.SanitizePathSegment(seriesFolder)
	dstRel := path.Join(safeFolder, path.Base(cleanRel))
	if _, statErr := binRoot.Stat(dstRel); statErr == nil {
		ext := path.Ext(dstRel)
		base := strings.TrimSuffix(path.Base(dstRel), ext)
		dstRel = path.Join(safeFolder, fmt.Sprintf("%s_%s%s", base, time.Now().UTC().Format("20060102150405"), ext))
	}

	_, err = ImportFile(ImportFileOptions{
		SrcRoot:    libRoot,
		SrcRelPath: cleanRel,
		DstRoot:    binRoot,
		DstRelPath: dstRel,
		MoveSource: true,
	})
	if err != nil {
		return fmt.Errorf("move %q to recycle bin: %w", cleanRel, err)
	}

	return nil
}

// CleanupRecycleBin deletes files in the configured Recycle Bin older than recycle_bin_cleanup_days.
func (s *Service) CleanupRecycleBin(ctx context.Context) (int, error) {
	settings, err := s.GetMediaManagementSettings(ctx)
	if err != nil {
		return 0, err
	}
	if settings.RecycleBinPath == "" || settings.RecycleBinCleanupDays <= 0 {
		return 0, nil
	}

	binRoot, err := os.OpenRoot(settings.RecycleBinPath)
	if err != nil {
		return 0, fmt.Errorf("open recycle bin root: %w", err)
	}
	defer func() { _ = binRoot.Close() }()

	cutoff := time.Now().UTC().Add(-time.Duration(settings.RecycleBinCleanupDays) * 24 * time.Hour)
	removed := 0

	walkErr := fs.WalkDir(binRoot.FS(), ".", func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() || p == "." {
			return wErr
		}
		if info, iErr := d.Info(); iErr == nil && info.ModTime().UTC().Before(cutoff) {
			if rmErr := binRoot.Remove(p); rmErr == nil {
				removed++
			}
		}

		return nil
	})
	if walkErr != nil {
		return removed, fmt.Errorf("walk recycle bin: %w", walkErr)
	}

	return removed, nil
}

func tryHardlink(srcRoot *os.Root, cleanSrc string, dstRoot *os.Root, cleanDst string) bool {
	// Both srcRoot and dstRoot were validated via ValidateArchiveEntryPath + Lstat (non-symlink).
	// Link into a temp sibling name first, then atomically replace via dstRoot.Rename.
	tmpDst := tempSiblingRel(cleanDst)
	srcFull := filepath.Join(srcRoot.Name(), filepath.FromSlash(cleanSrc))
	tmpFull := filepath.Join(dstRoot.Name(), filepath.FromSlash(tmpDst))

	_ = dstRoot.Remove(tmpDst)
	if err := os.Link(srcFull, tmpFull); err != nil {
		return false
	}

	if err := dstRoot.Rename(tmpDst, cleanDst); err != nil {
		_ = dstRoot.Remove(tmpDst)
		return false
	}

	return true
}

func copyFileAtomicBetweenRoots(srcRoot *os.Root, cleanSrc string, dstRoot *os.Root, cleanDst string) error {
	srcFile, err := srcRoot.Open(cleanSrc)
	if err != nil {
		return fmt.Errorf("open source %q: %w", cleanSrc, err)
	}
	defer func() { _ = srcFile.Close() }()

	return media.WriteAtomicRoot(dstRoot, cleanDst, func(w io.Writer) error {
		_, err := io.Copy(w, srcFile)
		return err
	})
}

func tempSiblingRel(cleanRel string) string {
	dir := path.Dir(cleanRel)
	name := ".tmp-import-" + path.Base(cleanRel)
	if dir == "." || dir == "" {
		return name
	}

	return path.Join(dir, name)
}
