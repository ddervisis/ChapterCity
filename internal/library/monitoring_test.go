package library_test

import (
	"testing"

	"github.com/ddervisis/ChapterCity/internal/domain"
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
