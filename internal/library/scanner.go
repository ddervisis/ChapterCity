package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/historyevent"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/ent/volume"
	"github.com/ddervisis/ChapterCity/internal/media"
)

// ScanResult summarizes changes reconciled during a Series disk scan.
type ScanResult struct {
	FilesFound      int
	FilesUpserted   int
	FilesRemoved    int
	ChaptersMatched int
	UnmatchedFiles  int
	Warnings        []string
}

// FileMapping assigns a scanned MediaFile on disk to a specific Chapter, a Volume pack, or Unmatched (both nil),
// and optionally updates QualityTier, ScanlatorGroup, and LanguageCode from Manage Files.
type FileMapping struct {
	MediaFileID    uuid.UUID
	ChapterID      *uuid.UUID
	VolumeID       *uuid.UUID
	QualityTier    *domain.QualityTier
	ScanlatorGroup *string
	LanguageCode   *string
}

type scannedArchive struct {
	relPath       string
	info          *media.ArchiveInfo
	parsed        domain.ParsedRelease
	chKind        domain.ChapterKind
	volNum        *float64
	volEnd        *float64
	chStart       *float64
	chEnd         *float64
	isVol         bool
	fromComicInfo bool
	qualityTier   domain.QualityTier
	comicSeries   string
	title         string
	lang          string
	group         string
}

type scanLinkOutcome struct {
	chaptersLinked     int
	matched            bool
	createdDiskChapter bool
}

// RescanSeriesDisk walks Library.root_path/Series.folder_name strictly inside os.Root,
// inspects every .cbz/.cbr/.epub/.pdf (including ComicInfo.xml), reconciles MediaFile rows,
// links matching Chapter/Volume entries, and writes optional sidecars.
func (s *Service) RescanSeriesDisk(ctx context.Context, seriesID uuid.UUID) (*ScanResult, error) {
	row, err := s.store.ReadClient().Series.Query().
		Where(series.IDEQ(seriesID)).
		WithLibrary().
		WithAliases().
		Only(ctx)
	if err != nil {
		return nil, mapNotFound("series", err)
	}
	if row.Edges.Library == nil {
		return nil, fmt.Errorf("%w: series has no library", domain.ErrInvalidInput)
	}

	libRoot, err := os.OpenRoot(row.Edges.Library.RootPath)
	if err != nil {
		return nil, fmt.Errorf("open library root %q: %w", row.Edges.Library.RootPath, err)
	}
	defer func() { _ = libRoot.Close() }()

	scanned, warnings := scanSeriesFolder(libRoot, row.FolderName, row.ExtraMetaJSON.SeasonOffsets)
	res := &ScanResult{
		FilesFound: len(scanned),
		Warnings:   warnings,
	}

	if err := s.reconcileScannedFiles(ctx, row, scanned, res); err != nil {
		return nil, err
	}

	if row.Edges.Library.WriteSidecarMetadata {
		s.writeSidecarsBestEffort(libRoot, row)
	}

	now := time.Now().UTC()
	if _, err := s.store.WriteClient().Series.UpdateOneID(row.ID).
		SetLastDiskScanAt(now).
		Save(ctx); err != nil {
		return nil, fmt.Errorf("update last_disk_scan_at: %w", err)
	}

	return res, nil
}

// MapSeriesFiles applies user-confirmed MediaFile -> Chapter or Volume mappings inside a single transaction.
// It validates every MediaFile, Chapter, and Volume belongs to seriesID and never modifies files on disk.
func (s *Service) MapSeriesFiles(ctx context.Context, seriesID uuid.UUID, mappings []FileMapping) (int, error) {
	if _, err := s.store.ReadClient().Series.Get(ctx, seriesID); err != nil {
		return 0, mapNotFound("series", err)
	}

	tx, err := s.store.WriteClient().Tx(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin map files tx: %w", err)
	}

	mappedCount := 0
	for _, m := range mappings {
		assigned, applyErr := applyFileMappingTx(ctx, tx, seriesID, m)
		if applyErr != nil {
			_ = tx.Rollback()
			return 0, applyErr
		}
		if assigned {
			mappedCount++
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit map files tx: %w", err)
	}

	return mappedCount, nil
}

func applyFileMappingTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, m FileMapping) (bool, error) {
	mf, err := tx.MediaFile.Query().
		Where(mediafile.IDEQ(m.MediaFileID), mediafile.SeriesIDEQ(seriesID)).
		Only(ctx)
	if err != nil {
		return false, mapNotFound("media file", err)
	}

	// Detach any chapters currently linked to this MediaFile before applying the new mapping.
	if _, err := tx.Chapter.Update().
		Where(chapter.SeriesIDEQ(seriesID), chapter.MediaFileIDEQ(mf.ID)).
		ClearMediaFile().
		Save(ctx); err != nil {
		return false, fmt.Errorf("clear previous mapping for %q: %w", mf.RelativePath, err)
	}

	if m.VolumeID != nil {
		return mapFileToVolumeTx(ctx, tx, seriesID, mf.ID, m)
	}
	if m.ChapterID != nil {
		return mapFileToChapterTx(ctx, tx, seriesID, mf.ID, m)
	}

	u := tx.MediaFile.UpdateOneID(mf.ID).
		SetIsVolumePack(false).
		SetMatchConfidence(0).
		SetMatchSource(mediafile.MatchSourceUnmatched).
		ClearVolumeNumber().
		ClearChapterStart().
		ClearChapterEnd()
	applyMediaFileMetaEdits(u, m)
	if _, err := u.Save(ctx); err != nil {
		return false, fmt.Errorf("unmap media file: %w", err)
	}

	return false, nil
}

func applyMediaFileMetaEdits(u *ent.MediaFileUpdateOne, m FileMapping) {
	if m.QualityTier != nil && isValidQualityTier(*m.QualityTier) {
		u.SetQualityTier(mediafile.QualityTier(*m.QualityTier))
	}
	if m.ScanlatorGroup != nil {
		u.SetScanlatorGroup(strings.TrimSpace(*m.ScanlatorGroup))
	}
	if m.LanguageCode != nil {
		lang := domain.NormalizeLanguage(*m.LanguageCode)
		if lang != "" {
			u.SetLanguageCode(lang)
		}
	}
}

func isValidQualityTier(t domain.QualityTier) bool {
	_, err := domain.ParseQualityTier(string(t))
	return err == nil
}

func mapFileToVolumeTx(ctx context.Context, tx *ent.Tx, seriesID, mediaFileID uuid.UUID, m FileMapping) (bool, error) {
	vol, err := tx.Volume.Query().
		Where(volume.IDEQ(*m.VolumeID), volume.SeriesIDEQ(seriesID)).
		Only(ctx)
	if err != nil {
		return false, mapNotFound("volume", err)
	}

	u := tx.MediaFile.UpdateOneID(mediaFileID).
		SetIsVolumePack(true).
		SetVolumeNumber(vol.VolumeNumber).
		SetMatchConfidence(100).
		SetMatchSource(mediafile.MatchSourceManual).
		ClearChapterStart().
		ClearChapterEnd()
	applyMediaFileMetaEdits(u, m)
	if _, err := u.Save(ctx); err != nil {
		return false, fmt.Errorf("update media file volume link: %w", err)
	}

	if _, err := tx.Chapter.Update().
		Where(chapter.SeriesIDEQ(seriesID), chapter.VolumeIDEQ(vol.ID)).
		SetMediaFileID(mediaFileID).
		Save(ctx); err != nil {
		return false, fmt.Errorf("link volume chapters to media file: %w", err)
	}

	return true, nil
}

func mapFileToChapterTx(ctx context.Context, tx *ent.Tx, seriesID, mediaFileID uuid.UUID, m FileMapping) (bool, error) {
	ch, err := tx.Chapter.Query().
		Where(chapter.IDEQ(*m.ChapterID), chapter.SeriesIDEQ(seriesID)).
		Only(ctx)
	if err != nil {
		return false, mapNotFound("chapter", err)
	}

	u := tx.MediaFile.UpdateOneID(mediaFileID).
		SetIsVolumePack(false).
		SetMatchConfidence(100).
		SetMatchSource(mediafile.MatchSourceManual).
		ClearVolumeNumber().
		SetChapterStart(ch.NumberNumeric).
		SetChapterEnd(ch.NumberNumeric)
	applyMediaFileMetaEdits(u, m)
	if _, err := u.Save(ctx); err != nil {
		return false, fmt.Errorf("update media file chapter link: %w", err)
	}

	if _, err := tx.Chapter.UpdateOneID(ch.ID).
		SetMediaFileID(mediaFileID).
		Save(ctx); err != nil {
		return false, fmt.Errorf("link chapter to media file: %w", err)
	}

	return true, nil
}

// BulkFileUpdate holds optional metadata fields applied to a batch of selected MediaFile rows.
type BulkFileUpdate struct {
	LanguageCode   *string
	QualityTier    *domain.QualityTier
	ScanlatorGroup *string
}

// UpdateMediaFilesBulk updates LanguageCode, QualityTier, and/or ScanlatorGroup on selected MediaFile rows.
func (s *Service) UpdateMediaFilesBulk(ctx context.Context, seriesID uuid.UUID, fileIDs []uuid.UUID, upd BulkFileUpdate) (int, error) {
	if len(fileIDs) == 0 {
		return 0, nil
	}
	if _, err := s.store.ReadClient().Series.Get(ctx, seriesID); err != nil {
		return 0, mapNotFound("series", err)
	}

	q := s.store.WriteClient().MediaFile.Update().
		Where(mediafile.SeriesIDEQ(seriesID), mediafile.IDIn(fileIDs...))

	applied := false
	if upd.LanguageCode != nil {
		q.SetLanguageCode(domain.NormalizeLanguage(*upd.LanguageCode))
		applied = true
	}
	if upd.QualityTier != nil && isValidQualityTier(*upd.QualityTier) {
		q.SetQualityTier(mediafile.QualityTier(*upd.QualityTier))
		applied = true
	}
	if upd.ScanlatorGroup != nil {
		q.SetScanlatorGroup(strings.TrimSpace(*upd.ScanlatorGroup))
		applied = true
	}
	if !applied {
		return 0, fmt.Errorf("%w: no valid bulk update field provided", domain.ErrInvalidInput)
	}

	updated, err := q.Save(ctx)
	if err != nil {
		return 0, fmt.Errorf("bulk update media files: %w", err)
	}

	return updated, nil
}

// DeleteMediaFiles recycles or deletes selected MediaFile rows belonging to seriesID, clears chapter ownership,
// removes the database rows, and records Deleted history events.
func (s *Service) DeleteMediaFiles(ctx context.Context, seriesID uuid.UUID, fileIDs []uuid.UUID) (int, error) {
	if len(fileIDs) == 0 {
		return 0, nil
	}

	ser, err := s.store.ReadClient().Series.Query().
		Where(series.IDEQ(seriesID)).
		WithLibrary().
		Only(ctx)
	if err != nil {
		return 0, mapNotFound("series", err)
	}
	if ser.Edges.Library == nil {
		return 0, fmt.Errorf("%w: series library missing", domain.ErrInvalidInput)
	}

	files, err := s.store.ReadClient().MediaFile.Query().
		Where(mediafile.SeriesIDEQ(seriesID), mediafile.IDIn(fileIDs...)).
		All(ctx)
	if err != nil {
		return 0, fmt.Errorf("load media files for deletion: %w", err)
	}
	if len(files) == 0 {
		return 0, nil
	}

	libRoot, err := os.OpenRoot(ser.Edges.Library.RootPath)
	if err != nil {
		return 0, fmt.Errorf("open library root: %w", err)
	}
	defer func() { _ = libRoot.Close() }()

	deleted := 0
	for _, mf := range files {
		if err := s.deleteSingleMediaFile(ctx, libRoot, ser, mf, nil); err != nil {
			return deleted, err
		}
		deleted++
	}

	return deleted, nil
}

// DeleteChapterFile moves a single-chapter MediaFile to the Recycle Bin (or deletes it),
// clears chapter ownership links, removes the MediaFile row, and records a deleted HistoryEvent.
// Volume packs must be deleted explicitly via DeleteMediaFiles (Manage Files) to avoid accidental bulk removal.
func (s *Service) DeleteChapterFile(ctx context.Context, chapterID uuid.UUID) error {
	ch, err := s.store.ReadClient().Chapter.Query().
		Where(chapter.IDEQ(chapterID)).
		WithMediaFile().
		WithSeries(func(sq *ent.SeriesQuery) {
			sq.WithLibrary()
		}).
		Only(ctx)
	if err != nil {
		return mapNotFound("chapter", err)
	}
	if ch.Edges.MediaFile == nil {
		return fmt.Errorf("%w: chapter has no file on disk", domain.ErrNotFound)
	}
	if ch.Edges.MediaFile.IsVolumePack {
		return fmt.Errorf("%w: chapter is owned via a volume pack; delete the file from Manage Files", domain.ErrInvalidInput)
	}
	if ch.Edges.Series == nil || ch.Edges.Series.Edges.Library == nil {
		return fmt.Errorf("%w: chapter series library missing", domain.ErrInvalidInput)
	}

	libRoot, err := os.OpenRoot(ch.Edges.Series.Edges.Library.RootPath)
	if err != nil {
		return fmt.Errorf("open library root: %w", err)
	}
	defer func() { _ = libRoot.Close() }()

	return s.deleteSingleMediaFile(ctx, libRoot, ch.Edges.Series, ch.Edges.MediaFile, &ch.ID)
}

func (s *Service) deleteSingleMediaFile(ctx context.Context, libRoot *os.Root, ser *ent.Series, mf *ent.MediaFile, chapterID *uuid.UUID) error {
	if err := s.RecycleOrDeleteFile(ctx, libRoot, ser.FolderName, mf.RelativePath); err != nil {
		return err
	}

	if _, err := s.store.WriteClient().Chapter.Update().
		Where(chapter.MediaFileIDEQ(mf.ID)).
		ClearMediaFile().
		Save(ctx); err != nil {
		return fmt.Errorf("clear chapter media_file_id: %w", err)
	}

	if err := s.store.WriteClient().MediaFile.DeleteOneID(mf.ID).Exec(ctx); err != nil && !ent.IsNotFound(err) {
		return fmt.Errorf("delete media_file row: %w", err)
	}

	ev := s.store.WriteClient().HistoryEvent.Create().
		SetSeriesID(ser.ID).
		SetEventType(historyevent.EventTypeDeleted).
		SetReleaseTitle(mf.ReleaseTitle).
		SetQualityTier(string(mf.QualityTier)).
		SetLanguageCode(mf.LanguageCode).
		SetDetailsJSON(map[string]any{"relative_path": mf.RelativePath})
	if chapterID != nil {
		ev.SetChapterID(*chapterID)
	}
	if _, err := ev.Save(ctx); err != nil {
		s.logger.Warn("failed recording deleted history event", slog.String("error", err.Error()))
	}

	return nil
}

func applyArchiveSeasonOffsets(season *int, resolved *media.ResolvedArchiveNumbers, seasonOffsets map[int]int) {
	if resolved.IsVolumePack || resolved.FromComicInfo || resolved.ChapterStart == nil || season == nil || len(seasonOffsets) == 0 {
		return
	}
	absStart := domain.ApplySeasonOffset(season, *resolved.ChapterStart, seasonOffsets)
	if absStart == *resolved.ChapterStart {
		return
	}
	resolved.ChapterStart = &absStart
	if resolved.ChapterEnd != nil {
		absEnd := domain.ApplySeasonOffset(season, *resolved.ChapterEnd, seasonOffsets)
		resolved.ChapterEnd = &absEnd
	}
}

func scanSeriesFolder(libRoot *os.Root, folderName string, seasonOffsets map[int]int) (found []scannedArchive, warnings []string) {
	cleanFolder, err := media.ValidateArchiveEntryPath(folderName)
	if err != nil {
		return nil, []string{fmt.Sprintf("invalid series folder %q: %v", folderName, err)}
	}

	if _, err := libRoot.Stat(cleanFolder); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, []string{fmt.Sprintf("stat %q: %v", cleanFolder, err)}
	}

	limits := media.DefaultArchiveLimits()
	_ = fs.WalkDir(libRoot.FS(), cleanFolder, func(relPath string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			warnings = append(warnings, fmt.Sprintf("walk %q: %v", relPath, wErr))
			return nil
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if _, ok := media.FormatFromFilename(d.Name()); !ok {
			return nil
		}

		info, iErr := media.InspectArchive(libRoot, relPath, limits)
		if iErr != nil {
			warnings = append(warnings, fmt.Sprintf("skip %q: %v", relPath, iErr))
			return nil
		}

		found = append(found, buildScannedArchive(relPath, info, seasonOffsets))
		return nil
	})

	return found, warnings
}

func buildScannedArchive(relPath string, info *media.ArchiveInfo, seasonOffsets map[int]int) scannedArchive {
	parsed := domain.ParseReleaseTitle(path.Base(relPath))
	resolved := media.ResolveArchiveNumbers(parsed, info.ComicInfo)
	applyArchiveSeasonOffsets(parsed.SeasonNumber, &resolved, seasonOffsets)
	tier := parsed.QualityTier
	if resolved.IsVolumePack {
		tier = tier.ToVolumeTier()
	}
	if info.ComicInfo != nil {
		if hint, ok := info.ComicInfo.QualityTierHint(); ok {
			tier = hint
		} else if info.ComicInfo.HasOfficialPublisher() {
			tier = tier.ToOfficialTier()
		}
	}

	out := scannedArchive{
		relPath:       relPath,
		info:          info,
		parsed:        parsed,
		chKind:        resolved.ChapterKind,
		volNum:        resolved.VolumeStart,
		volEnd:        resolved.VolumeEnd,
		chStart:       resolved.ChapterStart,
		chEnd:         resolved.ChapterEnd,
		isVol:         resolved.IsVolumePack,
		fromComicInfo: resolved.FromComicInfo,
		qualityTier:   tier,
		lang:          parsed.LanguageCode,
		group:         parsed.ScanlatorGroup,
	}

	if info.ComicInfo == nil {
		return out
	}

	ci := info.ComicInfo
	out.comicSeries = ci.Series
	if ci.Title != "" {
		out.title = ci.Title
	}
	if ci.LanguageISO != "" {
		out.lang = domain.NormalizeLanguage(ci.LanguageISO)
	}
	if ci.ScanInformation != "" && out.group == "" {
		out.group = ci.ScanInformation
	}

	return out
}

func (s *Service) reconcileScannedFiles(ctx context.Context, ser *ent.Series, scanned []scannedArchive, res *ScanResult) error {
	existingFiles, err := s.store.ReadClient().MediaFile.Query().
		Where(mediafile.SeriesIDEQ(ser.ID)).
		All(ctx)
	if err != nil {
		return fmt.Errorf("load existing media files: %w", err)
	}

	existingByPath := make(map[string]*ent.MediaFile, len(existingFiles))
	for _, mf := range existingFiles {
		existingByPath[mf.RelativePath] = mf
	}

	titleSet := buildSeriesTitleSet(ser)
	seenPaths := make(map[string]struct{}, len(scanned))
	for _, item := range scanned {
		seenPaths[item.relPath] = struct{}{}
		s.reconcileOneScannedFile(ctx, ser.ID, titleSet, item, existingByPath[item.relPath], res)
	}

	return s.pruneStaleMediaFiles(ctx, existingByPath, seenPaths, res)
}

func (s *Service) reconcileOneScannedFile(ctx context.Context, seriesID uuid.UUID, titleSet []string, item scannedArchive, existing *ent.MediaFile, res *ScanResult) {
	if existing != nil && existing.MatchSource == mediafile.MatchSourceManual {
		if preserved := s.refreshManualMediaFile(ctx, existing, item, res); preserved {
			return
		}
	}

	mf, uErr := s.upsertMediaFile(ctx, seriesID, item, existing)
	if uErr != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("upsert %q: %v", item.relPath, uErr))
		return
	}
	res.FilesUpserted++

	if existing != nil {
		// Clear previous automatic chapter links so re-scans self-heal if classification changes
		// (e.g. a volume pack previously mis-linked to a single chapter).
		if _, clrErr := s.store.WriteClient().Chapter.Update().
			Where(chapter.SeriesIDEQ(seriesID), chapter.MediaFileIDEQ(mf.ID)).
			ClearMediaFile().
			Save(ctx); clrErr != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("clear stale links %q: %v", item.relPath, clrErr))
			return
		}
	}

	outcome, mErr := s.linkScannedFileToChapters(ctx, seriesID, mf, item)
	if mErr != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("link %q: %v", item.relPath, mErr))
		return
	}

	confidence, source := computeMatchConfidence(titleSet, item, outcome.matched, outcome.createdDiskChapter)
	if _, cErr := s.store.WriteClient().MediaFile.UpdateOneID(mf.ID).
		SetMatchConfidence(confidence).
		SetMatchSource(source).
		Save(ctx); cErr != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("update confidence %q: %v", item.relPath, cErr))
	}

	res.ChaptersMatched += outcome.chaptersLinked
	if !outcome.matched {
		res.UnmatchedFiles++
	}
}

func (s *Service) refreshManualMediaFile(ctx context.Context, existing *ent.MediaFile, item scannedArchive, res *ScanResult) bool {
	linkedCount, err := s.store.ReadClient().Chapter.Query().
		Where(chapter.MediaFileIDEQ(existing.ID)).
		Count(ctx)
	if err != nil {
		return false
	}

	isManualVolumeLock := existing.IsVolumePack && existing.VolumeNumber != nil
	if linkedCount == 0 && !isManualVolumeLock {
		return false
	}

	if _, uErr := s.store.WriteClient().MediaFile.UpdateOneID(existing.ID).
		SetFileFormat(mediafile.FileFormat(item.info.Format)).
		SetSizeBytes(item.info.SizeBytes).
		SetPageCount(item.info.PageCount).
		Save(ctx); uErr != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("refresh manual %q: %v", item.relPath, uErr))
	}
	res.FilesUpserted++
	res.ChaptersMatched += linkedCount

	return true
}

func (s *Service) pruneStaleMediaFiles(ctx context.Context, existingByPath map[string]*ent.MediaFile, seenPaths map[string]struct{}, res *ScanResult) error {
	for relPath, mf := range existingByPath {
		if _, ok := seenPaths[relPath]; ok {
			continue
		}
		if _, err := s.store.WriteClient().Chapter.Update().
			Where(chapter.MediaFileIDEQ(mf.ID)).
			ClearMediaFile().
			Save(ctx); err != nil {
			return fmt.Errorf("clear stale chapter link: %w", err)
		}
		if err := s.store.WriteClient().MediaFile.DeleteOneID(mf.ID).Exec(ctx); err != nil {
			return fmt.Errorf("delete stale media file %q: %w", relPath, err)
		}
		res.FilesRemoved++
	}

	return nil
}

func (s *Service) upsertMediaFile(ctx context.Context, seriesID uuid.UUID, item scannedArchive, existing *ent.MediaFile) (*ent.MediaFile, error) {
	if existing != nil {
		return s.updateMediaFile(ctx, existing, item)
	}

	return s.createMediaFile(ctx, seriesID, item)
}

func (s *Service) updateMediaFile(ctx context.Context, existing *ent.MediaFile, item scannedArchive) (*ent.MediaFile, error) {
	tier := preserveOrUpgradeQualityTier(domain.QualityTier(existing.QualityTier), item.qualityTier)
	u := s.store.WriteClient().MediaFile.UpdateOneID(existing.ID).
		SetFileFormat(mediafile.FileFormat(item.info.Format)).
		SetSizeBytes(item.info.SizeBytes).
		SetPageCount(item.info.PageCount).
		SetQualityTier(mediafile.QualityTier(tier)).
		SetLanguageCode(item.lang).
		SetScanlatorGroup(item.group).
		SetIsVolumePack(item.isVol).
		SetReleaseTitle(path.Base(item.relPath))

	if item.volNum != nil {
		u.SetVolumeNumber(*item.volNum)
	} else {
		u.ClearVolumeNumber()
	}
	if item.chStart != nil {
		u.SetChapterStart(*item.chStart)
	} else {
		u.ClearChapterStart()
	}
	if item.chEnd != nil {
		u.SetChapterEnd(*item.chEnd)
	} else {
		u.ClearChapterEnd()
	}

	return u.Save(ctx)
}

// preserveOrUpgradeQualityTier prevents disk rescans from downgrading an already-classified
// Official Digital (or manually edited) MediaFile back to a generic filename-parsed tier.
func preserveOrUpgradeQualityTier(existing, scanned domain.QualityTier) domain.QualityTier {
	if existing == "" {
		return scanned
	}
	if scanned.IsOfficial() && !existing.IsOfficial() {
		return scanned
	}
	if scanned.IsVolumeTier() && !existing.IsVolumeTier() {
		if existing.IsOfficial() {
			return scanned.ToOfficialTier()
		}
		return scanned
	}
	return existing
}

func (s *Service) createMediaFile(ctx context.Context, seriesID uuid.UUID, item scannedArchive) (*ent.MediaFile, error) {
	c := s.store.WriteClient().MediaFile.Create().
		SetSeriesID(seriesID).
		SetRelativePath(item.relPath).
		SetFileFormat(mediafile.FileFormat(item.info.Format)).
		SetSizeBytes(item.info.SizeBytes).
		SetPageCount(item.info.PageCount).
		SetQualityTier(mediafile.QualityTier(item.qualityTier)).
		SetLanguageCode(item.lang).
		SetScanlatorGroup(item.group).
		SetIsVolumePack(item.isVol).
		SetReleaseTitle(path.Base(item.relPath))

	if item.volNum != nil {
		c.SetVolumeNumber(*item.volNum)
	}
	if item.chStart != nil {
		c.SetChapterStart(*item.chStart)
	}
	if item.chEnd != nil {
		c.SetChapterEnd(*item.chEnd)
	}

	return c.Save(ctx)
}

func (s *Service) linkScannedFileToChapters(ctx context.Context, seriesID uuid.UUID, mf *ent.MediaFile, item scannedArchive) (scanLinkOutcome, error) {
	if item.isVol && item.volNum != nil {
		linked, matchedVol, lErr := s.linkVolumePackToChapters(ctx, seriesID, mf.ID, *item.volNum, item.volEnd)
		return scanLinkOutcome{
			chaptersLinked: linked,
			matched:        matchedVol,
		}, lErr
	}

	if item.chStart != nil {
		chEnd := *item.chStart
		if item.chEnd != nil && *item.chEnd >= *item.chStart {
			chEnd = *item.chEnd
		}
		n, createdDisk, lErr := s.linkChapterRangeToMediaFile(ctx, seriesID, mf.ID, item, *item.chStart, chEnd)
		return scanLinkOutcome{
			chaptersLinked:     n,
			matched:            n > 0,
			createdDiskChapter: createdDisk,
		}, lErr
	}

	return scanLinkOutcome{}, nil
}

func buildSeriesTitleSet(ser *ent.Series) []string {
	candidates := []string{ser.TitleCanonical, ser.TitleRomaji, ser.TitleNative, ser.FolderName}
	for _, a := range ser.Edges.Aliases {
		candidates = append(candidates, a.Alias)
	}

	seen := make(map[string]struct{}, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, raw := range candidates {
		norm := domain.NormalizeTitle(raw)
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}

	return out
}

func titleSimilarityBonus(seriesTitles []string, candidate string) int {
	norm := domain.NormalizeTitle(candidate)
	if norm == "" {
		return 0
	}

	if slices.Contains(seriesTitles, norm) {
		return 15
	}
	for _, t := range seriesTitles {
		if strings.Contains(t, norm) || strings.Contains(norm, t) {
			return 8
		}
	}

	return 0
}

func computeMatchConfidence(seriesTitles []string, item scannedArchive, matched, createdDiskChapter bool) (int, mediafile.MatchSource) {
	if !matched {
		return 0, mediafile.MatchSourceUnmatched
	}

	if item.fromComicInfo {
		score := 90
		if item.comicSeries == "" {
			score += 5
		} else if bonus := titleSimilarityBonus(seriesTitles, item.comicSeries); bonus >= 15 {
			score += 10
		} else if bonus > 0 {
			score += 5
		}
		return min(score, 100), mediafile.MatchSourceComicinfo
	}

	score := 75
	if item.parsed.UsedDashFallback {
		score = 70
	}
	score += titleSimilarityBonus(seriesTitles, item.parsed.SeriesTitle)
	if !createdDiskChapter {
		score += 5
	}

	return min(score, 95), mediafile.MatchSourceFilename
}

func (s *Service) linkVolumePackToChapters(ctx context.Context, seriesID, mediaFileID uuid.UUID, vStart float64, vEndPtr *float64) (linked int, matchedVolume bool, err error) {
	vEnd := vStart
	if vEndPtr != nil && *vEndPtr >= vStart {
		vEnd = *vEndPtr
	}

	vols, err := s.store.ReadClient().Volume.Query().
		Where(
			volume.SeriesIDEQ(seriesID),
			volume.VolumeNumberGTE(vStart),
			volume.VolumeNumberLTE(vEnd),
		).
		All(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("query matching volumes: %w", err)
	}
	if len(vols) == 0 && vEnd == vStart {
		// Single volume pack on disk beyond canonical metadata volume list: create the Volume row.
		vol, vErr := s.ensureVolume(ctx, seriesID, vStart)
		if vErr != nil {
			return 0, false, fmt.Errorf("ensure disk volume %v: %w", vStart, vErr)
		}
		vols = []*ent.Volume{vol}
	}
	if len(vols) == 0 {
		return 0, false, nil
	}

	volIDs := make([]uuid.UUID, 0, len(vols))
	for _, v := range vols {
		volIDs = append(volIDs, v.ID)
	}

	n, err := s.store.WriteClient().Chapter.Update().
		Where(
			chapter.SeriesIDEQ(seriesID),
			chapter.VolumeIDIn(volIDs...),
		).
		SetMediaFileID(mediaFileID).
		Save(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("link volume pack chapters: %w", err)
	}

	return n, true, nil
}

func (s *Service) linkChapterRangeToMediaFile(ctx context.Context, seriesID, mediaFileID uuid.UUID, item scannedArchive, chStart, chEnd float64) (int, bool, error) {
	n, err := s.store.WriteClient().Chapter.Update().
		Where(
			chapter.SeriesIDEQ(seriesID),
			chapter.ChapterKindEQ(chapter.ChapterKind(item.chKind)),
			chapter.NumberNumericGTE(chStart),
			chapter.NumberNumericLTE(chEnd),
		).
		SetMediaFileID(mediaFileID).
		Save(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("link chapters in range: %w", err)
	}
	if n > 0 || chStart != chEnd {
		return n, false, nil
	}

	// Single disk chapter absent from canonical metadata: create a disk-sourced Chapter row.
	var volID *uuid.UUID
	if item.volNum != nil {
		vol, vErr := s.ensureVolume(ctx, seriesID, *item.volNum)
		if vErr == nil {
			volID = &vol.ID
		}
	}

	b := s.store.WriteClient().Chapter.Create().
		SetSeriesID(seriesID).
		SetChapterKind(chapter.ChapterKind(item.chKind)).
		SetNumberNumeric(chStart).
		SetNumberDisplay(domain.FormatChapterNumber(chStart)).
		SetTitle(item.title).
		SetMonitored(true).
		SetMetadataSource(chapter.MetadataSourceDisk).
		SetMediaFileID(mediaFileID)
	if volID != nil {
		b.SetVolumeID(*volID)
	}

	if _, err := b.Save(ctx); err != nil {
		return 0, false, fmt.Errorf("create disk chapter %v: %w", chStart, err)
	}

	return 1, true, nil
}

func (s *Service) ensureVolume(ctx context.Context, seriesID uuid.UUID, volNum float64) (*ent.Volume, error) {
	existing, err := s.store.ReadClient().Volume.Query().
		Where(volume.SeriesIDEQ(seriesID), volume.VolumeNumberEQ(volNum)).
		Only(ctx)
	if err == nil {
		return existing, nil
	}
	if !ent.IsNotFound(err) {
		return nil, err
	}

	return s.store.WriteClient().Volume.Create().
		SetSeriesID(seriesID).
		SetVolumeNumber(volNum).
		SetVolumeDisplay(domain.FormatChapterNumber(volNum)).
		SetMonitored(true).
		Save(ctx)
}

// WriteSidecarsBestEffort writes Komga/Kavita series.json and cover.webp into a series folder inside libRoot.
func (s *Service) WriteSidecarsBestEffort(libRoot *os.Root, ser *ent.Series) {
	s.writeSidecarsBestEffort(libRoot, ser)
}

func (s *Service) writeSidecarsBestEffort(libRoot *os.Root, ser *ent.Series) {
	year := 0
	if ser.StartYear != nil {
		year = *ser.StartYear
	}

	var coverBytes []byte
	if ser.CoverKey != "" && s.covers != nil {
		if rc, err := s.covers.Open(ser.CoverKey); err == nil {
			coverBytes, _ = io.ReadAll(io.LimitReader(rc, 10<<20))
			_ = rc.Close()
		}
	}

	meta := media.SeriesSidecarMeta{
		Metadata: media.SeriesSidecarBody{
			Type:        "comicSeries",
			Name:        ser.TitleCanonical,
			Description: ser.SynopsisHTML,
			Year:        year,
			Status:      string(ser.PublicationStatus),
		},
	}

	if err := media.WriteSeriesSidecars(libRoot, ser.FolderName, meta, coverBytes); err != nil {
		s.logger.Warn("failed writing series sidecars",
			slog.String("series", ser.TitleCanonical),
			slog.String("error", err.Error()),
		)
	}
}
