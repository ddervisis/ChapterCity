package library_test

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/metadata"
)

func samplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 120, G: 180, B: 220, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func openTestRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir %q: %v", dir, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot(%q): %v", dir, err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func TestImportFileHardlinkAndRecycleBinCleanup(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, tmpDir, _ := newTestLibraryService(t)

	dlDir := filepath.Join(tmpDir, "downloads")
	libDir := filepath.Join(tmpDir, "manga")
	binDir := filepath.Join(tmpDir, "recycle")

	srcRoot := openTestRoot(t, dlDir)
	dstRoot := openTestRoot(t, libDir)
	_ = openTestRoot(t, binDir)

	if err := os.WriteFile(filepath.Join(dlDir, "ch1.cbz"), []byte("archive-bytes"), 0o600); err != nil {
		t.Fatalf("write download file: %v", err)
	}

	method, err := library.ImportFile(library.ImportFileOptions{
		SrcRoot:      srcRoot,
		SrcRelPath:   "ch1.cbz",
		DstRoot:      dstRoot,
		DstRelPath:   "Starlight/Ch.001.cbz",
		UseHardlinks: true,
	})
	if err != nil || method != library.ImportMethodHardlink {
		t.Fatalf("ImportFile(hardlink) = %q, %v; want hardlink", method, err)
	}

	srcStat, _ := os.Stat(filepath.Join(dlDir, "ch1.cbz"))
	dstStat, _ := os.Stat(filepath.Join(libDir, "Starlight", "Ch.001.cbz"))
	if !os.SameFile(srcStat, dstStat) {
		t.Fatal("expected destination file to share inode with seeding source")
	}

	if err := svc.UpdateMediaManagementSettings(ctx, library.MediaManagementSettings{
		UseHardlinks:          true,
		RecycleBinPath:        binDir,
		RecycleBinCleanupDays: 7,
	}); err != nil {
		t.Fatalf("UpdateMediaManagementSettings: %v", err)
	}

	if err := svc.RecycleOrDeleteFile(ctx, dstRoot, "Starlight", "Starlight/Ch.001.cbz"); err != nil {
		t.Fatalf("RecycleOrDeleteFile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(libDir, "Starlight", "Ch.001.cbz")); !os.IsNotExist(err) {
		t.Fatal("expected original file removed after recycle")
	}

	recycledPath := filepath.Join(binDir, "Starlight", "Ch.001.cbz")
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	if err := os.Chtimes(recycledPath, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes(%q): %v", recycledPath, err)
	}
	if removed, err := svc.CleanupRecycleBin(ctx); err != nil || removed != 1 {
		t.Fatalf("CleanupRecycleBin() = %d, %v; want 1, nil", removed, err)
	}
}

func seedExistingDiskLibrary(t *testing.T, svc *library.Service, tmpDir string) (libID uuid.UUID, mangaRoot, binDir string) {
	t.Helper()

	ctx := t.Context()
	binDir = filepath.Join(tmpDir, "recycle")
	mangaRoot = filepath.Join(tmpDir, "manga")
	_ = openTestRoot(t, binDir)
	libRoot := openTestRoot(t, mangaRoot)

	if err := svc.UpdateMediaManagementSettings(ctx, library.MediaManagementSettings{
		UseHardlinks:          true,
		RecycleBinPath:        binDir,
		RecycleBinCleanupDays: 7,
	}); err != nil {
		t.Fatalf("UpdateMediaManagementSettings: %v", err)
	}

	qps, _ := svc.ListQualityProfiles(ctx)
	lib, err := svc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manga",
		RootPath:              mangaRoot,
		DefaultQualityProfile: qps[0].ID,
		WriteSidecarMetadata:  true,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}

	pngBytes := samplePNG(t)
	if err := media.PackageCBZ(libRoot, testSampleRomaji+"/Starlight Vol.01 (Digital).cbz", []media.PageInput{{Extension: testExtPNG, Data: pngBytes}}, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: "Starlight", Volume: "1"},
	}); err != nil {
		t.Fatalf("PackageCBZ vol1: %v", err)
	}
	if err := media.PackageCBZ(libRoot, testSampleRomaji+"/Ch.003.cbz", []media.PageInput{{Extension: testExtPNG, Data: pngBytes}}, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: "Starlight", Number: "3", Title: "Disk Chapter"},
	}); err != nil {
		t.Fatalf("PackageCBZ ch3: %v", err)
	}

	return lib.ID, mangaRoot, binDir
}

func TestDiskScannerImportExistingAndRecycleDelete(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, tmpDir, alID := newTestLibraryService(t)
	libID, mangaRoot, binDir := seedExistingDiskLibrary(t, svc, tmpDir)

	unmapped, err := svc.ScanUnmappedFolders(ctx, libID)
	if err != nil || len(unmapped) != 1 || unmapped[0].FolderName != testSampleRomaji || unmapped[0].ArchiveCount != 2 || unmapped[0].ComicInfoSeries != "Starlight" {
		t.Fatalf("ScanUnmappedFolders = %+v, err=%v", unmapped, err)
	}

	added, scanRes, err := svc.ImportExistingFolder(ctx, newImportInput(libID, alID))
	if err != nil {
		t.Fatalf("ImportExistingFolder: %v", err)
	}
	if scanRes.FilesFound != 2 || scanRes.ChaptersMatched != 3 {
		t.Fatalf("scanRes = %+v, want 2 files & 3 chapters matched", scanRes)
	}

	assertImportedSeriesAndRecycle(t, svc, added.ID, mangaRoot, binDir)
}

func assertImportedSeriesAndRecycle(t *testing.T, svc *library.Service, seriesID uuid.UUID, mangaRoot, binDir string) {
	t.Helper()

	ctx := t.Context()
	detail, err := svc.GetSeriesDetail(ctx, seriesID)
	if err != nil || detail.OwnedChapters != 3 || detail.TotalChapters != 3 {
		t.Fatalf("GetSeriesDetail owned=%d total=%d err=%v", detail.OwnedChapters, detail.TotalChapters, err)
	}
	if _, err := os.Stat(filepath.Join(mangaRoot, testSampleRomaji, "series.json")); err != nil {
		t.Fatalf("expected sidecar series.json: %v", err)
	}

	// Chapter 1 is owned via Volume 1 pack: DeleteChapterFile must refuse deleting a whole volume pack.
	ch1ID := findChapterIDByDisplay(t, detail, "1")
	if err := svc.DeleteChapterFile(ctx, ch1ID); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("DeleteChapterFile(volume pack chapter) = %v, want ErrInvalidInput", err)
	}

	// DeleteChapterFile works on a single-chapter archive (Ch 3).
	ch3ID := findChapterIDByDisplay(t, detail, "3")
	if err := svc.DeleteChapterFile(ctx, ch3ID); err != nil {
		t.Fatalf("DeleteChapterFile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(binDir, testSampleRomaji, "Ch.003.cbz")); err != nil {
		t.Fatalf("expected Ch.003.cbz moved to recycle bin: %v", err)
	}

	// DeleteMediaFiles cleanly removes a volume pack and unlinks its covered chapters.
	detailAfterCh3, _ := svc.GetSeriesDetail(ctx, seriesID)
	if len(detailAfterCh3.MediaFiles) != 1 {
		t.Fatalf("expected 1 remaining media file (vol pack), got %d", len(detailAfterCh3.MediaFiles))
	}
	if deleted, err := svc.DeleteMediaFiles(ctx, seriesID, []uuid.UUID{detailAfterCh3.MediaFiles[0].ID}); err != nil || deleted != 1 {
		t.Fatalf("DeleteMediaFiles(vol pack) = %d, %v; want 1, nil", deleted, err)
	}
	detailAfterVol, _ := svc.GetSeriesDetail(ctx, seriesID)
	if detailAfterVol.OwnedChapters != 0 || len(detailAfterVol.MediaFiles) != 0 {
		t.Fatalf("after DeleteMediaFiles owned=%d files=%d, want 0/0", detailAfterVol.OwnedChapters, len(detailAfterVol.MediaFiles))
	}
}

func findChapterIDByDisplay(t *testing.T, detail *library.SeriesDetail, display string) uuid.UUID {
	t.Helper()
	for _, g := range detail.VolumeGroups {
		for _, c := range g.Chapters {
			if c.NumberDisplay == display {
				return c.ID
			}
		}
	}
	t.Fatalf("chapter %q not found in detail", display)
	return uuid.Nil
}

func newImportInput(libID uuid.UUID, alID int) library.ImportExistingInput {
	return library.ImportExistingInput{
		FolderName: testSampleRomaji,
		AddSeriesInput: library.AddSeriesInput{
			LibraryID:      libID,
			AniListID:      &alID,
			MonitoringMode: domain.MonitoringAll,
		},
	}
}

func TestDiskScannerVolumeCBZWithComicInfoNumberAndZeroChapterVolumes(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	tmpDir := t.TempDir()
	store, err := db.Open(ctx, filepath.Join(tmpDir, "chaptercity.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	svc, seriesID, mangaRoot := seedZeroChapterVolumeSeries(t, store, tmpDir)
	writeVolumeCBZRegressionFiles(t, mangaRoot)

	scanRes, err := svc.RescanSeriesDisk(ctx, seriesID)
	if err != nil {
		t.Fatalf("RescanSeriesDisk: %v", err)
	}
	if scanRes.FilesFound != 4 || scanRes.UnmatchedFiles != 0 {
		t.Fatalf("scanRes = %+v, want 4 files and 0 unmatched", scanRes)
	}

	detail, err := svc.GetSeriesDetail(ctx, seriesID)
	if err != nil {
		t.Fatalf("GetSeriesDetail: %v", err)
	}
	assertVolumeCBZScanDetail(t, detail)

	// Simulate pre-fix mis-mapping (Vol. 03 wrongly attached to Ch. 3 as non-volume comicinfo match)
	// and verify RescanSeriesDisk self-heals by detaching Ch. 3 and restoring Volume 3.
	simulateStaleChapterLinkOnVol3(t, store, detail)
	if _, err := svc.RescanSeriesDisk(ctx, seriesID); err != nil {
		t.Fatalf("RescanSeriesDisk(self-heal): %v", err)
	}
	healed, err := svc.GetSeriesDetail(ctx, seriesID)
	if err != nil {
		t.Fatalf("GetSeriesDetail(healed): %v", err)
	}
	assertVolumeCBZScanDetail(t, healed)
	assertListSeriesVolumeComplete(t, svc)
}

func assertListSeriesVolumeComplete(t *testing.T, svc *library.Service) {
	t.Helper()
	ctx := t.Context()
	listed, err := svc.ListSeries(ctx, library.SeriesListFilter{})
	if err != nil || len(listed) != 1 || listed[0].OwnedVolumes != 4 || listed[0].TotalVolumes != 4 || listed[0].MissingMonitored != 0 {
		t.Fatalf("ListSeries = %+v, err=%v; want 4/4 volumes owned & 0 missing", listed, err)
	}
	missing, err := svc.ListSeries(ctx, library.SeriesListFilter{Status: "missing"})
	if err != nil || len(missing) != 0 {
		t.Fatalf("ListSeries(missing) = %+v, err=%v; want 0 (all volumes owned)", missing, err)
	}
}

func TestRefreshSeriesClearsStaleMangaDexChapterVolumes(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	tmpDir := t.TempDir()
	store, err := db.Open(ctx, filepath.Join(tmpDir, "chaptercity.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	alID := 200002
	vol1 := 1.0
	metaStub := &stubMetadata{
		resolved: &metadata.ResolvedSeries{
			AniListID:      &alID,
			TitleCanonical: testStarlightTitle,
			MediaType:      domain.MediaTypeManhwa,
			ReadingMode:    domain.ReadingModeLongStrip,
			Status:         domain.PublicationStatusReleasing,
			Volumes: []metadata.CanonicalVolume{
				{VolumeNumber: 1, VolumeDisplay: "1"},
				{VolumeNumber: 2, VolumeDisplay: "2"},
			},
			Chapters: []metadata.CanonicalChapter{
				{Kind: domain.ChapterKindMain, NumberNumeric: 1, NumberDisplay: "1", VolumeNumber: &vol1, VolumeDisplay: "1", Source: domain.MetadataSourceMangaDex},
				{Kind: domain.ChapterKindMain, NumberNumeric: 45, NumberDisplay: "45", VolumeNumber: &vol1, VolumeDisplay: "1", Source: domain.MetadataSourceMangaDex},
			},
		},
	}

	svc, err := library.NewService(ctx, store, metaStub, stubCovers{}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	qps, _ := svc.ListQualityProfiles(ctx)
	mangaRoot := filepath.Join(tmpDir, "manhwa")
	libRoot := openTestRoot(t, mangaRoot)
	lib, err := svc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manhwa",
		RootPath:              mangaRoot,
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, err := svc.AddSeries(ctx, library.AddSeriesInput{
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		AniListID:        &alID,
		MonitoringMode:   domain.MonitoringAll,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}

	// Scan Vol. 01 so Ch. 1 and Ch. 45 initially link to Vol. 01.
	pages := []media.PageInput{{Extension: testExtPNG, Data: samplePNG(t)}}
	if err := media.PackageCBZ(libRoot, ser.FolderName+"/Starlight Almanac - Vol. 01.cbz", pages, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: testStarlightTitle, Number: "1", Publisher: "Ize Press"},
	}); err != nil {
		t.Fatalf("PackageCBZ: %v", err)
	}
	if _, err := svc.RescanSeriesDisk(ctx, ser.ID); err != nil {
		t.Fatalf("RescanSeriesDisk: %v", err)
	}

	// Now MangaDex metadata drops per-chapter VolumeNumber; RefreshSeries must detach stale VolumeID + volume-pack link.
	metaStub.resolved.Chapters[0].VolumeNumber = nil
	metaStub.resolved.Chapters[0].VolumeDisplay = ""
	metaStub.resolved.Chapters[1].VolumeNumber = nil
	metaStub.resolved.Chapters[1].VolumeDisplay = ""

	if _, err := svc.RefreshSeries(ctx, ser.ID); err != nil {
		t.Fatalf("RefreshSeries: %v", err)
	}

	assertPostRefreshDetachedVolumes(t, svc, ser.ID)
}

func assertPostRefreshDetachedVolumes(t *testing.T, svc *library.Service, seriesID uuid.UUID) {
	t.Helper()
	detail, err := svc.GetSeriesDetail(t.Context(), seriesID)
	if err != nil {
		t.Fatalf("GetSeriesDetail: %v", err)
	}
	if detail.OwnedVolumes != 1 || detail.TotalVolumes != 2 || detail.UnmatchedFiles != 0 || detail.OwnedChapters != 0 {
		t.Fatalf("post-refresh detail = vols %d/%d chs %d/%d unmatched=%d",
			detail.OwnedVolumes, detail.TotalVolumes, detail.OwnedChapters, detail.TotalChapters, detail.UnmatchedFiles)
	}
	for _, g := range detail.VolumeGroups {
		if g.Volume != nil && len(g.Chapters) != 0 {
			t.Fatalf("expected Volume %s to have 0 chapters after refresh, got %d", g.Volume.VolumeDisplay, len(g.Chapters))
		}
	}
}

const (
	testStarlightTitle = "Starlight Almanac"
	testExtPNG         = ".png"
)

func seedZeroChapterVolumeSeries(t *testing.T, store *db.Store, tmpDir string) (*library.Service, uuid.UUID, string) {
	t.Helper()
	ctx := t.Context()
	alID := 200001
	vol1 := 1.0
	metaStub := &stubMetadata{
		resolved: &metadata.ResolvedSeries{
			AniListID:      &alID,
			TitleCanonical: testStarlightTitle,
			MediaType:      domain.MediaTypeManhwa,
			ReadingMode:    domain.ReadingModeLongStrip,
			Status:         domain.PublicationStatusReleasing,
			Volumes: []metadata.CanonicalVolume{
				{VolumeNumber: 1, VolumeDisplay: "1"},
				{VolumeNumber: 2, VolumeDisplay: "2"},
				{VolumeNumber: 3, VolumeDisplay: "3"},
			},
			Chapters: []metadata.CanonicalChapter{
				{Kind: domain.ChapterKindMain, NumberNumeric: 1, NumberDisplay: "1", VolumeNumber: &vol1, VolumeDisplay: "1", Source: domain.MetadataSourceMangaDex},
				{Kind: domain.ChapterKindMain, NumberNumeric: 2, NumberDisplay: "2", VolumeNumber: &vol1, VolumeDisplay: "1", Source: domain.MetadataSourceMangaDex},
				{Kind: domain.ChapterKindMain, NumberNumeric: 3, NumberDisplay: "3", Source: domain.MetadataSourceMangaDex}, // unassigned chapter 3
			},
		},
	}

	svc, err := library.NewService(ctx, store, metaStub, stubCovers{}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	qps, _ := svc.ListQualityProfiles(ctx)
	mangaRoot := filepath.Join(tmpDir, "manhwa")
	_ = openTestRoot(t, mangaRoot)
	lib, err := svc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manhwa",
		RootPath:              mangaRoot,
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, err := svc.AddSeries(ctx, library.AddSeriesInput{
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		AniListID:        &alID,
		MonitoringMode:   domain.MonitoringAll,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}
	return svc, ser.ID, mangaRoot
}

func writeVolumeCBZRegressionFiles(t *testing.T, mangaRoot string) {
	t.Helper()
	libRoot := openTestRoot(t, mangaRoot)
	pngBytes := samplePNG(t)
	pages := []media.PageInput{{Extension: testExtPNG, Data: pngBytes}}

	files := []struct {
		rel string
		ci  media.ComicInfo
	}{
		{
			rel: "Starlight Almanac/Starlight Almanac - Vol. 01.cbz",
			ci:  media.ComicInfo{Series: testStarlightTitle, Volume: "1", Number: "1"},
		},
		{
			rel: "Starlight Almanac/Starlight Almanac - Vol. 02.cbz",
			ci:  media.ComicInfo{Series: testStarlightTitle, Number: "2", Publisher: "Ize Press"},
		},
		{
			rel: "Starlight Almanac/Starlight Almanac - Vol. 03.cbz",
			ci:  media.ComicInfo{Series: testStarlightTitle, Volume: "1", Number: "3"},
		},
		{
			rel: "Starlight Almanac/Starlight Almanac 04.cbz",
			ci:  media.ComicInfo{Series: testStarlightTitle, Format: "Trade Paperback", Number: "4"},
		},
	}
	for _, f := range files {
		ci := f.ci
		if err := media.PackageCBZ(libRoot, f.rel, pages, media.PackageOptions{ComicInfo: &ci}); err != nil {
			t.Fatalf("PackageCBZ(%q): %v", f.rel, err)
		}
	}
}

func assertVolumeCBZScanDetail(t *testing.T, detail *library.SeriesDetail) {
	t.Helper()
	if detail.UnmatchedFiles != 0 {
		t.Fatalf("UnmatchedFiles = %d, want 0", detail.UnmatchedFiles)
	}
	if detail.OwnedChapters != 2 || detail.TotalChapters != 3 {
		t.Fatalf("OwnedChapters/TotalChapters = %d/%d, want 2/3 (Ch. 3 must stay unowned)", detail.OwnedChapters, detail.TotalChapters)
	}
	assertVolumeGroupCoverage(t, detail.VolumeGroups)
	assertVolumeMediaFilesMatched(t, detail)
}

func assertVolumeGroupCoverage(t *testing.T, groups []library.VolumeGroup) {
	t.Helper()
	volFiles := make(map[float64]int)
	for _, g := range groups {
		if g.Volume != nil {
			volFiles[g.Volume.VolumeNumber] = len(g.VolumeFiles)
		}
		for _, ch := range g.Chapters {
			if ch.NumberNumeric == 3 && ch.MediaFileID != nil {
				t.Fatalf("unassigned Ch. 3 was wrongly linked to MediaFile %s", ch.MediaFileID)
			}
		}
	}
	for _, v := range []float64{1, 2, 3, 4} {
		if volFiles[v] != 1 {
			t.Fatalf("Volume %v VolumeFiles count = %d, want 1", v, volFiles[v])
		}
	}
}

func assertVolumeMediaFilesMatched(t *testing.T, detail *library.SeriesDetail) {
	t.Helper()
	if detail.OwnedVolumes != 4 || detail.TotalVolumes != 4 {
		t.Fatalf("OwnedVolumes/TotalVolumes = %d/%d, want 4/4", detail.OwnedVolumes, detail.TotalVolumes)
	}
	for _, mf := range detail.MediaFiles {
		if !mf.IsVolumePack || mf.VolumeNumber == nil || mf.MatchSource != mediafile.MatchSourceComicinfo || mf.MatchConfidence != 100 {
			t.Fatalf("MediaFile %q = (isVol=%v vol=%v src=%s conf=%d), want volume pack comicinfo 100%%",
				mf.RelativePath, mf.IsVolumePack, mf.VolumeNumber, mf.MatchSource, mf.MatchConfidence)
		}
		if *mf.VolumeNumber == 2 && domain.QualityTier(mf.QualityTier) != domain.QualityTierOfficialDigitalVolume {
			t.Fatalf("Vol. 02 with Publisher=Ize Press QualityTier = %q, want official_digital_volume", mf.QualityTier)
		}
		if !domain.QualityTier(mf.QualityTier).IsVolumeTier() {
			t.Fatalf("MediaFile %q QualityTier = %q, want volume tier", mf.RelativePath, mf.QualityTier)
		}
	}
}

func simulateStaleChapterLinkOnVol3(t *testing.T, store *db.Store, detail *library.SeriesDetail) {
	t.Helper()
	ctx := t.Context()
	ch3ID := findChapterIDByDisplay(t, detail, "3")
	var vol3ID uuid.UUID
	for _, mf := range detail.MediaFiles {
		if mf.VolumeNumber != nil && *mf.VolumeNumber == 3 {
			vol3ID = mf.ID
			break
		}
	}
	if vol3ID == uuid.Nil {
		t.Fatal("Vol. 3 MediaFile not found")
	}
	if _, err := store.WriteClient().MediaFile.UpdateOneID(vol3ID).
		SetIsVolumePack(false).ClearVolumeNumber().SetChapterStart(3).SetChapterEnd(3).Save(ctx); err != nil {
		t.Fatalf("corrupt vol3 MediaFile: %v", err)
	}
	if _, err := store.WriteClient().Chapter.UpdateOneID(ch3ID).Where(chapter.IDEQ(ch3ID)).SetMediaFileID(vol3ID).Save(ctx); err != nil {
		t.Fatalf("attach stale Ch. 3 link: %v", err)
	}
}

// TestDiskScannerPreservesOfficialChapterQualityAndReadsComicInfoQualityHint verifies that:
// 1. A .cbz with embedded ChapterCity-Quality: official_digital_chapter in ComicInfo.xml imports as Official Digital Chapter.
// 2. RescanSeriesDisk never downgrades an existing Official Digital Chapter MediaFile back to Direct Web Chapter when filename lacks "Digital".
func TestDiskScannerPreservesOfficialChapterQualityAndReadsComicInfoQualityHint(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	libSvc, tmpDir, alID := newTestLibraryService(t)
	qps, err := libSvc.ListQualityProfiles(ctx)
	if err != nil || len(qps) == 0 {
		t.Fatalf("ListQualityProfiles: err=%v len=%d", err, len(qps))
	}

	rootDir := filepath.Join(tmpDir, "official-manga")
	libRoot := openTestRoot(t, rootDir)
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manga",
		RootPath:              rootDir,
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, err := libSvc.AddSeries(ctx, library.AddSeriesInput{
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		AniListID:        &alID,
		MonitoringMode:   domain.MonitoringAll,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}

	pages := []media.PageInput{{Extension: testExtPNG, Data: samplePNG(t)}}
	ch1CI := media.ComicInfo{Series: ser.TitleCanonical, Number: "1", ScanInformation: "SampleSource"}
	ch1CI.SetQualityTier(domain.QualityTierOfficialDigitalChapter)
	if err := media.PackageCBZ(libRoot, ser.FolderName+"/Ch.001 - [SampleSource].cbz", pages, media.PackageOptions{ComicInfo: &ch1CI}); err != nil {
		t.Fatalf("PackageCBZ ch1: %v", err)
	}
	// Ch. 2 has NO ComicInfo quality hint, then gets promoted via Manage Files; rescan must preserve it.
	if err := media.PackageCBZ(libRoot, ser.FolderName+"/Ch.002 - [SampleSource].cbz", pages, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: ser.TitleCanonical, Number: "2", ScanInformation: "SampleSource"},
	}); err != nil {
		t.Fatalf("PackageCBZ ch2: %v", err)
	}

	if _, err := libSvc.RescanSeriesDisk(ctx, ser.ID); err != nil {
		t.Fatalf("first RescanSeriesDisk: %v", err)
	}
	detail, err := libSvc.GetSeriesDetail(ctx, ser.ID)
	if err != nil {
		t.Fatalf("GetSeriesDetail: %v", err)
	}
	assertChapterFileQuality(t, detail, 1, domain.QualityTierOfficialDigitalChapter)
	ch2MFID := findChapterMediaFileID(t, detail, 2)

	offTier := domain.QualityTierOfficialDigitalChapter
	if _, err := libSvc.UpdateMediaFilesBulk(ctx, ser.ID, []uuid.UUID{ch2MFID}, library.BulkFileUpdate{
		QualityTier: &offTier,
	}); err != nil {
		t.Fatalf("UpdateMediaFilesBulk promote Ch. 2: %v", err)
	}
	if _, err := libSvc.RescanSeriesDisk(ctx, ser.ID); err != nil {
		t.Fatalf("second RescanSeriesDisk: %v", err)
	}
	after, err := libSvc.GetSeriesDetail(ctx, ser.ID)
	if err != nil {
		t.Fatalf("reload SeriesDetail: %v", err)
	}
	assertChapterFileQuality(t, after, 2, domain.QualityTierOfficialDigitalChapter)
}

func assertChapterFileQuality(t *testing.T, detail *library.SeriesDetail, chNum float64, want domain.QualityTier) {
	t.Helper()
	for _, mf := range detail.MediaFiles {
		if mf.ChapterStart != nil && *mf.ChapterStart == chNum {
			if domain.QualityTier(mf.QualityTier) != want {
				t.Fatalf("Ch. %v QualityTier = %q, want %q", chNum, mf.QualityTier, want)
			}
			return
		}
	}
	t.Fatalf("Ch. %v MediaFile not found", chNum)
}

func findChapterMediaFileID(t *testing.T, detail *library.SeriesDetail, chNum float64) uuid.UUID {
	t.Helper()
	for _, mf := range detail.MediaFiles {
		if mf.ChapterStart != nil && *mf.ChapterStart == chNum {
			return mf.ID
		}
	}
	t.Fatalf("Ch. %v MediaFile not found", chNum)
	return uuid.Nil
}
