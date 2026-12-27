package importer_test

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/downloadclient"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
	"github.com/ddervisis/ChapterCity/internal/importer"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
)

const (
	testExtPNG      = ".png"
	testSeriesTitle = "Starlight Almanac"
)

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 80, G: 120, B: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

type importerTestFixture struct {
	store    *db.Store
	impSvc   *importer.Service
	libDir   string
	dlDir    string
	dlRoot   *os.Root
	seriesID uuid.UUID
	ch1ID    uuid.UUID
	clientID uuid.UUID
}

func newImporterFixture(t *testing.T) importerTestFixture {
	t.Helper()
	ctx := t.Context()
	tmpDir := t.TempDir()
	libDir := filepath.Join(tmpDir, "manga")
	dlDir := filepath.Join(tmpDir, "downloads")
	binDir := filepath.Join(tmpDir, "recycle")
	for _, d := range []string{libDir, dlDir, binDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	store, err := db.Open(ctx, filepath.Join(tmpDir, "imp.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	libSvc, err := library.NewService(ctx, store, nil, nil, nil)
	if err != nil {
		t.Fatalf("library.NewService: %v", err)
	}
	_ = libSvc.UpdateMediaManagementSettings(ctx, library.MediaManagementSettings{
		UseHardlinks:          true,
		RecycleBinPath:        binDir,
		RecycleBinCleanupDays: 7,
	})

	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{Name: "Manga", RootPath: libDir, DefaultQualityProfile: qps[0].ID})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, _ := store.WriteClient().Series.Create().
		SetLibraryID(lib.ID).SetQualityProfileID(qps[0].ID).
		SetSlug("starlight-almanac").SetFolderName("Starlight Almanac").SetTitleCanonical("Starlight Almanac").
		SetGenresJSON([]string{}).SetExtraMetaJSON(domain.SeriesExtraMeta{}).Save(ctx)
	vol1, _ := store.WriteClient().Volume.Create().SetSeriesID(ser.ID).SetVolumeNumber(1).SetVolumeDisplay("1").Save(ctx)
	ch1, _ := store.WriteClient().Chapter.Create().SetSeriesID(ser.ID).SetVolumeID(vol1.ID).SetNumberNumeric(1).SetNumberDisplay("1").SetTitle("Dawn").Save(ctx)
	dlClient, _ := store.WriteClient().DownloadClient.Create().SetName("Test Client").SetKind(downloadclient.KindBuiltinCbz).Save(ctx)

	dlRoot, err := os.OpenRoot(dlDir)
	if err != nil {
		t.Fatalf("OpenRoot dlDir: %v", err)
	}
	t.Cleanup(func() { _ = dlRoot.Close() })

	return importerTestFixture{
		store:    store,
		impSvc:   importer.NewService(store, libSvc, nil, nil),
		libDir:   libDir,
		dlDir:    dlDir,
		dlRoot:   dlRoot,
		seriesID: ser.ID,
		ch1ID:    ch1.ID,
		clientID: dlClient.ID,
	}
}

func TestImportTorrentHardlinkUpgradeAndManualImport(t *testing.T) {
	t.Parallel()

	f := newImporterFixture(t)
	pngBytes := makeTestPNG(t)

	assertDirectMoveImport(t, f, pngBytes)
	assertTorrentHardlinkUpgrade(t, f, pngBytes)
	assertPendingManualImport(t, f, pngBytes)
}

func assertDirectMoveImport(t *testing.T, f importerTestFixture, pngBytes []byte) {
	t.Helper()
	ctx := t.Context()

	if err := media.PackageCBZ(f.dlRoot, "direct-ch1.cbz", []media.PageInput{{Extension: testExtPNG, Data: pngBytes}}, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: testSeriesTitle, Number: "1", Volume: "1"},
	}); err != nil {
		t.Fatalf("PackageCBZ direct: %v", err)
	}
	td, err := f.store.WriteClient().TrackedDownload.Create().
		SetDownloadClientID(f.clientID).SetExternalID("direct-1").SetSeriesID(f.seriesID).SetChapterID(f.ch1ID).
		SetReleaseTitle("Starlight Almanac Ch.1 [SampleGroup]").SetProtocol(trackeddownload.ProtocolDirect).
		SetQualityTier(trackeddownload.QualityTierDirectWebChapter).SetScanlatorGroup("SampleGroup").
		SetOutputPath(filepath.Join(f.dlDir, "direct-ch1.cbz")).SetState(trackeddownload.StateCompleted).Save(ctx)
	if err != nil {
		t.Fatalf("create direct tracked: %v", err)
	}

	res, err := f.impSvc.ImportTrackedDownload(ctx, td.ID, nil)
	if err != nil || res.ImportedFiles != 1 || res.UpgradedFiles != 0 {
		t.Fatalf("ImportTrackedDownload(direct) = %+v, err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(f.dlDir, "direct-ch1.cbz")); !os.IsNotExist(err) {
		t.Fatal("expected direct CBZ moved out of staging")
	}
}

func assertTorrentHardlinkUpgrade(t *testing.T, f importerTestFixture, pngBytes []byte) {
	t.Helper()
	ctx := t.Context()

	if err := media.PackageCBZ(f.dlRoot, "Starlight Almanac Vol.01 (Digital).cbz", []media.PageInput{{Extension: testExtPNG, Data: pngBytes}}, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: testSeriesTitle, Volume: "1"},
	}); err != nil {
		t.Fatalf("PackageCBZ vol1: %v", err)
	}
	td, err := f.store.WriteClient().TrackedDownload.Create().
		SetDownloadClientID(f.clientID).SetExternalID("torrent-v1").SetSeriesID(f.seriesID).
		SetReleaseTitle("Starlight Almanac Vol.01 (Digital) [DigitalGroup]").SetProtocol(trackeddownload.ProtocolTorrent).
		SetQualityTier(trackeddownload.QualityTierOfficialDigitalVolume).SetScanlatorGroup("DigitalGroup").
		SetOutputPath(filepath.Join(f.dlDir, "Starlight Almanac Vol.01 (Digital).cbz")).SetState(trackeddownload.StateCompleted).Save(ctx)
	if err != nil {
		t.Fatalf("create torrent tracked: %v", err)
	}

	res, err := f.impSvc.ImportTrackedDownload(ctx, td.ID, nil)
	if err != nil || res.ImportedFiles != 1 || res.UpgradedFiles != 1 {
		t.Fatalf("ImportTrackedDownload(vol upgrade) = %+v, err=%v", res, err)
	}

	updatedCh1, _ := f.store.ReadClient().Chapter.Query().Where(chapter.IDEQ(f.ch1ID)).WithMediaFile().Only(ctx)
	if updatedCh1.Edges.MediaFile == nil || !updatedCh1.Edges.MediaFile.IsVolumePack {
		t.Fatalf("expected ch1 linked to volume pack, got %+v", updatedCh1.Edges.MediaFile)
	}
	srcStat, _ := os.Stat(filepath.Join(f.dlDir, "Starlight Almanac Vol.01 (Digital).cbz"))
	dstStat, _ := os.Stat(filepath.Join(f.libDir, filepath.FromSlash(updatedCh1.Edges.MediaFile.RelativePath)))
	if !os.SameFile(srcStat, dstStat) {
		t.Fatal("expected torrent volume pack hard-linked with same inode")
	}
}

func assertPendingManualImport(t *testing.T, f importerTestFixture, pngBytes []byte) {
	t.Helper()
	ctx := t.Context()

	if err := media.PackageCBZ(f.dlRoot, "mystery_archive.cbz", []media.PageInput{{Extension: testExtPNG, Data: pngBytes}}, media.PackageOptions{}); err != nil {
		t.Fatalf("PackageCBZ mystery: %v", err)
	}
	td, _ := f.store.WriteClient().TrackedDownload.Create().
		SetDownloadClientID(f.clientID).SetExternalID("myst-1").SetSeriesID(f.seriesID).
		SetReleaseTitle("Mystery Release").SetProtocol(trackeddownload.ProtocolUsenet).
		SetQualityTier(trackeddownload.QualityTierDirectWebChapter).
		SetOutputPath(filepath.Join(f.dlDir, "mystery_archive.cbz")).SetState(trackeddownload.StateCompleted).Save(ctx)

	res, err := f.impSvc.ImportTrackedDownload(ctx, td.ID, nil)
	if err != nil || !res.PendingManual {
		t.Fatalf("expected import_pending for mystery archive, got %+v, err=%v", res, err)
	}
	resManual, err := f.impSvc.ImportTrackedDownload(ctx, td.ID, &importer.ManualTarget{ChapterID: &f.ch1ID})
	if err != nil || resManual.ImportedFiles != 1 {
		t.Fatalf("ManualImport = %+v, err=%v", resManual, err)
	}

	// Verify Usenet CBZ manual import injected ComicInfo.xml into the destination archive.
	libRoot, err := os.OpenRoot(f.libDir)
	if err != nil {
		t.Fatalf("OpenRoot libDir: %v", err)
	}
	defer func() { _ = libRoot.Close() }()
	updatedCh1, _ := f.store.ReadClient().Chapter.Query().Where(chapter.IDEQ(f.ch1ID)).WithMediaFile().Only(ctx)
	info, err := media.InspectArchive(libRoot, updatedCh1.Edges.MediaFile.RelativePath, media.DefaultArchiveLimits())
	if err != nil || info.ComicInfo == nil || info.ComicInfo.Series != "Starlight Almanac" {
		t.Fatalf("expected injected ComicInfo.xml on Usenet CBZ import, got %+v, err=%v", info, err)
	}
}

func writeBatchTestZip(t *testing.T, f importerTestFixture, pngBytes []byte) string {
	t.Helper()
	for _, name := range []string{"inner-ch1.cbz", "inner-unknown.cbz"} {
		if err := media.PackageCBZ(f.dlRoot, name, []media.PageInput{{Extension: testExtPNG, Data: pngBytes}}, media.PackageOptions{}); err != nil {
			t.Fatalf("PackageCBZ %s: %v", name, err)
		}
	}
	cbz1, _ := os.ReadFile(filepath.Join(f.dlDir, "inner-ch1.cbz"))
	cbz2, _ := os.ReadFile(filepath.Join(f.dlDir, "inner-unknown.cbz"))

	batchZipPath := filepath.Join(f.dlDir, "Starlight Almanac Batch.zip")
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for name, payload := range map[string][]byte{
		"Starlight Almanac Ch. 001.cbz": cbz1,
		"unrelated_extra_file.cbz":      cbz2,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zw.Create(%s): %v", name, err)
		}
		if _, err = w.Write(payload); err != nil {
			t.Fatalf("zw.Write(%s): %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zw.Close: %v", err)
	}
	if err := os.WriteFile(batchZipPath, zipBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write batch zip: %v", err)
	}
	return batchZipPath
}

func TestImportNestedZipBatchPartialPendingAndSidecars(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newImporterFixture(t)
	lib, err := f.store.ReadClient().Library.Query().First(ctx)
	if err != nil {
		t.Fatalf("query library: %v", err)
	}
	if _, err := f.store.WriteClient().Library.UpdateOneID(lib.ID).SetWriteSidecarMetadata(true).Save(ctx); err != nil {
		t.Fatalf("enable sidecar metadata: %v", err)
	}

	batchZipPath := writeBatchTestZip(t, f, makeTestPNG(t))

	td, err := f.store.WriteClient().TrackedDownload.Create().
		SetDownloadClientID(f.clientID).SetExternalID("batch-zip-1").SetSeriesID(f.seriesID).
		SetReleaseTitle("Starlight Almanac Batch Pack").SetProtocol(trackeddownload.ProtocolTorrent).
		SetQualityTier(trackeddownload.QualityTierDirectWebChapter).
		SetOutputPath(batchZipPath).SetState(trackeddownload.StateCompleted).Save(ctx)
	if err != nil {
		t.Fatalf("create batch tracked: %v", err)
	}

	res, err := f.impSvc.ImportTrackedDownload(ctx, td.ID, nil)
	if err != nil || res.ImportedFiles != 1 || !res.PendingManual {
		t.Fatalf("expected 1 imported + PendingManual=true for partial batch mismatch, got %+v, err=%v", res, err)
	}

	if _, err := os.Stat(filepath.Join(f.libDir, "Starlight Almanac", "series.json")); err != nil {
		t.Fatalf("expected series.json sidecar written: %v", err)
	}
	if _, err := os.Stat(batchZipPath); err != nil {
		t.Fatalf("expected original seeding batch zip untouched: %v", err)
	}
}

func TestImportRejectsZeroPageCBZ(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newImporterFixture(t)

	// Build a 0-page CBZ containing only ComicInfo.xml and no image pages.
	if err := media.PackageCBZ(f.dlRoot, "empty_chapter.cbz", nil, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: testSeriesTitle, Number: "1"},
	}); err != nil {
		t.Fatalf("PackageCBZ empty: %v", err)
	}

	td, err := f.store.WriteClient().TrackedDownload.Create().
		SetDownloadClientID(f.clientID).SetExternalID("empty-1").SetSeriesID(f.seriesID).SetChapterID(f.ch1ID).
		SetReleaseTitle("Starlight Almanac Ch.1 [Broken]").SetProtocol(trackeddownload.ProtocolDirect).
		SetQualityTier(trackeddownload.QualityTierDirectWebChapter).
		SetOutputPath(filepath.Join(f.dlDir, "empty_chapter.cbz")).SetState(trackeddownload.StateCompleted).Save(ctx)
	if err != nil {
		t.Fatalf("create empty tracked: %v", err)
	}

	res, err := f.impSvc.ImportTrackedDownload(ctx, td.ID, nil)
	if err != nil || !res.PendingManual || res.ImportedFiles != 0 {
		t.Fatalf("expected 0-page CBZ rejected as PendingManual with 0 imported, got %+v, err=%v", res, err)
	}
}

func TestImportVolumeCBZWithComicInfoNumber(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	f := newImporterFixture(t)
	pngBytes := makeTestPNG(t)

	// Add a second chapter under Volume 1 so we prove the volume pack links ALL volume chapters,
	// not just single Chapter 1 (which ComicInfo <Number>1</Number> previously caused).
	ch1, err := f.store.ReadClient().Chapter.Get(ctx, f.ch1ID)
	if err != nil || ch1.VolumeID == nil {
		t.Fatalf("load ch1: %v", err)
	}
	if _, err := f.store.WriteClient().Chapter.Create().
		SetSeriesID(f.seriesID).SetVolumeID(*ch1.VolumeID).
		SetChapterKind(chapter.ChapterKindMain).SetNumberNumeric(2).SetNumberDisplay("2").
		SetTitle("Second Bell").Save(ctx); err != nil {
		t.Fatalf("create ch2: %v", err)
	}

	// Volume CBZ whose embedded ComicInfo.xml puts the volume number in <Number>1</Number>.
	if err := media.PackageCBZ(f.dlRoot, "Starlight Almanac - Vol. 01.cbz", []media.PageInput{{Extension: testExtPNG, Data: pngBytes}}, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: testSeriesTitle, Number: "1"},
	}); err != nil {
		t.Fatalf("PackageCBZ vol1: %v", err)
	}

	td, err := f.store.WriteClient().TrackedDownload.Create().
		SetDownloadClientID(f.clientID).SetExternalID("vol-num-1").SetSeriesID(f.seriesID).
		SetReleaseTitle("Starlight Almanac - Vol. 01").SetProtocol(trackeddownload.ProtocolTorrent).
		SetQualityTier(trackeddownload.QualityTierScanlatorVolume).
		SetOutputPath(filepath.Join(f.dlDir, "Starlight Almanac - Vol. 01.cbz")).SetState(trackeddownload.StateCompleted).Save(ctx)
	if err != nil {
		t.Fatalf("create volume tracked: %v", err)
	}

	res, err := f.impSvc.ImportTrackedDownload(ctx, td.ID, nil)
	if err != nil || res.ImportedFiles != 1 {
		t.Fatalf("ImportTrackedDownload(vol with ComicInfo Number) = %+v, err=%v", res, err)
	}

	chs, err := f.store.ReadClient().Chapter.Query().Where(chapter.SeriesIDEQ(f.seriesID)).WithMediaFile().All(ctx)
	if err != nil || len(chs) < 2 {
		t.Fatalf("query chapters = %d, err=%v", len(chs), err)
	}
	for _, ch := range chs {
		if ch.Edges.MediaFile == nil || !ch.Edges.MediaFile.IsVolumePack {
			t.Fatalf("expected Ch. %s owned via volume pack, got %+v", ch.NumberDisplay, ch.Edges.MediaFile)
		}
	}
}
