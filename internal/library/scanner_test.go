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

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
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
	if err := media.PackageCBZ(libRoot, testSampleRomaji+"/Starlight Vol.01 (Digital).cbz", []media.PageInput{{Extension: ".png", Data: pngBytes}}, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: "Starlight", Volume: "1"},
	}); err != nil {
		t.Fatalf("PackageCBZ vol1: %v", err)
	}
	if err := media.PackageCBZ(libRoot, testSampleRomaji+"/Ch.003.cbz", []media.PageInput{{Extension: ".png", Data: pngBytes}}, media.PackageOptions{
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
