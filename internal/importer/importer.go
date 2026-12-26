// Package importer implements Chapter City's Completed Download Importer:
// inspects single archives or nested batch folders strictly via os.Root, matches chapters/volumes,
// hardlinks (torrents) or moves (direct/usenet) using Library naming templates, recycles superseded
// files on upgrade, records HistoryEvent, and supports Manual Import for import_pending items.
package importer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/historyevent"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
	"github.com/ddervisis/ChapterCity/internal/ent/volume"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/notify"
)

// ManualTarget overrides automatic matching during Manual Import from Activity -> Queue.
type ManualTarget struct {
	ChapterID *uuid.UUID
	VolumeID  *uuid.UUID
}

// ImportResult summarizes a completed download import run.
type ImportResult struct {
	ImportedFiles int
	UpgradedFiles int
	PendingManual bool
	Message       string
}

// LibraryAccess defines the narrow library settings, recycling, and sidecar operations needed by the importer.
type LibraryAccess interface {
	GetMediaManagementSettings(ctx context.Context) (library.MediaManagementSettings, error)
	RecycleOrDeleteFile(ctx context.Context, libRoot *os.Root, folderName, relPath string) error
	WriteSidecarsBestEffort(libRoot *os.Root, ser *ent.Series)
}

// Service handles automatic and manual import of completed TrackedDownloads into Libraries.
type Service struct {
	store    *db.Store
	libSvc   LibraryAccess
	notifier notify.Dispatcher
	logger   *slog.Logger
}

// NewService constructs the Completed Download Importer service.
func NewService(store *db.Store, libSvc LibraryAccess, notifier notify.Dispatcher, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}

	return &Service{
		store:    store,
		libSvc:   libSvc,
		notifier: notifier,
		logger:   logger,
	}
}

// ImportTrackedDownload inspects td.OutputPath and imports matched comic archives into the series's Library.
func (s *Service) ImportTrackedDownload(ctx context.Context, trackedID uuid.UUID, manual *ManualTarget) (*ImportResult, error) {
	td, err := s.store.ReadClient().TrackedDownload.Query().
		Where(trackeddownload.IDEQ(trackedID)).
		WithSeries(func(sq *ent.SeriesQuery) {
			sq.WithLibrary()
		}).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: tracked download not found", domain.ErrNotFound)
		}
		return nil, fmt.Errorf("load tracked download: %w", err)
	}
	if td.Edges.Series == nil || td.Edges.Series.Edges.Library == nil {
		return nil, s.failTracked(ctx, td, "series or library missing")
	}
	if strings.TrimSpace(td.OutputPath) == "" {
		return nil, s.markImportPending(ctx, td, "completed download has empty output path")
	}

	_, _ = s.store.WriteClient().TrackedDownload.UpdateOneID(td.ID).
		SetState(trackeddownload.StateImporting).
		SetStatusMessage("Verifying archive integrity…").
		Save(ctx)

	candidates, srcRoot, fromUnpacked, cleanup, err := discoverDownloadArchives(td.OutputPath)
	if err != nil {
		return &ImportResult{PendingManual: true, Message: err.Error()}, s.markImportPending(ctx, td, err.Error())
	}
	defer cleanup()

	if len(candidates) == 0 {
		msg := "no supported .cbz/.cbr/.epub/.pdf files found in download output"
		return &ImportResult{PendingManual: true, Message: msg}, s.markImportPending(ctx, td, msg)
	}

	_, _ = s.store.WriteClient().TrackedDownload.UpdateOneID(td.ID).
		SetStatusMessage("Importing verified archive(s) into library…").
		Save(ctx)

	return s.importCandidates(ctx, td, srcRoot, fromUnpacked, candidates, manual)
}

type discoveredArchive struct {
	relPath string
	info    *media.ArchiveInfo
}

func discoverDownloadArchives(outputPath string) (found []discoveredArchive, srcRoot *os.Root, fromUnpacked bool, cleanup func(), err error) {
	cleanPath := filepath.Clean(strings.TrimSpace(outputPath))
	stat, err := os.Stat(cleanPath)
	if err != nil {
		return nil, nil, false, func() {}, fmt.Errorf("inspect output path: %w", err)
	}

	limits := media.DefaultArchiveLimits()
	if !stat.IsDir() {
		return discoverSingleOutputFile(cleanPath, limits)
	}

	root, err := os.OpenRoot(cleanPath)
	if err != nil {
		return nil, nil, false, func() {}, fmt.Errorf("open download dir root: %w", err)
	}

	found = walkRootArchives(root, limits)
	if len(found) > 0 {
		return found, root, false, func() { _ = root.Close() }, nil
	}

	// If directory contains only nested .zip/.rar batch container(s), unpack safely into a temp staging root.
	unpacked, unpackRoot, unpackCleanup, uErr := unpackNestedBatchInDir(root, limits)
	_ = root.Close()
	if uErr != nil {
		return nil, nil, false, func() {}, uErr
	}

	return unpacked, unpackRoot, true, unpackCleanup, nil
}

func discoverSingleOutputFile(cleanPath string, limits media.ArchiveLimits) (found []discoveredArchive, srcRoot *os.Root, fromUnpacked bool, cleanup func(), err error) {
	parentDir := filepath.Dir(cleanPath)
	base := filepath.Base(cleanPath)
	root, rErr := os.OpenRoot(parentDir)
	if rErr != nil {
		return nil, nil, false, func() {}, fmt.Errorf("open download parent root: %w", rErr)
	}
	info, iErr := media.InspectArchive(root, base, limits)
	if iErr != nil {
		_ = root.Close()
		return nil, nil, false, func() {}, fmt.Errorf("inspect archive %q: %w", base, iErr)
	}
	// If a .zip/.rar contains zero direct image pages, check whether it's a nested batch pack of comic archives.
	if info.PageCount == 0 && isContainerExt(base) {
		unpacked, unpackRoot, unpackCleanup, uErr := unpackSingleBatchArchive(root, base, limits)
		if uErr == nil && len(unpacked) > 0 {
			_ = root.Close()
			return unpacked, unpackRoot, true, unpackCleanup, nil
		}
		if unpackCleanup != nil {
			unpackCleanup()
		}
	}
	if isImageArchiveFormat(info.Format) && info.PageCount == 0 {
		_ = root.Close()
		return nil, nil, false, func() {}, fmt.Errorf("archive %q contains 0 image pages", base)
	}

	return []discoveredArchive{{relPath: base, info: info}}, root, false, func() { _ = root.Close() }, nil
}

func isImageArchiveFormat(f domain.FileFormat) bool {
	return f == domain.FileFormatCBZ || f == domain.FileFormatCBR
}

func isContainerExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	return ext == ".zip" || ext == ".rar"
}

func walkRootArchives(root *os.Root, limits media.ArchiveLimits) []discoveredArchive {
	var found []discoveredArchive
	_ = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return fs.SkipDir
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if _, ok := media.FormatFromFilename(d.Name()); !ok {
			return nil
		}
		info, err := media.InspectArchive(root, rel, limits)
		if err != nil {
			return nil //nolint:nilerr // skip unreadable non-comic files while walking download output.
		}
		// Skip empty/0-page .cbz/.cbr archives (and let nested .zip/.rar batch unpack handle container archives).
		if isImageArchiveFormat(info.Format) && info.PageCount == 0 {
			return nil
		}
		found = append(found, discoveredArchive{relPath: rel, info: info})
		return nil
	})

	return found
}

func unpackSingleBatchArchive(srcRoot *os.Root, relPath string, limits media.ArchiveLimits) ([]discoveredArchive, *os.Root, func(), error) {
	tmpDir, err := os.MkdirTemp("", "chaptercity-batch-*")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create batch unpack dir: %w", err)
	}
	unpackRoot, err := os.OpenRoot(tmpDir)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, nil, fmt.Errorf("open batch unpack root: %w", err)
	}
	cleanup := func() {
		_ = unpackRoot.Close()
		_ = os.RemoveAll(tmpDir)
	}

	if _, err := media.ExtractArchiveSafe(srcRoot, relPath, unpackRoot, limits); err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("unpack nested batch %q: %w", relPath, err)
	}

	found := walkRootArchives(unpackRoot, limits)
	return found, unpackRoot, cleanup, nil
}

func unpackNestedBatchInDir(dirRoot *os.Root, limits media.ArchiveLimits) ([]discoveredArchive, *os.Root, func(), error) {
	tmpDir, err := os.MkdirTemp("", "chaptercity-batch-*")
	if err != nil {
		return nil, nil, func() {}, fmt.Errorf("create batch unpack dir: %w", err)
	}
	unpackRoot, err := os.OpenRoot(tmpDir)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, func() {}, fmt.Errorf("open batch unpack root: %w", err)
	}
	cleanup := func() {
		_ = unpackRoot.Close()
		_ = os.RemoveAll(tmpDir)
	}

	_ = fs.WalkDir(dirRoot.FS(), ".", func(rel string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return fs.SkipDir
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") || !isContainerExt(d.Name()) {
			return nil
		}
		_, _ = media.ExtractArchiveSafe(dirRoot, rel, unpackRoot, limits)
		return nil
	})

	found := walkRootArchives(unpackRoot, limits)
	return found, unpackRoot, cleanup, nil
}

func (s *Service) importCandidates(
	ctx context.Context,
	td *ent.TrackedDownload,
	srcRoot *os.Root,
	fromUnpacked bool,
	candidates []discoveredArchive,
	manual *ManualTarget,
) (*ImportResult, error) {
	ser := td.Edges.Series
	lib := ser.Edges.Library

	libRoot, err := os.OpenRoot(lib.RootPath)
	if err != nil {
		return nil, s.failTracked(ctx, td, "open library root: "+err.Error())
	}
	defer func() { _ = libRoot.Close() }()

	mediaCfg, err := s.libSvc.GetMediaManagementSettings(ctx)
	if err != nil {
		return nil, err
	}

	res := &ImportResult{}
	unmatched := 0

	for _, cand := range candidates {
		target, ok, mErr := s.resolveCandidateTarget(ctx, ser, td, cand, len(candidates) == 1, manual)
		if mErr != nil {
			return nil, s.failTracked(ctx, td, mErr.Error())
		}
		if !ok {
			unmatched++
			continue
		}

		upgraded, pErr := s.placeAndRecordArchive(ctx, ser, libRoot, td, srcRoot, fromUnpacked, cand, target, mediaCfg)
		if pErr != nil {
			return nil, s.failTracked(ctx, td, pErr.Error())
		}
		res.ImportedFiles++
		if upgraded {
			res.UpgradedFiles++
		}
	}

	if res.ImportedFiles > 0 && lib.WriteSidecarMetadata {
		s.libSvc.WriteSidecarsBestEffort(libRoot, ser)
	}
	s.dispatchImportNotification(ctx, ser, lib, td, res)

	if unmatched > 0 {
		msg := fmt.Sprintf("could not match %d archive(s) to canonical chapters/volumes; use Manual Import", unmatched)
		if res.ImportedFiles > 0 {
			msg = fmt.Sprintf("Imported %d file(s), but %d archive(s) could not be matched; use Manual Import", res.ImportedFiles, unmatched)
		}
		res.PendingManual = true
		res.Message = msg
		return res, s.markImportPending(ctx, td, msg)
	}

	msg := fmt.Sprintf("Imported %d file(s)", res.ImportedFiles)
	if res.UpgradedFiles > 0 {
		msg = fmt.Sprintf("Imported %d file(s) (%d upgraded)", res.ImportedFiles, res.UpgradedFiles)
	}
	res.Message = msg

	_, _ = s.store.WriteClient().TrackedDownload.UpdateOneID(td.ID).
		SetState(trackeddownload.StateImported).
		SetProgressPct(100).
		SetStatusMessage(msg).
		Save(ctx)

	return res, nil
}

func (s *Service) dispatchImportNotification(ctx context.Context, ser *ent.Series, lib *ent.Library, td *ent.TrackedDownload, res *ImportResult) {
	if res.ImportedFiles == 0 || s.notifier == nil {
		return
	}
	kind := notify.EventImport
	alsoImported := false
	if res.UpgradedFiles > 0 {
		kind = notify.EventUpgrade
		// Ensure OnImport-only connections (e.g. Komga/Kavita library scans) still fire once without double-sending.
		alsoImported = true
	}
	s.notifier.Dispatch(ctx, notify.Event{
		Kind:         kind,
		AlsoImported: alsoImported,
		SeriesID:     ser.ID.String(),
		SeriesTitle:  ser.TitleCanonical,
		ReleaseTitle: td.ReleaseTitle,
		QualityLabel: domain.QualityTier(td.QualityTier).Label(),
		LibraryName:  lib.Name,
		Message:      fmt.Sprintf("Imported %d file(s) for %s", res.ImportedFiles, ser.TitleCanonical),
	})
}

type resolvedTarget struct {
	isVolumePack bool
	volume       *ent.Volume
	chapters     []*ent.Chapter
	manual       bool
}

func (s *Service) resolveCandidateTarget(
	ctx context.Context,
	ser *ent.Series,
	td *ent.TrackedDownload,
	cand discoveredArchive,
	isSingleFile bool,
	manual *ManualTarget,
) (resolvedTarget, bool, error) {
	if manual != nil {
		return s.resolveExplicitTarget(ctx, ser.ID, manual.VolumeID, manual.ChapterID, true)
	}
	if isSingleFile && (td.VolumeID != nil || td.ChapterID != nil) {
		return s.resolveExplicitTarget(ctx, ser.ID, td.VolumeID, td.ChapterID, false)
	}

	parsed := parseCandidateNumbers(cand)
	if parsed.isVol && parsed.volNum != nil {
		return s.resolveVolumeTargetByNumber(ctx, ser.ID, *parsed.volNum)
	}
	if parsed.chStart != nil {
		end := *parsed.chStart
		if parsed.chEnd != nil && *parsed.chEnd >= *parsed.chStart {
			end = *parsed.chEnd
		}
		return s.resolveChapterRangeTarget(ctx, ser.ID, parsed.kind, *parsed.chStart, end)
	}

	return resolvedTarget{}, false, nil
}

type candidateNumbers struct {
	kind    domain.ChapterKind
	volNum  *float64
	chStart *float64
	chEnd   *float64
	isVol   bool
}

func parseCandidateNumbers(cand discoveredArchive) candidateNumbers {
	parsed := domain.ParseReleaseTitle(path.Base(cand.relPath))
	out := candidateNumbers{
		kind:    parsed.ChapterKind,
		volNum:  parsed.VolumeStart,
		chStart: parsed.ChapterStart,
		chEnd:   parsed.ChapterEnd,
		isVol:   parsed.IsVolumePack,
	}
	if cand.info.ComicInfo == nil {
		return out
	}

	ci := cand.info.ComicInfo
	if v, err := strconv.ParseFloat(strings.TrimSpace(ci.Volume), 64); err == nil && v >= 0 {
		out.volNum = &v
	}
	if ch, err := strconv.ParseFloat(strings.TrimSpace(ci.Number), 64); err == nil {
		out.chStart = &ch
		out.chEnd = &ch
		out.isVol = false
	}

	return out
}

func (s *Service) resolveExplicitTarget(ctx context.Context, seriesID uuid.UUID, volID, chID *uuid.UUID, isManual bool) (resolvedTarget, bool, error) {
	if volID != nil {
		vol, err := s.store.ReadClient().Volume.Query().
			Where(volume.IDEQ(*volID), volume.SeriesIDEQ(seriesID)).
			WithChapters(func(cq *ent.ChapterQuery) { cq.WithMediaFile() }).
			Only(ctx)
		if err != nil {
			return resolvedTarget{}, false, fmt.Errorf("%w: target volume not found", domain.ErrNotFound)
		}
		return resolvedTarget{isVolumePack: true, volume: vol, chapters: vol.Edges.Chapters, manual: isManual}, true, nil
	}
	if chID != nil {
		ch, err := s.store.ReadClient().Chapter.Query().
			Where(chapter.IDEQ(*chID), chapter.SeriesIDEQ(seriesID)).
			WithVolume().
			WithMediaFile().
			Only(ctx)
		if err != nil {
			return resolvedTarget{}, false, fmt.Errorf("%w: target chapter not found", domain.ErrNotFound)
		}
		return resolvedTarget{volume: ch.Edges.Volume, chapters: []*ent.Chapter{ch}, manual: isManual}, true, nil
	}

	return resolvedTarget{}, false, nil
}

func (s *Service) resolveVolumeTargetByNumber(ctx context.Context, seriesID uuid.UUID, volNum float64) (resolvedTarget, bool, error) {
	vol, err := s.store.ReadClient().Volume.Query().
		Where(volume.SeriesIDEQ(seriesID), volume.VolumeNumberEQ(volNum)).
		WithChapters(func(cq *ent.ChapterQuery) { cq.WithMediaFile() }).
		First(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return resolvedTarget{}, false, nil
		}
		return resolvedTarget{}, false, err
	}

	return resolvedTarget{isVolumePack: true, volume: vol, chapters: vol.Edges.Chapters}, true, nil
}

func (s *Service) resolveChapterRangeTarget(ctx context.Context, seriesID uuid.UUID, kind domain.ChapterKind, start, end float64) (resolvedTarget, bool, error) {
	chs, err := s.store.ReadClient().Chapter.Query().
		Where(
			chapter.SeriesIDEQ(seriesID),
			chapter.ChapterKindEQ(chapter.ChapterKind(kind)),
			chapter.NumberNumericGTE(start),
			chapter.NumberNumericLTE(end),
		).
		WithVolume().
		WithMediaFile().
		All(ctx)
	if err != nil {
		return resolvedTarget{}, false, err
	}
	if len(chs) == 0 {
		return resolvedTarget{}, false, nil
	}

	return resolvedTarget{volume: chs[0].Edges.Volume, chapters: chs}, true, nil
}

func (s *Service) placeAndRecordArchive(
	ctx context.Context,
	ser *ent.Series,
	libRoot *os.Root,
	td *ent.TrackedDownload,
	srcRoot *os.Root,
	fromUnpacked bool,
	cand discoveredArchive,
	target resolvedTarget,
	mediaCfg library.MediaManagementSettings,
) (upgraded bool, err error) {
	dstRel := renderImportDestPath(ser, td, cand, target, mediaCfg)
	useHardlink := td.Protocol == trackeddownload.ProtocolTorrent && !fromUnpacked && mediaCfg.UseHardlinks
	moveSrc := td.Protocol != trackeddownload.ProtocolTorrent || fromUnpacked

	method, err := library.ImportFile(library.ImportFileOptions{
		SrcRoot:      srcRoot,
		SrcRelPath:   cand.relPath,
		DstRoot:      libRoot,
		DstRelPath:   dstRel,
		UseHardlinks: useHardlink,
		MoveSource:   moveSrc,
	})
	if err != nil {
		return false, fmt.Errorf("place archive %q: %w", dstRel, err)
	}

	s.maybeInjectComicInfo(libRoot, dstRel, ser, td, &cand, target, method)

	oldFiles := collectSupersededFiles(target.chapters, dstRel)
	mf, err := s.upsertImportedMediaFile(ctx, ser.ID, dstRel, td, cand, target)
	if err != nil {
		return false, err
	}

	chIDs := make([]uuid.UUID, 0, len(target.chapters))
	for _, ch := range target.chapters {
		chIDs = append(chIDs, ch.ID)
	}
	if len(chIDs) > 0 {
		if _, err := s.store.WriteClient().Chapter.Update().
			Where(chapter.IDIn(chIDs...)).
			SetMediaFileID(mf.ID).
			Save(ctx); err != nil {
			return false, fmt.Errorf("link imported chapters: %w", err)
		}
	}

	upgraded = s.cleanupSupersededFiles(ctx, libRoot, ser.FolderName, oldFiles)
	s.recordImportHistory(ctx, ser.ID, td, target, dstRel, cand.info.PageCount, upgraded)

	return upgraded, nil
}

// maybeInjectComicInfo injects ComicInfo.xml ONLY on non-hard-linked .cbz imports (Usenet moves,
// unpacked packs, or copied torrent fallbacks); active seeding hard links are never mutated,
// and built-in CBZ downloads already pack ComicInfo.xml.
func (s *Service) maybeInjectComicInfo(
	libRoot *os.Root,
	dstRel string,
	ser *ent.Series,
	td *ent.TrackedDownload,
	cand *discoveredArchive,
	target resolvedTarget,
	method library.ImportMethod,
) {
	if cand.info.Format != domain.FileFormatCBZ || td.Protocol == trackeddownload.ProtocolDirect || method == library.ImportMethodHardlink {
		return
	}
	ci := buildImportComicInfo(ser, td, target, cand.info.PageCount)
	if ciErr := media.InjectComicInfoCBZ(libRoot, dstRel, ci, media.DefaultArchiveLimits()); ciErr != nil {
		s.logger.Warn("ComicInfo.xml injection skipped", slog.String("path", dstRel), slog.String("error", ciErr.Error()))
		return
	}
	if st, stErr := libRoot.Stat(dstRel); stErr == nil {
		cand.info.SizeBytes = st.Size()
	}
}

func renderImportDestPath(ser *ent.Series, td *ent.TrackedDownload, cand discoveredArchive, target resolvedTarget, mediaCfg library.MediaManagementSettings) string {
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(cand.relPath)), ".")
	if ext == "" {
		ext = string(cand.info.Format)
	}

	namingCtx := domain.NamingContext{
		SeriesTitle: ser.TitleCanonical,
		Group:       td.ScanlatorGroup,
		Language:    td.LanguageCode,
		Extension:   ext,
	}
	tmpl := mediaCfg.DefaultChapterTemplate
	if target.isVolumePack {
		tmpl = mediaCfg.DefaultVolumeTemplate
		if target.volume != nil {
			v := target.volume.VolumeNumber
			namingCtx.VolumeNumber = &v
		}
	} else if len(target.chapters) > 0 {
		ch := target.chapters[0]
		n := ch.NumberNumeric
		namingCtx.ChapterNumber = &n
		namingCtx.ChapterTitle = ch.Title
		if target.volume != nil {
			v := target.volume.VolumeNumber
			namingCtx.VolumeNumber = &v
		}
	}

	rendered := domain.RenderNamingTemplate(tmpl, namingCtx)
	// Always place inside the Series's configured folder inside Library root.
	base := path.Base(rendered)
	return path.Join(ser.FolderName, base)
}

func collectSupersededFiles(chapters []*ent.Chapter, newRelPath string) []*ent.MediaFile {
	seen := make(map[uuid.UUID]struct{})
	var out []*ent.MediaFile
	for _, ch := range chapters {
		if ch.Edges.MediaFile == nil || ch.Edges.MediaFile.RelativePath == newRelPath {
			continue
		}
		if _, dup := seen[ch.Edges.MediaFile.ID]; dup {
			continue
		}
		seen[ch.Edges.MediaFile.ID] = struct{}{}
		out = append(out, ch.Edges.MediaFile)
	}

	return out
}

func buildImportComicInfo(ser *ent.Series, td *ent.TrackedDownload, target resolvedTarget, pageCount int) media.ComicInfo {
	ci := media.ComicInfo{
		Series:          ser.TitleCanonical,
		Summary:         ser.SynopsisHTML,
		Writer:          strings.Join(ser.ExtraMetaJSON.Authors, ", "),
		Penciller:       strings.Join(ser.ExtraMetaJSON.Artists, ", "),
		Genre:           strings.Join(ser.GenresJSON, ", "),
		LanguageISO:     domain.NormalizeLanguage(td.LanguageCode),
		PageCount:       pageCount,
		ScanInformation: td.ScanlatorGroup,
		Manga:           "Yes",
	}
	if ser.ReadingMode == "rtl" {
		ci.Manga = "YesAndRightToLeft"
	}
	if ser.AnilistID != nil {
		ci.Web = fmt.Sprintf("https://anilist.co/manga/%d", *ser.AnilistID)
	}
	if target.volume != nil {
		ci.Volume = target.volume.VolumeDisplay
	}
	if !target.isVolumePack && len(target.chapters) > 0 {
		ci.Number = target.chapters[0].NumberDisplay
		ci.Title = target.chapters[0].Title
	}
	return ci
}

type importedMediaFileMeta struct {
	format      mediafile.FileFormat
	sizeBytes   int64
	pageCount   int
	qualityTier mediafile.QualityTier
	language    string
	group       string
	isVolPack   bool
	release     string
	confidence  int
	matchSource mediafile.MatchSource
	volNum      *float64
	chStart     *float64
	chEnd       *float64
}

func buildImportedMediaFileMeta(td *ent.TrackedDownload, cand discoveredArchive, target resolvedTarget) importedMediaFileMeta {
	matchSource := mediafile.MatchSourceFilename
	confidence := 95
	if target.manual {
		matchSource = mediafile.MatchSourceManual
		confidence = 100
	} else if cand.info.ComicInfo != nil {
		matchSource = mediafile.MatchSourceComicinfo
		confidence = 100
	}

	m := importedMediaFileMeta{
		format:      mediafile.FileFormat(cand.info.Format),
		sizeBytes:   cand.info.SizeBytes,
		pageCount:   cand.info.PageCount,
		qualityTier: mediafile.QualityTier(td.QualityTier),
		language:    domain.NormalizeLanguage(td.LanguageCode),
		group:       td.ScanlatorGroup,
		isVolPack:   target.isVolumePack,
		release:     td.ReleaseTitle,
		confidence:  confidence,
		matchSource: matchSource,
	}
	if target.volume != nil {
		v := target.volume.VolumeNumber
		m.volNum = &v
	}
	if len(target.chapters) > 0 && !target.isVolumePack {
		s := target.chapters[0].NumberNumeric
		e := target.chapters[len(target.chapters)-1].NumberNumeric
		m.chStart = &s
		m.chEnd = &e
	}
	return m
}

func (s *Service) upsertImportedMediaFile(
	ctx context.Context,
	seriesID uuid.UUID,
	dstRel string,
	td *ent.TrackedDownload,
	cand discoveredArchive,
	target resolvedTarget,
) (*ent.MediaFile, error) {
	m := buildImportedMediaFileMeta(td, cand, target)

	existing, err := s.store.ReadClient().MediaFile.Query().
		Where(mediafile.SeriesIDEQ(seriesID), mediafile.RelativePathEQ(dstRel)).
		Only(ctx)
	if err == nil {
		u := s.store.WriteClient().MediaFile.UpdateOneID(existing.ID).
			SetFileFormat(m.format).
			SetSizeBytes(m.sizeBytes).
			SetPageCount(m.pageCount).
			SetQualityTier(m.qualityTier).
			SetLanguageCode(m.language).
			SetScanlatorGroup(m.group).
			SetIsVolumePack(m.isVolPack).
			SetReleaseTitle(m.release).
			SetMatchConfidence(m.confidence).
			SetMatchSource(m.matchSource).
			SetNillableVolumeNumber(m.volNum).
			SetNillableChapterStart(m.chStart).
			SetNillableChapterEnd(m.chEnd)
		if m.volNum == nil {
			u.ClearVolumeNumber()
		}
		if m.chStart == nil {
			u.ClearChapterStart().ClearChapterEnd()
		}
		return u.Save(ctx)
	}
	if !ent.IsNotFound(err) {
		return nil, fmt.Errorf("check existing media file %q: %w", dstRel, err)
	}

	return s.store.WriteClient().MediaFile.Create().
		SetSeriesID(seriesID).
		SetRelativePath(dstRel).
		SetFileFormat(m.format).
		SetSizeBytes(m.sizeBytes).
		SetPageCount(m.pageCount).
		SetQualityTier(m.qualityTier).
		SetLanguageCode(m.language).
		SetScanlatorGroup(m.group).
		SetIsVolumePack(m.isVolPack).
		SetReleaseTitle(m.release).
		SetMatchConfidence(m.confidence).
		SetMatchSource(m.matchSource).
		SetNillableVolumeNumber(m.volNum).
		SetNillableChapterStart(m.chStart).
		SetNillableChapterEnd(m.chEnd).
		Save(ctx)
}

func (s *Service) cleanupSupersededFiles(ctx context.Context, libRoot *os.Root, folderName string, oldFiles []*ent.MediaFile) bool {
	upgraded := false
	for _, oldMF := range oldFiles {
		stillLinked, err := s.store.ReadClient().Chapter.Query().
			Where(chapter.MediaFileIDEQ(oldMF.ID)).
			Count(ctx)
		if err != nil || stillLinked > 0 {
			continue
		}
		if err := s.libSvc.RecycleOrDeleteFile(ctx, libRoot, folderName, oldMF.RelativePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.logger.Warn("failed recycling superseded file", slog.String("path", oldMF.RelativePath), slog.String("error", err.Error()))
		}
		_ = s.store.WriteClient().MediaFile.DeleteOneID(oldMF.ID).Exec(ctx)
		upgraded = true
	}

	return upgraded
}

func (s *Service) recordImportHistory(ctx context.Context, seriesID uuid.UUID, td *ent.TrackedDownload, target resolvedTarget, dstRel string, pageCount int, upgraded bool) {
	evType := historyevent.EventTypeImported
	if upgraded {
		evType = historyevent.EventTypeUpgraded
	}
	b := s.store.WriteClient().HistoryEvent.Create().
		SetSeriesID(seriesID).
		SetEventType(evType).
		SetReleaseTitle(td.ReleaseTitle).
		SetQualityTier(string(td.QualityTier)).
		SetLanguageCode(td.LanguageCode).
		SetDetailsJSON(map[string]any{
			"relative_path": dstRel,
			"verified":      true,
			"page_count":    pageCount,
			"protocol":      string(td.Protocol),
		})
	if len(target.chapters) == 1 && !target.isVolumePack {
		b.SetChapterID(target.chapters[0].ID)
	}
	if target.volume != nil {
		b.SetVolumeID(target.volume.ID)
	}
	if _, err := b.Save(ctx); err != nil {
		s.logger.Warn("failed recording import history event", slog.String("error", err.Error()))
	}
}

func (s *Service) markImportPending(ctx context.Context, td *ent.TrackedDownload, msg string) error {
	_, err := s.store.WriteClient().TrackedDownload.UpdateOneID(td.ID).
		SetState(trackeddownload.StateImportPending).
		SetStatusMessage(msg).
		Save(ctx)
	return err
}

func (s *Service) failTracked(ctx context.Context, td *ent.TrackedDownload, msg string) error {
	_, _ = s.store.WriteClient().TrackedDownload.UpdateOneID(td.ID).
		SetState(trackeddownload.StateFailed).
		SetStatusMessage(msg).
		Save(ctx)
	return errors.New(msg)
}
