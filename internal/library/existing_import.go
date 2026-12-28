package library

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/metadata"
)

const (
	maxUnmappedScanFolders     = 50
	maxUnmappedScanConcurrency = 3
)

// UnmappedFolder represents an existing directory inside a Library root not yet tracked by Chapter City.
type UnmappedFolder struct {
	FolderName       string
	SearchQuery      string
	ComicInfoSeries  string
	ArchiveCount     int
	SampleFiles      []string
	SuggestedMatches []metadata.SearchResult
}

// ImportExistingInput maps an existing disk folder inside a Library to a resolved metadata series.
type ImportExistingInput struct {
	AddSeriesInput
	FolderName string
}

// CountUnmappedFolders counts subdirectories in Library.root_path not yet tracked in SQLite
// without performing external metadata lookups (used by the Library Import Root Folders table).
func (s *Service) CountUnmappedFolders(ctx context.Context, libraryID uuid.UUID) (int, error) {
	lib, err := s.store.ReadClient().Library.Get(ctx, libraryID)
	if err != nil {
		return 0, mapNotFound("library", err)
	}

	existingSeries, err := s.store.ReadClient().Series.Query().
		Where(series.LibraryIDEQ(libraryID)).
		Select(series.FieldFolderName).
		All(ctx)
	if err != nil {
		return 0, fmt.Errorf("load tracked folders for library: %w", err)
	}
	mapped := make(map[string]struct{}, len(existingSeries))
	for _, row := range existingSeries {
		mapped[strings.ToLower(row.FolderName)] = struct{}{}
	}

	libRoot, err := os.OpenRoot(lib.RootPath)
	if err != nil {
		return 0, fmt.Errorf("open library root %q: %w", lib.RootPath, err)
	}
	defer func() { _ = libRoot.Close() }()

	entries, err := fs.ReadDir(libRoot.FS(), ".")
	if err != nil {
		return 0, fmt.Errorf("read library root %q: %w", lib.RootPath, err)
	}

	count := 0
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if _, exists := mapped[strings.ToLower(entry.Name())]; exists {
			continue
		}
		count++
	}
	return count, nil
}

// ScanUnmappedFolders lists subdirectories in Library.root_path that are not yet tracked in SQLite,
// counts their comic archives via os.Root, and fetches top metadata suggestions per folder.
func (s *Service) ScanUnmappedFolders(ctx context.Context, libraryID uuid.UUID) ([]UnmappedFolder, error) {
	lib, err := s.store.ReadClient().Library.Get(ctx, libraryID)
	if err != nil {
		return nil, mapNotFound("library", err)
	}

	existingSeries, err := s.store.ReadClient().Series.Query().
		Where(series.LibraryIDEQ(libraryID)).
		Select(series.FieldFolderName).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("load tracked folders for library: %w", err)
	}

	mapped := make(map[string]struct{}, len(existingSeries))
	for _, row := range existingSeries {
		mapped[strings.ToLower(row.FolderName)] = struct{}{}
	}

	libRoot, err := os.OpenRoot(lib.RootPath)
	if err != nil {
		return nil, fmt.Errorf("open library root %q: %w", lib.RootPath, err)
	}
	defer func() { _ = libRoot.Close() }()

	entries, err := fs.ReadDir(libRoot.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("read library root %q: %w", lib.RootPath, err)
	}

	nsfwEnabled, _ := s.GetNSFWEnabled(ctx)
	var candidateNames []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if _, exists := mapped[strings.ToLower(entry.Name())]; exists {
			continue
		}
		candidateNames = append(candidateNames, entry.Name())
		if len(candidateNames) >= maxUnmappedScanFolders {
			break
		}
	}

	slices.SortFunc(candidateNames, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})

	out := make([]UnmappedFolder, len(candidateNames))
	sem := make(chan struct{}, maxUnmappedScanConcurrency)
	var wg sync.WaitGroup
	for i, name := range candidateNames {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = s.buildUnmappedFolder(ctx, libRoot, name, nsfwEnabled)
		})
	}
	wg.Wait()

	return out, nil
}

func (s *Service) buildUnmappedFolder(ctx context.Context, libRoot *os.Root, folderName string, nsfwEnabled bool) UnmappedFolder {
	archiveCount, samples, comicSeries := inspectFolderSummary(libRoot, folderName)
	searchQuery := folderName
	if comicSeries != "" {
		searchQuery = comicSeries
	}

	var matches []metadata.SearchResult
	if s.meta != nil {
		if hits, sErr := s.meta.Search(ctx, searchQuery, metadata.SearchOptions{AllowNSFW: nsfwEnabled, Limit: 3}); sErr == nil {
			matches = hits
		}
	}

	return UnmappedFolder{
		FolderName:       folderName,
		SearchQuery:      searchQuery,
		ComicInfoSeries:  comicSeries,
		ArchiveCount:     archiveCount,
		SampleFiles:      samples,
		SuggestedMatches: matches,
	}
}

// ImportExistingFolder adds a Series mapped directly to an existing folder on disk and
// immediately runs RescanSeriesDisk to index all owned chapters and volumes.
func (s *Service) ImportExistingFolder(ctx context.Context, in ImportExistingInput) (*ent.Series, *ScanResult, error) {
	cleanFolder, err := media.ValidateArchiveEntryPath(in.FolderName)
	if err != nil || strings.Contains(cleanFolder, "/") {
		return nil, nil, fmt.Errorf("%w: invalid folder name %q", domain.ErrInvalidInput, in.FolderName)
	}

	lib, err := s.store.ReadClient().Library.Get(ctx, in.LibraryID)
	if err != nil {
		return nil, nil, mapNotFound("library", err)
	}

	libRoot, err := os.OpenRoot(lib.RootPath)
	if err != nil {
		return nil, nil, fmt.Errorf("open library root: %w", err)
	}
	info, statErr := libRoot.Stat(cleanFolder)
	_ = libRoot.Close()
	if statErr != nil || !info.IsDir() {
		return nil, nil, fmt.Errorf("%w: folder %q not found in library", domain.ErrNotFound, cleanFolder)
	}

	qpID := in.QualityProfileID
	if qpID == uuid.Nil {
		qpID = lib.DefaultQualityProfileID
	}
	rpID := in.ReleaseProfileID
	if rpID == nil {
		rpID = lib.DefaultReleaseProfileID
	}

	titleHint := strings.TrimSpace(in.TitleHint)
	if titleHint == "" {
		titleHint = cleanFolder
	}

	addIn := in.AddSeriesInput
	addIn.TitleHint = titleHint
	addIn.QualityProfileID = qpID
	addIn.ReleaseProfileID = rpID
	addIn.FolderOverride = cleanFolder

	created, err := s.AddSeries(ctx, addIn)
	if err != nil {
		return nil, nil, err
	}

	scanRes, err := s.RescanSeriesDisk(ctx, created.ID)
	if err != nil {
		return created, nil, err
	}

	return created, scanRes, nil
}

func inspectFolderSummary(libRoot *os.Root, folder string) (count int, samples []string, comicSeries string) {
	limits := media.DefaultArchiveLimits()
	_ = fs.WalkDir(libRoot.FS(), folder, func(relPath string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return fs.SkipDir
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if _, ok := media.FormatFromFilename(d.Name()); !ok {
			return nil
		}
		count++
		if len(samples) < 3 {
			samples = append(samples, d.Name())
		}
		if comicSeries == "" {
			if info, err := media.InspectArchive(libRoot, relPath, limits); err == nil && info.ComicInfo != nil && info.ComicInfo.Series != "" {
				comicSeries = info.ComicInfo.Series
			}
		}

		return nil
	})

	return count, samples, comicSeries
}
