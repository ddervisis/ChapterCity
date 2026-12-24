package library_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/metadata"
)

const testSampleRomaji = "Hoshikage no Kiroku"

type stubMetadata struct {
	searchResults []metadata.SearchResult
	resolved      *metadata.ResolvedSeries
}

func (s *stubMetadata) Search(_ context.Context, _ string, _ metadata.SearchOptions) ([]metadata.SearchResult, error) {
	return s.searchResults, nil
}

func (s *stubMetadata) ResolveSeries(_ context.Context, _ metadata.ResolveRequest) (*metadata.ResolvedSeries, error) {
	return s.resolved, nil
}

type stubCovers struct{}

func (stubCovers) CacheCover(_ context.Context, id uuid.UUID, _ string) (string, error) {
	return id.String() + "_abc123.webp", nil
}

func (stubCovers) Open(_ string) (io.ReadCloser, error) { return nil, domain.ErrNotFound }

func (stubCovers) Delete(_ string) error { return nil }

func newTestLibraryService(t *testing.T) (*library.Service, string, int) {
	t.Helper()

	ctx := t.Context()
	tmpDir := t.TempDir()
	store, err := db.Open(ctx, filepath.Join(tmpDir, "chaptercity.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	alID := 100001
	vol1 := 1.0
	metaStub := &stubMetadata{
		searchResults: []metadata.SearchResult{
			{
				AniListID:      &alID,
				TitleCanonical: "Starlight Almanac: Paper Moon",
				MediaType:      domain.MediaTypeManga,
				Status:         domain.PublicationStatusReleasing,
				Sources:        []string{"anilist", "mangadex"},
			},
		},
		resolved: &metadata.ResolvedSeries{
			AniListID:      &alID,
			MangaDexID:     "md-sample",
			TitleCanonical: "Starlight Almanac: Paper Moon",
			TitleRomaji:    testSampleRomaji,
			TitleNative:    "星影の記録",
			Aliases: []metadata.AliasEntry{
				{Alias: "Starlight Harbor Tales", Source: "anilist"},
				{Alias: testSampleRomaji, Source: "anilist"},
			},
			MediaType:   domain.MediaTypeManga,
			ReadingMode: domain.ReadingModeRTL,
			Status:      domain.PublicationStatusReleasing,
			CoverURL:    "https://cdn.example.com/cover.jpg",
			Genres:      []string{"Adventure", "Fantasy"},
			Volumes:     []metadata.CanonicalVolume{{VolumeNumber: 1, VolumeDisplay: "1"}},
			Chapters: []metadata.CanonicalChapter{
				{Kind: domain.ChapterKindMain, NumberNumeric: 1, NumberDisplay: "1", VolumeNumber: &vol1, VolumeDisplay: "1", Title: "The First Bell", Source: domain.MetadataSourceMangaDex},
				{Kind: domain.ChapterKindMain, NumberNumeric: 2, NumberDisplay: "2", VolumeNumber: &vol1, VolumeDisplay: "1", Title: "Lantern Light", Source: domain.MetadataSourceMangaDex},
			},
		},
	}

	svc, err := library.NewService(ctx, store, metaStub, stubCovers{}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	return svc, tmpDir, alID
}

func TestDefaultProfilesAndReordering(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, _, _ := newTestLibraryService(t)

	qps, err := svc.ListQualityProfiles(ctx)
	if err != nil || len(qps) != 1 {
		t.Fatalf("ListQualityProfiles = %d, %v; want 1", len(qps), err)
	}
	rps, err := svc.ListReleaseProfiles(ctx)
	if err != nil || len(rps) != 1 {
		t.Fatalf("ListReleaseProfiles = %d, %v; want 1", len(rps), err)
	}

	reordered, err := svc.MoveQualityTier(ctx, qps[0].ID, domain.QualityTierOfficialDigitalVolume, 1)
	if err != nil {
		t.Fatalf("MoveQualityTier: %v", err)
	}
	if reordered.TierOrderJSON[1].Tier != domain.QualityTierOfficialDigitalVolume {
		t.Fatalf("expected OfficialDigitalVolume moved to index 1, got %+v", reordered.TierOrderJSON)
	}

	// CreateLibrary rejects nonexistent root_path.
	if _, err := svc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "MissingPath",
		RootPath:              filepath.Join(t.TempDir(), "does-not-exist"),
		DefaultQualityProfile: qps[0].ID,
	}); err == nil {
		t.Fatal("CreateLibrary succeeded on nonexistent root_path, want error")
	}
}

func seedLibraryAndSeries(t *testing.T, svc *library.Service, tmpDir string, alID int) (mangaRoot string, seriesID uuid.UUID, folderName string) {
	t.Helper()

	ctx := t.Context()
	qps, _ := svc.ListQualityProfiles(ctx)
	rps, _ := svc.ListReleaseProfiles(ctx)

	mangaRoot = filepath.Join(tmpDir, "manga")
	if err := os.MkdirAll(mangaRoot, 0o750); err != nil {
		t.Fatalf("mkdir mangaRoot: %v", err)
	}
	lib, err := svc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manga",
		RootPath:              mangaRoot,
		DefaultQualityProfile: qps[0].ID,
		DefaultReleaseProfile: &rps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}

	added, err := svc.AddSeries(ctx, library.AddSeriesInput{
		AniListID:        &alID,
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		ReleaseProfileID: &rps[0].ID,
		MonitoringMode:   domain.MonitoringAll,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}

	return mangaRoot, added.ID, added.FolderName
}

func TestSeriesIngestionAndFTS5Search(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, tmpDir, alID := newTestLibraryService(t)
	_, seriesID, _ := seedLibraryAndSeries(t, svc, tmpDir, alID)

	hits, err := svc.SearchExternal(ctx, "Starlight", false)
	if err != nil || len(hits) != 1 || hits[0].ExistingSeriesID == nil || *hits[0].ExistingSeriesID != seriesID {
		t.Fatalf("SearchExternal existing link = %+v, err=%v", hits, err)
	}

	found, err := svc.ListSeries(ctx, library.SeriesListFilter{Query: "Harbor"})
	if err != nil || len(found) != 1 || found[0].ID != seriesID {
		t.Fatalf("FTS5 alias search = %+v, err=%v; want 1 match", found, err)
	}

	detail, err := svc.GetSeriesDetail(ctx, seriesID)
	if err != nil || detail.TotalChapters != 2 || detail.MissingMonitored != 2 || len(detail.VolumeGroups) != 1 {
		t.Fatalf("GetSeriesDetail = %+v, err=%v", detail, err)
	}
}

func TestSeriesDisplayTitleAndSafeDelete(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, tmpDir, alID := newTestLibraryService(t)
	mangaRoot, seriesID, folderName := seedLibraryAndSeries(t, svc, tmpDir, alID)

	if err := svc.SetDisplayTitle(ctx, seriesID, testSampleRomaji); err != nil {
		t.Fatalf("SetDisplayTitle: %v", err)
	}

	seriesDir := filepath.Join(mangaRoot, folderName)
	if err := os.MkdirAll(seriesDir, 0o750); err != nil {
		t.Fatalf("mkdir seriesDir: %v", err)
	}
	if err := svc.DeleteSeries(ctx, seriesID, false); err != nil {
		t.Fatalf("DeleteSeries(deleteFiles=false): %v", err)
	}
	if _, err := os.Stat(seriesDir); err != nil {
		t.Fatalf("seriesDir was deleted even though deleteFiles=false: %v", err)
	}
}
