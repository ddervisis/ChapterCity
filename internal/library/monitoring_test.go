package library_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/library"
)

func TestApplySeriesMonitoringPresets(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, tmpDir, alID := newTestLibraryService(t)
	libID, _, _ := seedExistingDiskLibrary(t, svc, tmpDir)

	// Import existing folder: Vol 1 covers Ch 1 & 2 (Owned), plus disk Ch 3 (Owned).
	// Then delete Ch 3 file so Ch 1 & 2 are Owned and Ch 3 is Missing.
	added, _, err := svc.ImportExistingFolder(ctx, newImportInput(libID, alID))
	if err != nil {
		t.Fatalf("ImportExistingFolder: %v", err)
	}
	detail, _ := svc.GetSeriesDetail(ctx, added.ID)
	ch3ID := findChapterIDByDisplay(t, detail, "3")
	if err := svc.DeleteChapterFile(ctx, ch3ID); err != nil {
		t.Fatalf("DeleteChapterFile(ch3): %v", err)
	}

	tests := []struct {
		name          string
		preset        domain.BulkMonitorPreset
		wantMonitored int
	}{
		{name: "none", preset: domain.BulkMonitorNone, wantMonitored: 0},
		{name: "all", preset: domain.BulkMonitorAll, wantMonitored: 3},
		{name: "missing only (ch 3)", preset: domain.BulkMonitorMissing, wantMonitored: 1},
		{name: "existing only (ch 1 & 2)", preset: domain.BulkMonitorExisting, wantMonitored: 2},
		{name: "first volume (vol 1 -> ch 1 & 2)", preset: domain.BulkMonitorFirst, wantMonitored: 2},
		{name: "latest volume (vol 1 -> ch 1 & 2)", preset: domain.BulkMonitorLatest, wantMonitored: 2},
		{name: "future only (unmonitors existing)", preset: domain.BulkMonitorFuture, wantMonitored: 0},
		{name: "no change preserves 0", preset: domain.BulkMonitorNoChange, wantMonitored: 0},
	}

	for _, tc := range tests {
		got, err := svc.ApplySeriesMonitoring(ctx, added.ID, tc.preset)
		if err != nil {
			t.Fatalf("ApplySeriesMonitoring(%s): %v", tc.name, err)
		}
		if got != tc.wantMonitored {
			t.Fatalf("ApplySeriesMonitoring(%s) = %d monitored chapters, want %d", tc.name, got, tc.wantMonitored)
		}
	}
}

func TestHideDecimalChaptersAcrossCountsMonitoringWantedAndCalendar(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	relDate := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	svc, sid := seedDecimalTestSeries(t, relDate)

	// 1. Global OFF (default): all 6 rows shown, but Owned/Total counts exclude decimals (1 / 3, never 2 / 6).
	detailShow, err := svc.GetSeriesDetail(ctx, sid)
	if err != nil {
		t.Fatalf("GetSeriesDetail(show): %v", err)
	}
	if detailShow.OwnedChapters != 1 || detailShow.TotalChapters != 3 {
		t.Fatalf("Owned/Total(show) = %d/%d, want 1/3 (decimals never counted)", detailShow.OwnedChapters, detailShow.TotalChapters)
	}
	if len(detailShow.VolumeGroups[0].Chapters) != 6 {
		t.Fatalf("visible chapters(show) = %d, want 6", len(detailShow.VolumeGroups[0].Chapters))
	}

	// 2. Enable global HideDecimalChapters: unowned 2.1 & 2.5 disappear; owned 1.5 stays visible.
	mm, _ := svc.GetMediaManagementSettings(ctx)
	mm.HideDecimalChapters = true
	if err := svc.UpdateMediaManagementSettings(ctx, mm); err != nil {
		t.Fatalf("UpdateMediaManagementSettings: %v", err)
	}

	assertHiddenDecimalCountsAndMonitoring(t, svc, sid)
	assertHiddenDecimalWantedCalendarAndOverride(t, svc, sid, relDate)
}

func seedDecimalTestSeries(t *testing.T, relDate time.Time) (*library.Service, [16]byte) {
	t.Helper()
	ctx := t.Context()

	tmpDir := t.TempDir()
	store, err := db.Open(ctx, filepath.Join(tmpDir, "hide-decimals.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	svc, err := library.NewService(ctx, store, nil, nil, nil)
	if err != nil {
		t.Fatalf("library.NewService: %v", err)
	}
	qps, _ := svc.ListQualityProfiles(ctx)
	lib, err := svc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "DecimalLib",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, err := store.WriteClient().Series.Create().
		SetLibraryID(lib.ID).
		SetQualityProfileID(qps[0].ID).
		SetSlug("iron-lantern-dec").
		SetFolderName("Iron Lantern").
		SetTitleCanonical("Iron Lantern").
		SetGenresJSON([]string{}).
		SetExtraMetaJSON(domain.SeriesExtraMeta{}).
		SetMonitored(true).
		Save(ctx)
	if err != nil {
		t.Fatalf("create series: %v", err)
	}

	mf1, _ := store.WriteClient().MediaFile.Create().SetSeriesID(ser.ID).SetRelativePath("Ch 1.cbz").SetFileFormat(mediafile.FileFormatCbz).SetQualityTier(mediafile.QualityTierDirectWebChapter).SetSizeBytes(100).Save(ctx)
	mf15, _ := store.WriteClient().MediaFile.Create().SetSeriesID(ser.ID).SetRelativePath("Ch 1.5.cbz").SetFileFormat(mediafile.FileFormatCbz).SetQualityTier(mediafile.QualityTierDirectWebChapter).SetSizeBytes(100).Save(ctx)

	for _, spec := range []struct {
		num float64
		id  int
	}{
		{1, 1}, {1.5, 15}, {2, 0}, {2.1, 0}, {2.5, 0}, {3, 0},
	} {
		b := store.WriteClient().Chapter.Create().
			SetSeriesID(ser.ID).
			SetNumberNumeric(spec.num).
			SetNumberDisplay(domain.FormatChapterNumber(spec.num)).
			SetMonitored(true).
			SetReleasedAt(relDate)
		switch spec.id {
		case 1:
			b = b.SetMediaFileID(mf1.ID)
		case 15:
			b = b.SetMediaFileID(mf15.ID)
		}
		if _, cErr := b.Save(ctx); cErr != nil {
			t.Fatalf("create ch %v: %v", spec.num, cErr)
		}
	}
	return svc, ser.ID
}

func assertHiddenDecimalCountsAndMonitoring(t *testing.T, svc *library.Service, sid [16]byte) {
	t.Helper()
	ctx := t.Context()

	list, err := svc.ListSeries(ctx, library.SeriesListFilter{})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListSeries = %+v, err=%v", list, err)
	}
	if list[0].OwnedChapters != 1 || list[0].TotalChapters != 3 || list[0].MissingMonitored != 2 {
		t.Fatalf("ListSeries counts = owned:%d total:%d missing:%d, want 1/3/2", list[0].OwnedChapters, list[0].TotalChapters, list[0].MissingMonitored)
	}

	detailHide, err := svc.GetSeriesDetail(ctx, sid)
	if err != nil {
		t.Fatalf("GetSeriesDetail(hide): %v", err)
	}
	if detailHide.OwnedChapters != 1 || detailHide.TotalChapters != 3 || len(detailHide.VolumeGroups[0].Chapters) != 4 {
		t.Fatalf("GetSeriesDetail(hide) = owned:%d total:%d rows:%d, want 1/3/4", detailHide.OwnedChapters, detailHide.TotalChapters, len(detailHide.VolumeGroups[0].Chapters))
	}

	monCount, err := svc.ApplySeriesMonitoring(ctx, sid, domain.BulkMonitorMissing)
	if err != nil || monCount != 2 {
		t.Fatalf("ApplySeriesMonitoring(missing) = %d, err=%v, want 2", monCount, err)
	}
}

func assertHiddenDecimalWantedCalendarAndOverride(t *testing.T, svc *library.Service, sid [16]byte, relDate time.Time) {
	t.Helper()
	ctx := t.Context()

	wantedItems, wantedTotal, err := svc.ListWantedMissing(ctx, 1, 50, false, nil, "", "")
	if err != nil || wantedTotal != 2 || len(wantedItems) != 2 {
		t.Fatalf("ListWantedMissing = %d (len %d), err=%v, want 2", wantedTotal, len(wantedItems), err)
	}
	badgeCount, err := svc.CountMissingMonitored(ctx)
	if err != nil || badgeCount != 2 {
		t.Fatalf("CountMissingMonitored = %d, err=%v, want 2", badgeCount, err)
	}

	calEntries, err := svc.ListCalendarEntries(ctx, relDate.AddDate(0, 0, -1), relDate.AddDate(0, 0, 1))
	if err != nil || len(calEntries) != 4 {
		t.Fatalf("ListCalendarEntries = %d entries, err=%v, want 4", len(calEntries), err)
	}

	detailHide, _ := svc.GetSeriesDetail(ctx, sid)
	showOverride := false
	if err := svc.UpdateSeries(ctx, sid, library.UpdateSeriesInput{
		LibraryID:           detailHide.Library.ID,
		QualityProfileID:    detailHide.QualityProfile.ID,
		Monitored:           true,
		HideDecimalChapters: &showOverride,
	}); err != nil {
		t.Fatalf("UpdateSeries(show override): %v", err)
	}
	detailOverride, err := svc.GetSeriesDetail(ctx, sid)
	if err != nil || len(detailOverride.VolumeGroups[0].Chapters) != 6 || detailOverride.TotalChapters != 3 {
		t.Fatalf("GetSeriesDetail(show override) rows=%d total=%d err=%v, want 6 rows and total=3", len(detailOverride.VolumeGroups[0].Chapters), detailOverride.TotalChapters, err)
	}
}
