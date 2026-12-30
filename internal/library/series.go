package library

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/command"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/ent/predicate"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/ent/seriesalias"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
	"github.com/ddervisis/ChapterCity/internal/ent/volume"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/metadata"
)

// ExternalSearchHit pairs a unified metadata hit with its existing local Series ID (if already tracked).
type ExternalSearchHit struct {
	Result           metadata.SearchResult
	ExistingSeriesID *uuid.UUID
}

// AddSeriesInput holds user selections from Add New -> Search & Add Series.
type AddSeriesInput struct {
	AniListID           *int
	MangaDexID          string
	MangaUpdatesID      *int64
	TitleHint           string
	DisplayTitle        string
	FolderOverride      string
	LibraryID           uuid.UUID
	QualityProfileID    uuid.UUID
	ReleaseProfileID    *uuid.UUID
	MonitoringMode      domain.MonitoringMode
	HideDecimalChapters *bool // nil = use global default
}

// SeriesListFilter controls filtering and sorting on the Series Index page.
type SeriesListFilter struct {
	Query     string
	LibraryID *uuid.UUID
	Status    string // "", "monitored", "missing", "releasing", "finished", "hiatus"
	Sort      string // "title", "added", "missing"
}

// SeriesListItem summarizes one tracked Series for the Series Index poster grid and dense table.
type SeriesListItem struct {
	ID                 uuid.UUID
	Slug               string
	TitleCanonical     string
	TitleRomaji        string
	Synopsis           string
	LibraryID          uuid.UUID
	LibraryName        string
	QualityProfileName string
	MediaType          string
	PublicationStatus  string
	Monitored          bool
	IsAdult            bool
	CoverKey           string
	StartYear          *int
	OwnedVolumes       int
	TotalVolumes       int
	OwnedChapters      int
	TotalChapters      int
	MissingMonitored   int
}

// VolumeGroup pairs a canonical Volume (or nil for Unassigned Chapters) with its ordered Chapters
// and any volume-pack MediaFiles directly mapped to that Volume.
type VolumeGroup struct {
	Volume      *ent.Volume
	Chapters    []*ent.Chapter
	VolumeFiles []*ent.MediaFile
}

// SeriesDetail bundles everything required to render the MangaDex-style Series Detail page.
type SeriesDetail struct {
	Series                    *ent.Series
	Library                   *ent.Library
	QualityProfile            *ent.QualityProfile
	ReleaseProfile            *ent.ReleaseProfile
	Aliases                   []*ent.SeriesAlias
	VolumeGroups              []VolumeGroup
	MediaFiles                []*ent.MediaFile
	ActiveDownloads           []*ent.TrackedDownload
	FailedDownloads           []*ent.TrackedDownload
	ActiveSearches            []*ent.Command
	UnmatchedFiles            int
	OwnedVolumes              int
	TotalVolumes              int
	OwnedChapters             int
	TotalChapters             int
	MissingMonitored          int
	GlobalHideDecimalChapters bool
	EffectiveHideDecimal      bool
}

// SearchExternal queries AniList + MangaDex + MangaUpdates and marks hits already tracked in SQLite.
func (s *Service) SearchExternal(ctx context.Context, query string, includeNSFW bool) ([]ExternalSearchHit, error) {
	if s.meta == nil {
		return nil, fmt.Errorf("%w: metadata service unavailable", domain.ErrInvalidInput)
	}

	allowNSFW, err := s.resolveAllowNSFW(ctx, includeNSFW)
	if err != nil {
		return nil, err
	}

	results, err := s.meta.Search(ctx, query, metadata.SearchOptions{
		AllowNSFW: allowNSFW,
		Limit:     12,
	})
	if err != nil {
		return nil, err
	}

	index := s.lookupExistingSeries(ctx, results)
	out := make([]ExternalSearchHit, 0, len(results))
	for _, r := range results {
		out = append(out, ExternalSearchHit{
			Result:           r,
			ExistingSeriesID: index.match(r),
		})
	}

	return out, nil
}

func (s *Service) resolveAllowNSFW(ctx context.Context, requested bool) (bool, error) {
	if !requested {
		return false, nil
	}

	return s.GetNSFWEnabled(ctx)
}

type existingSeriesIndex struct {
	byAL map[int]uuid.UUID
	byMD map[string]uuid.UUID
	byMU map[int64]uuid.UUID
}

func (idx existingSeriesIndex) match(r metadata.SearchResult) *uuid.UUID {
	if r.AniListID != nil {
		if id, ok := idx.byAL[*r.AniListID]; ok {
			return &id
		}
	}
	if r.MangaDexID != "" {
		if id, ok := idx.byMD[r.MangaDexID]; ok {
			return &id
		}
	}
	if r.MangaUpdatesID != nil {
		if id, ok := idx.byMU[*r.MangaUpdatesID]; ok {
			return &id
		}
	}

	return nil
}

func (s *Service) lookupExistingSeries(ctx context.Context, results []metadata.SearchResult) existingSeriesIndex {
	idx := existingSeriesIndex{
		byAL: make(map[int]uuid.UUID),
		byMD: make(map[string]uuid.UUID),
		byMU: make(map[int64]uuid.UUID),
	}

	alIDs, mdIDs, muIDs := collectExternalIDs(results)
	var preds []predicate.Series
	if len(alIDs) > 0 {
		preds = append(preds, series.AnilistIDIn(alIDs...))
	}
	if len(mdIDs) > 0 {
		preds = append(preds, series.MangadexIDIn(mdIDs...))
	}
	if len(muIDs) > 0 {
		preds = append(preds, series.MangaupdatesIDIn(muIDs...))
	}
	if len(preds) == 0 {
		return idx
	}

	rows, err := s.store.ReadClient().Series.Query().
		Where(series.Or(preds...)).
		Select(series.FieldID, series.FieldAnilistID, series.FieldMangadexID, series.FieldMangaupdatesID).
		All(ctx)
	if err != nil {
		return idx
	}

	for _, row := range rows {
		if row.AnilistID != nil {
			idx.byAL[*row.AnilistID] = row.ID
		}
		if row.MangadexID != nil && *row.MangadexID != "" {
			idx.byMD[*row.MangadexID] = row.ID
		}
		if row.MangaupdatesID != nil {
			idx.byMU[*row.MangaupdatesID] = row.ID
		}
	}

	return idx
}

func collectExternalIDs(results []metadata.SearchResult) (alIDs []int, mdIDs []string, muIDs []int64) {
	for _, r := range results {
		if r.AniListID != nil && *r.AniListID > 0 {
			alIDs = append(alIDs, *r.AniListID)
		}
		if r.MangaDexID != "" {
			mdIDs = append(mdIDs, r.MangaDexID)
		}
		if r.MangaUpdatesID != nil && *r.MangaUpdatesID > 0 {
			muIDs = append(muIDs, *r.MangaUpdatesID)
		}
	}

	return alIDs, mdIDs, muIDs
}

// AddSeries resolves unified metadata, caches the WebP cover, and inserts Series, Aliases,
// Volumes, and Chapters transactionally into SQLite via Ent.
func (s *Service) AddSeries(ctx context.Context, in AddSeriesInput) (*ent.Series, error) {
	if in.LibraryID == uuid.Nil || in.QualityProfileID == uuid.Nil {
		return nil, fmt.Errorf("%w: library and quality profile are required", domain.ErrInvalidInput)
	}

	if in.ReleaseProfileID == nil {
		if lib, libErr := s.store.ReadClient().Library.Get(ctx, in.LibraryID); libErr == nil && lib.DefaultReleaseProfileID != nil {
			rpID := *lib.DefaultReleaseProfileID
			in.ReleaseProfileID = &rpID
		}
	}

	resolved, err := s.resolveForAdd(ctx, in)
	if err != nil {
		return nil, err
	}

	seriesID := newUUIDv7()
	coverKey := s.cacheCoverBestEffort(ctx, seriesID, resolved.CoverURL)
	canonicalTitle, titleLocked := pickCanonicalTitle(resolved.TitleCanonical, in.DisplayTitle)

	tx, err := s.store.WriteClient().Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin add series tx: %w", err)
	}

	mode := domain.ParseMonitoringMode(string(in.MonitoringMode))
	monitorExisting := mode == domain.MonitoringAll || mode == domain.MonitoringMissing

	created, err := s.createSeriesRecordTx(ctx, tx, seriesCreateSpec{
		id:          seriesID,
		slug:        s.uniqueSlug(ctx, canonicalTitle),
		title:       canonicalTitle,
		titleLocked: titleLocked,
		coverKey:    coverKey,
		monitored:   mode != domain.MonitoringNone,
		input:       in,
		resolved:    resolved,
	})
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}

	hideDecimals := domain.EffectiveHideDecimalChapters(in.HideDecimalChapters, s.GetHideDecimalChapters(ctx))
	if err := persistSeriesChildrenTx(ctx, tx, created.ID, resolved, monitorExisting, hideDecimals); err != nil {
		_ = tx.Rollback()
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit add series tx: %w", err)
	}

	return created, nil
}

type seriesCreateSpec struct {
	id          uuid.UUID
	slug        string
	title       string
	titleLocked bool
	coverKey    string
	monitored   bool
	input       AddSeriesInput
	resolved    *metadata.ResolvedSeries
}

func (s *Service) resolveForAdd(ctx context.Context, in AddSeriesInput) (*metadata.ResolvedSeries, error) {
	nsfwEnabled, err := s.GetNSFWEnabled(ctx)
	if err != nil {
		return nil, err
	}

	resolved, err := s.meta.ResolveSeries(ctx, metadata.ResolveRequest{
		AniListID:      in.AniListID,
		MangaDexID:     strings.TrimSpace(in.MangaDexID),
		MangaUpdatesID: in.MangaUpdatesID,
		TitleHint:      strings.TrimSpace(in.TitleHint),
		AllowNSFW:      nsfwEnabled,
	})
	if err != nil {
		return nil, err
	}
	if resolved.IsAdult && !nsfwEnabled {
		return nil, fmt.Errorf("%w: adult content is disabled in settings", domain.ErrForbidden)
	}

	return resolved, nil
}

func (s *Service) cacheCoverBestEffort(ctx context.Context, seriesID uuid.UUID, coverURL string) string {
	if coverURL == "" || s.covers == nil {
		return ""
	}

	key, err := s.covers.CacheCover(ctx, seriesID, coverURL)
	if err != nil {
		s.logger.Warn("cover cache failed during add series", slog.String("url", coverURL), slog.String("error", err.Error()))
		return ""
	}

	return key
}

func (s *Service) createSeriesRecordTx(ctx context.Context, tx *ent.Tx, spec seriesCreateSpec) (*ent.Series, error) {
	now := time.Now().UTC()
	folderName := domain.SanitizePathSegment(spec.title)
	if customFolder := strings.TrimSpace(spec.input.FolderOverride); customFolder != "" {
		cleanFolder, err := media.ValidateArchiveEntryPath(customFolder)
		if err != nil || strings.Contains(cleanFolder, "/") || cleanFolder == "." || cleanFolder == ".." {
			return nil, fmt.Errorf("%w: invalid series folder override %q", domain.ErrInvalidInput, spec.input.FolderOverride)
		}
		folderName = cleanFolder
	}

	b := tx.Series.Create().
		SetID(spec.id).
		SetLibraryID(spec.input.LibraryID).
		SetQualityProfileID(spec.input.QualityProfileID).
		SetSlug(spec.slug).
		SetFolderName(folderName).
		SetTitleCanonical(spec.title).
		SetTitleCanonicalLocked(spec.titleLocked).
		SetTitleRomaji(spec.resolved.TitleRomaji).
		SetTitleNative(spec.resolved.TitleNative).
		SetMediaType(series.MediaType(spec.resolved.MediaType)).
		SetReadingMode(series.ReadingMode(spec.resolved.ReadingMode)).
		SetPublicationStatus(series.PublicationStatus(spec.resolved.Status)).
		SetIsAdult(spec.resolved.IsAdult).
		SetMonitored(spec.monitored).
		SetMonitorNewChapters(spec.monitored).
		SetSynopsisHTML(spec.resolved.SynopsisHTML).
		SetCoverKey(spec.coverKey).
		SetCoverSourceURL(spec.resolved.CoverURL).
		SetStartDate(spec.resolved.StartDate).
		SetGenresJSON(spec.resolved.Genres).
		SetExtraMetaJSON(spec.resolved.ExtraMeta).
		SetLastMetadataSyncAt(now)

	setOptionalSeriesFields(b, spec.input, spec.resolved)

	created, err := b.Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: series already exists in library", domain.ErrConflict)
		}

		return nil, fmt.Errorf("save series: %w", err)
	}

	return created, nil
}

func setOptionalSeriesFields(b *ent.SeriesCreate, in AddSeriesInput, resolved *metadata.ResolvedSeries) {
	if in.ReleaseProfileID != nil && *in.ReleaseProfileID != uuid.Nil {
		b.SetReleaseProfileID(*in.ReleaseProfileID)
	}
	if in.HideDecimalChapters != nil {
		b.SetHideDecimalChapters(*in.HideDecimalChapters)
	}
	if resolved.AniListID != nil && *resolved.AniListID > 0 {
		b.SetAnilistID(*resolved.AniListID)
	}
	if resolved.MangaDexID != "" {
		b.SetMangadexID(resolved.MangaDexID)
	}
	if resolved.MangaUpdatesID != nil && *resolved.MangaUpdatesID > 0 {
		b.SetMangaupdatesID(*resolved.MangaUpdatesID)
	}
	if resolved.MALID != nil && *resolved.MALID > 0 {
		b.SetMalID(*resolved.MALID)
	}
	if resolved.StartYear != nil && *resolved.StartYear > 0 {
		b.SetStartYear(*resolved.StartYear)
	}
}

func persistSeriesChildrenTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, resolved *metadata.ResolvedSeries, monitorExisting, hideDecimals bool) error {
	if err := insertAliasesTx(ctx, tx, seriesID, resolved.Aliases); err != nil {
		return err
	}

	volIDByNum, err := insertVolumesTx(ctx, tx, seriesID, resolved.Volumes, monitorExisting)
	if err != nil {
		return err
	}

	return insertChaptersTx(ctx, tx, seriesID, resolved.Chapters, volIDByNum, monitorExisting, hideDecimals)
}

func pickCanonicalTitle(fallback, override string) (title string, locked bool) {
	if custom := strings.TrimSpace(override); custom != "" {
		return custom, true
	}

	return fallback, false
}

func newUUIDv7() uuid.UUID {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.New()
	}

	return id
}

// ListSeries queries tracked series with optional FTS5 search, Library/Status filter, and sorting.
func (s *Service) ListSeries(ctx context.Context, filter SeriesListFilter) ([]SeriesListItem, error) {
	q, empty, err := s.buildSeriesListQuery(ctx, filter)
	if err != nil || empty {
		return nil, err
	}

	rows, err := q.All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list series: %w", err)
	}

	globalHideDecimals := s.GetHideDecimalChapters(ctx)
	items := buildSeriesListItems(rows, strings.EqualFold(strings.TrimSpace(filter.Status), "missing"), globalHideDecimals)
	sortSeriesListItems(items, filter.Sort)

	return items, nil
}

func (s *Service) buildSeriesListQuery(ctx context.Context, filter SeriesListFilter) (*ent.SeriesQuery, bool, error) {
	q := s.store.ReadClient().Series.Query().
		WithLibrary().
		WithQualityProfile().
		WithVolumes().
		WithMediaFiles().
		WithChapters()

	if filter.LibraryID != nil && *filter.LibraryID != uuid.Nil {
		q = q.Where(series.LibraryIDEQ(*filter.LibraryID))
	}

	switch strings.ToLower(strings.TrimSpace(filter.Status)) {
	case "monitored":
		q = q.Where(series.MonitoredEQ(true))
	case "unmonitored":
		q = q.Where(series.MonitoredEQ(false))
	case "releasing", "continuing":
		q = q.Where(series.PublicationStatusEQ(series.PublicationStatusReleasing))
	case "finished", "ended":
		q = q.Where(series.PublicationStatusEQ(series.PublicationStatusFinished))
	case "hiatus":
		q = q.Where(series.PublicationStatusEQ(series.PublicationStatusHiatus))
	}

	if trimmed := strings.TrimSpace(filter.Query); trimmed != "" {
		ids, err := s.searchSeriesFTS(ctx, trimmed, 200)
		if err != nil {
			return nil, false, err
		}
		if len(ids) == 0 {
			return nil, true, nil
		}
		q = q.Where(series.IDIn(ids...))
	}

	return q, false, nil
}

func buildSeriesListItems(rows []*ent.Series, missingOnly, globalHideDecimals bool) []SeriesListItem {
	items := make([]SeriesListItem, 0, len(rows))
	for _, row := range rows {
		hideDecimals := domain.EffectiveHideDecimalChapters(row.HideDecimalChapters, globalHideDecimals)
		owned, totalCh, missingMonitored := countChapterOwnership(row.Edges.Chapters, hideDecimals)
		ownedVols := countOwnedVolumes(row.Edges.Volumes, row.Edges.MediaFiles)
		totalVols := len(row.Edges.Volumes)
		if totalVols > 0 && ownedVols >= totalVols {
			missingMonitored = 0
		}
		if missingOnly && missingMonitored == 0 {
			continue
		}

		libName := ""
		if row.Edges.Library != nil {
			libName = row.Edges.Library.Name
		}
		qpName := ""
		if row.Edges.QualityProfile != nil {
			qpName = row.Edges.QualityProfile.Name
		}

		items = append(items, SeriesListItem{
			ID:                 row.ID,
			Slug:               row.Slug,
			TitleCanonical:     row.TitleCanonical,
			TitleRomaji:        row.TitleRomaji,
			Synopsis:           row.SynopsisHTML,
			LibraryID:          row.LibraryID,
			LibraryName:        libName,
			QualityProfileName: qpName,
			MediaType:          string(row.MediaType),
			PublicationStatus:  string(row.PublicationStatus),
			Monitored:          row.Monitored,
			IsAdult:            row.IsAdult,
			CoverKey:           row.CoverKey,
			StartYear:          row.StartYear,
			OwnedVolumes:       ownedVols,
			TotalVolumes:       totalVols,
			OwnedChapters:      owned,
			TotalChapters:      totalCh,
			MissingMonitored:   missingMonitored,
		})
	}

	return items
}

func countOwnedVolumes(volumes []*ent.Volume, files []*ent.MediaFile) int {
	if len(volumes) == 0 || len(files) == 0 {
		return 0
	}
	volNumExists := make(map[float64]struct{}, len(volumes))
	for _, vol := range volumes {
		volNumExists[vol.VolumeNumber] = struct{}{}
	}
	ownedNums := make(map[float64]struct{}, len(volumes))
	for _, mf := range files {
		if isMatchedVolumePack(mf, volNumExists) {
			ownedNums[*mf.VolumeNumber] = struct{}{}
		}
	}
	return len(ownedNums)
}

// countChapterOwnership counts whole-number owned and total chapters (decimal .x chapters never
// count toward owned/total progress) plus visible missing monitored chapters.
func countChapterOwnership(chapters []*ent.Chapter, hideDecimals bool) (owned, total, missingMonitored int) {
	for _, ch := range chapters {
		isDecimal := domain.IsDecimalChapterNumber(ch.NumberNumeric)
		if !isDecimal {
			total++
			if ch.MediaFileID != nil {
				owned++
			}
		}
		if ch.MediaFileID == nil && ch.Monitored && !domain.IsChapterHiddenDecimal(ch.NumberNumeric, false, hideDecimals) {
			missingMonitored++
		}
	}

	return owned, total, missingMonitored
}

func sortSeriesListItems(items []SeriesListItem, sortKey string) {
	switch strings.ToLower(strings.TrimSpace(sortKey)) {
	case "missing":
		slices.SortFunc(items, func(a, b SeriesListItem) int {
			if c := cmp.Compare(b.MissingMonitored, a.MissingMonitored); c != 0 {
				return c
			}

			return strings.Compare(strings.ToLower(a.TitleCanonical), strings.ToLower(b.TitleCanonical))
		})
	case "added":
		slices.SortFunc(items, func(a, b SeriesListItem) int {
			return strings.Compare(b.ID.String(), a.ID.String())
		})
	default:
		slices.SortFunc(items, func(a, b SeriesListItem) int {
			return strings.Compare(strings.ToLower(a.TitleCanonical), strings.ToLower(b.TitleCanonical))
		})
	}
}

// GetSeriesDetail loads a tracked Series with its Library, Profiles, Aliases, and Volume -> Chapter tree.
func (s *Service) GetSeriesDetail(ctx context.Context, id uuid.UUID) (*SeriesDetail, error) {
	row, err := s.store.ReadClient().Series.Query().
		Where(series.IDEQ(id)).
		WithLibrary(func(lq *ent.LibraryQuery) {
			lq.WithDefaultReleaseProfile()
		}).
		WithQualityProfile().
		WithReleaseProfile().
		WithAliases(func(aq *ent.SeriesAliasQuery) {
			aq.Order(ent.Asc(seriesalias.FieldAlias))
		}).
		WithVolumes(func(vq *ent.VolumeQuery) {
			vq.Order(ent.Desc(volume.FieldVolumeNumber))
		}).
		WithChapters(func(cq *ent.ChapterQuery) {
			cq.WithMediaFile().
				Order(ent.Asc(chapter.FieldNumberNumeric))
		}).
		WithMediaFiles(func(mq *ent.MediaFileQuery) {
			mq.Order(ent.Asc(mediafile.FieldRelativePath))
		}).
		WithTrackedDownloads(func(tq *ent.TrackedDownloadQuery) {
			tq.Where(trackeddownload.StateIn(
				trackeddownload.StateQueued,
				trackeddownload.StateDownloading,
				trackeddownload.StateCompleted,
				trackeddownload.StateImporting,
				trackeddownload.StateImportPending,
				trackeddownload.StateFailed,
			)).Order(ent.Desc(trackeddownload.FieldGrabbedAt))
		}).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: series not found", domain.ErrNotFound)
		}

		return nil, fmt.Errorf("get series detail: %w", err)
	}

	globalHideDecimals := s.GetHideDecimalChapters(ctx)
	hideDecimals := domain.EffectiveHideDecimalChapters(row.HideDecimalChapters, globalHideDecimals)

	part := partitionSeriesDetailChapters(row.Edges.Chapters, hideDecimals)
	volFilesByNum, unmatched := classifySeriesMediaFiles(row.Edges.Volumes, row.Edges.MediaFiles, part.linkedMediaFiles)

	groups := make([]VolumeGroup, 0, len(row.Edges.Volumes)+1)
	if len(part.unassigned) > 0 {
		groups = append(groups, VolumeGroup{
			Volume:   nil,
			Chapters: part.unassigned,
		})
	}
	ownedVols := 0
	for _, vol := range row.Edges.Volumes {
		volFiles := volFilesByNum[vol.VolumeNumber]
		if len(volFiles) > 0 {
			ownedVols++
		}
		groups = append(groups, VolumeGroup{
			Volume:      vol,
			Chapters:    part.chaptersByVol[vol.ID],
			VolumeFiles: volFiles,
		})
	}

	activeDLs, failedDLs := splitSeriesDownloads(row.Edges.TrackedDownloads)
	activeSearches := s.loadActiveSeriesSearchCommands(ctx, row.ID)

	effectiveRP := row.Edges.ReleaseProfile
	if effectiveRP == nil && row.Edges.Library != nil {
		effectiveRP = row.Edges.Library.Edges.DefaultReleaseProfile
	}

	return &SeriesDetail{
		Series:                    row,
		Library:                   row.Edges.Library,
		QualityProfile:            row.Edges.QualityProfile,
		ReleaseProfile:            effectiveRP,
		Aliases:                   row.Edges.Aliases,
		VolumeGroups:              groups,
		MediaFiles:                row.Edges.MediaFiles,
		ActiveDownloads:           activeDLs,
		FailedDownloads:           failedDLs,
		ActiveSearches:            activeSearches,
		UnmatchedFiles:            unmatched,
		OwnedVolumes:              ownedVols,
		TotalVolumes:              len(row.Edges.Volumes),
		OwnedChapters:             part.owned,
		TotalChapters:             part.totalCh,
		MissingMonitored:          part.missingMonitored,
		GlobalHideDecimalChapters: globalHideDecimals,
		EffectiveHideDecimal:      hideDecimals,
	}, nil
}

type seriesDetailChapterPartition struct {
	chaptersByVol    map[uuid.UUID][]*ent.Chapter
	unassigned       []*ent.Chapter
	linkedMediaFiles map[uuid.UUID]struct{}
	owned            int
	totalCh          int
	missingMonitored int
}

func partitionSeriesDetailChapters(chapters []*ent.Chapter, hideDecimals bool) seriesDetailChapterPartition {
	p := seriesDetailChapterPartition{
		chaptersByVol:    make(map[uuid.UUID][]*ent.Chapter),
		linkedMediaFiles: make(map[uuid.UUID]struct{}),
	}
	for _, ch := range chapters {
		isOwned := ch.MediaFileID != nil
		if isOwned {
			p.linkedMediaFiles[*ch.MediaFileID] = struct{}{}
		}
		if !domain.IsDecimalChapterNumber(ch.NumberNumeric) {
			p.totalCh++
			if isOwned {
				p.owned++
			}
		}
		if domain.IsChapterHiddenDecimal(ch.NumberNumeric, isOwned, hideDecimals) {
			continue
		}
		if !isOwned && ch.Monitored {
			p.missingMonitored++
		}
		if ch.VolumeID != nil {
			p.chaptersByVol[*ch.VolumeID] = append(p.chaptersByVol[*ch.VolumeID], ch)
		} else {
			p.unassigned = append(p.unassigned, ch)
		}
	}
	return p
}

func splitSeriesDownloads(rows []*ent.TrackedDownload) (active, failed []*ent.TrackedDownload) {
	for _, td := range rows {
		if td.State == trackeddownload.StateFailed {
			failed = append(failed, td)
		} else {
			active = append(active, td)
		}
	}
	return active, failed
}

func classifySeriesMediaFiles(volumes []*ent.Volume, files []*ent.MediaFile, linkedChapters map[uuid.UUID]struct{}) (volFilesByNum map[float64][]*ent.MediaFile, unmatched int) {
	volNumExists := make(map[float64]struct{}, len(volumes))
	for _, vol := range volumes {
		volNumExists[vol.VolumeNumber] = struct{}{}
	}

	volFilesByNum = make(map[float64][]*ent.MediaFile)
	for _, mf := range files {
		if isMatchedVolumePack(mf, volNumExists) {
			volFilesByNum[*mf.VolumeNumber] = append(volFilesByNum[*mf.VolumeNumber], mf)
			continue
		}
		if _, ok := linkedChapters[mf.ID]; !ok {
			unmatched++
		}
	}

	return volFilesByNum, unmatched
}

func isMatchedVolumePack(mf *ent.MediaFile, volNumExists map[float64]struct{}) bool {
	if !mf.IsVolumePack || mf.VolumeNumber == nil || mf.MatchSource == mediafile.MatchSourceUnmatched {
		return false
	}
	_, ok := volNumExists[*mf.VolumeNumber]
	return ok
}

func (s *Service) loadActiveSeriesSearchCommands(ctx context.Context, seriesID uuid.UUID) []*ent.Command {
	rows, err := s.store.ReadClient().Command.Query().
		Where(
			command.NameIn(command.NameSeriesSearch, command.NameVolumeSearch, command.NameChapterSearch),
			command.StatusIn(command.StatusQueued, command.StatusStarted),
		).
		All(ctx)
	if err != nil {
		return nil
	}

	want := seriesID.String()
	var matched []*ent.Command
	for _, r := range rows {
		if sid, ok := r.BodyJSON["series_id"].(string); ok && sid == want {
			matched = append(matched, r)
		}
	}

	return matched
}

// ToggleSeriesMonitored flips Series.monitored and returns the updated state.
func (s *Service) ToggleSeriesMonitored(ctx context.Context, id uuid.UUID) (bool, error) {
	c := s.store.WriteClient().Series
	row, err := c.Get(ctx, id)
	if err != nil {
		return false, mapNotFound("series", err)
	}
	next := !row.Monitored
	if _, err := c.UpdateOneID(id).SetMonitored(next).Save(ctx); err != nil {
		return false, fmt.Errorf("toggle series monitored: %w", err)
	}

	return next, nil
}

// ToggleVolumeMonitored flips Volume.monitored and propagates to chapters assigned to that volume.
func (s *Service) ToggleVolumeMonitored(ctx context.Context, volumeID uuid.UUID) (bool, error) {
	vol, err := s.store.WriteClient().Volume.Get(ctx, volumeID)
	if err != nil {
		return false, mapNotFound("volume", err)
	}
	if err := s.ensureSeriesMonitored(ctx, vol.SeriesID); err != nil {
		return false, err
	}

	next := !vol.Monitored
	if _, err := s.store.WriteClient().Volume.UpdateOneID(volumeID).SetMonitored(next).Save(ctx); err != nil {
		return false, fmt.Errorf("toggle volume monitored: %w", err)
	}
	if _, err := s.store.WriteClient().Chapter.Update().
		Where(chapter.VolumeIDEQ(volumeID)).
		SetMonitored(next).
		Save(ctx); err != nil {
		return false, fmt.Errorf("update volume chapters monitored: %w", err)
	}

	return next, nil
}

// ToggleChapterMonitored flips Chapter.monitored and returns the updated state.
func (s *Service) ToggleChapterMonitored(ctx context.Context, chapterID uuid.UUID) (bool, error) {
	ch, err := s.store.WriteClient().Chapter.Get(ctx, chapterID)
	if err != nil {
		return false, mapNotFound("chapter", err)
	}
	if err := s.ensureSeriesMonitored(ctx, ch.SeriesID); err != nil {
		return false, err
	}
	next := !ch.Monitored
	if _, err := s.store.WriteClient().Chapter.UpdateOneID(chapterID).SetMonitored(next).Save(ctx); err != nil {
		return false, fmt.Errorf("toggle chapter monitored: %w", err)
	}

	return next, nil
}

func (s *Service) ensureSeriesMonitored(ctx context.Context, seriesID uuid.UUID) error {
	ser, err := s.store.ReadClient().Series.Get(ctx, seriesID)
	if err != nil {
		return mapNotFound("series", err)
	}
	if !ser.Monitored {
		return fmt.Errorf("%w: cannot toggle monitored state when series is unmonitored", domain.ErrInvalidInput)
	}
	return nil
}

func mapNotFound(entity string, err error) error {
	if ent.IsNotFound(err) {
		return fmt.Errorf("%w: %s not found", domain.ErrNotFound, entity)
	}

	return fmt.Errorf("get %s: %w", entity, err)
}

// UpdateSeriesInput holds editable series-level settings from the Series Detail Edit dialog.
type UpdateSeriesInput struct {
	LibraryID           uuid.UUID
	QualityProfileID    uuid.UUID
	ReleaseProfileID    *uuid.UUID // nil clears explicit override (falls back to Library default)
	Monitored           bool
	HideDecimalChapters *bool // nil clears explicit override (falls back to global Media Management setting)
}

// UpdateSeries updates a series' Library, Quality Profile, Release Profile, Monitored flag, and decimal chapter override in SQLite
// without mutating or moving existing files on disk.
func (s *Service) UpdateSeries(ctx context.Context, seriesID uuid.UUID, in UpdateSeriesInput) error {
	if in.LibraryID == uuid.Nil || in.QualityProfileID == uuid.Nil {
		return fmt.Errorf("%w: library and quality profile are required", domain.ErrInvalidInput)
	}

	if _, err := s.store.ReadClient().Library.Get(ctx, in.LibraryID); err != nil {
		return mapNotFound("library", err)
	}
	if _, err := s.store.ReadClient().QualityProfile.Get(ctx, in.QualityProfileID); err != nil {
		return mapNotFound("quality profile", err)
	}
	if in.ReleaseProfileID != nil && *in.ReleaseProfileID != uuid.Nil {
		if _, err := s.store.ReadClient().ReleaseProfile.Get(ctx, *in.ReleaseProfileID); err != nil {
			return mapNotFound("release profile", err)
		}
	}

	upd := s.store.WriteClient().Series.UpdateOneID(seriesID).
		SetLibraryID(in.LibraryID).
		SetQualityProfileID(in.QualityProfileID).
		SetMonitored(in.Monitored)

	if in.ReleaseProfileID != nil && *in.ReleaseProfileID != uuid.Nil {
		upd.SetReleaseProfileID(*in.ReleaseProfileID)
	} else {
		upd.ClearReleaseProfile()
	}
	if in.HideDecimalChapters != nil {
		upd.SetHideDecimalChapters(*in.HideDecimalChapters)
	} else {
		upd.ClearHideDecimalChapters()
	}

	if _, err := upd.Save(ctx); err != nil {
		return mapNotFound("series", err)
	}

	return nil
}

// SetDisplayTitle overrides Series.title_canonical and locks it across future metadata refreshes.
func (s *Service) SetDisplayTitle(ctx context.Context, seriesID uuid.UUID, title string) error {
	clean := strings.TrimSpace(title)
	if clean == "" {
		return fmt.Errorf("%w: display title cannot be empty", domain.ErrInvalidInput)
	}

	if _, err := s.store.WriteClient().Series.UpdateOneID(seriesID).
		SetTitleCanonical(clean).
		SetTitleCanonicalLocked(true).
		Save(ctx); err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: series not found", domain.ErrNotFound)
		}

		return fmt.Errorf("set display title: %w", err)
	}

	return nil
}

// DeleteSeries removes a Series from SQLite. Disk files inside Library.root_path are NEVER deleted
// unless deleteFiles is explicitly true, and even then removal is strictly confined via os.Root.
func (s *Service) DeleteSeries(ctx context.Context, seriesID uuid.UUID, deleteFiles bool) error {
	row, err := s.store.WriteClient().Series.Query().
		Where(series.IDEQ(seriesID)).
		WithLibrary().
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: series not found", domain.ErrNotFound)
		}

		return fmt.Errorf("load series for delete: %w", err)
	}

	if err := s.store.WriteClient().Series.DeleteOneID(seriesID).Exec(ctx); err != nil {
		return fmt.Errorf("delete series: %w", err)
	}

	if row.CoverKey != "" && s.covers != nil {
		_ = s.covers.Delete(row.CoverKey)
	}

	if deleteFiles && row.Edges.Library != nil && row.FolderName != "" {
		root, rErr := os.OpenRoot(row.Edges.Library.RootPath)
		if rErr == nil {
			defer func() { _ = root.Close() }()
			if rmErr := root.RemoveAll(row.FolderName); rmErr != nil {
				s.logger.Warn("failed removing series folder on disk",
					slog.String("folder", row.FolderName),
					slog.String("error", rmErr.Error()),
				)
			}
		}
	}

	return nil
}

// CountMissingMonitored returns total visible monitored chapters lacking a MediaFile across monitored series (for sidebar badge).
func (s *Service) CountMissingMonitored(ctx context.Context) (int, error) {
	rows, err := s.store.ReadClient().Chapter.Query().
		Where(
			chapter.MonitoredEQ(true),
			chapter.MediaFileIDIsNil(),
			chapter.HasSeriesWith(series.MonitoredEQ(true)),
		).
		WithSeries().
		All(ctx)
	if err != nil {
		return 0, fmt.Errorf("count missing monitored chapters: %w", err)
	}

	globalHide := s.GetHideDecimalChapters(ctx)
	count := 0
	for _, ch := range rows {
		if ch.Edges.Series != nil && domain.IsChapterHiddenDecimal(
			ch.NumberNumeric,
			false,
			domain.EffectiveHideDecimalChapters(ch.Edges.Series.HideDecimalChapters, globalHide),
		) {
			continue
		}
		count++
	}

	return count, nil
}

// CountActiveDownloads returns total active or import_pending downloads across all series (for sidebar badge).
func (s *Service) CountActiveDownloads(ctx context.Context) (int, error) {
	count, err := s.store.ReadClient().TrackedDownload.Query().
		Where(trackeddownload.StateIn(
			trackeddownload.StateQueued,
			trackeddownload.StateDownloading,
			trackeddownload.StateCompleted,
			trackeddownload.StateImporting,
			trackeddownload.StateImportPending,
		)).
		Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("count active downloads: %w", err)
	}

	return count, nil
}

// searchSeriesFTS queries SQLite's FTS5 virtual table for instant prefix & multi-token title/alias search.
// Parameterized raw SQL is used because Ent cannot express SQLite FTS5 MATCH / bm25() queries natively.
func (s *Service) searchSeriesFTS(ctx context.Context, rawQuery string, limit int) ([]uuid.UUID, error) {
	ftsExpr := buildFTSQuery(rawQuery)
	if ftsExpr == "" {
		return nil, nil
	}

	rows, err := s.store.Read().QueryContext(ctx,
		`SELECT series_id FROM series_fts WHERE series_fts MATCH ? ORDER BY bm25(series_fts) LIMIT ?`,
		ftsExpr, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("fts5 series search: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var ids []uuid.UUID
	for rows.Next() {
		var rawID string
		if scanErr := rows.Scan(&rawID); scanErr != nil {
			return nil, fmt.Errorf("scan fts5 series_id: %w", scanErr)
		}
		if parsed, pErr := uuid.Parse(rawID); pErr == nil {
			ids = append(ids, parsed)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fts5 results: %w", err)
	}

	return ids, nil
}

func buildFTSQuery(raw string) string {
	norm := domain.NormalizeTitle(raw)
	if norm == "" {
		return ""
	}

	fields := strings.Fields(norm)
	terms := make([]string, 0, len(fields))
	for _, f := range fields {
		clean := strings.ReplaceAll(f, `"`, "")
		if clean != "" {
			terms = append(terms, `"`+clean+`"*`)
		}
	}

	return strings.Join(terms, " ")
}

func (s *Service) uniqueSlug(ctx context.Context, title string) string {
	base := domain.Slugify(title)
	candidate := base
	for i := 2; i < 1000; i++ {
		exists, err := s.store.ReadClient().Series.Query().
			Where(series.SlugEQ(candidate)).
			Exist(ctx)
		if err != nil || !exists {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}

	return fmt.Sprintf("%s-%s", base, uuid.NewString()[:8])
}

func insertAliasesTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, aliases []metadata.AliasEntry) error {
	seen := make(map[string]struct{}, len(aliases))
	for _, a := range aliases {
		norm := domain.NormalizeTitle(a.Alias)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}

		src := seriesalias.SourceAnilist
		switch a.Source {
		case "mangadex":
			src = seriesalias.SourceMangadex
		case "mangaupdates":
			src = seriesalias.SourceMangaupdates
		}

		if _, err := tx.SeriesAlias.Create().
			SetSeriesID(seriesID).
			SetAlias(a.Alias).
			SetAliasNormalized(norm).
			SetSource(src).
			Save(ctx); err != nil {
			return fmt.Errorf("save series alias %q: %w", a.Alias, err)
		}
	}

	return nil
}

func insertVolumesTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, volumes []metadata.CanonicalVolume, monitored bool) (map[float64]uuid.UUID, error) {
	volIDByNum := make(map[float64]uuid.UUID, len(volumes))
	for _, v := range volumes {
		builder := tx.Volume.Create().
			SetSeriesID(seriesID).
			SetVolumeNumber(v.VolumeNumber).
			SetVolumeDisplay(v.VolumeDisplay).
			SetTitle(v.Title).
			SetMonitored(monitored)
		if v.ReleaseDate != nil {
			builder.SetReleaseDate(*v.ReleaseDate)
		}
		row, err := builder.Save(ctx)
		if err != nil {
			return nil, fmt.Errorf("save volume %s: %w", v.VolumeDisplay, err)
		}
		volIDByNum[v.VolumeNumber] = row.ID
	}

	return volIDByNum, nil
}

func insertChaptersTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, chapters []metadata.CanonicalChapter, volIDByNum map[float64]uuid.UUID, monitored, hideDecimals bool) error {
	for _, ch := range chapters {
		chMonitored := monitored && !(hideDecimals && domain.IsDecimalChapterNumber(ch.NumberNumeric))
		builder := tx.Chapter.Create().
			SetSeriesID(seriesID).
			SetChapterKind(chapter.ChapterKind(ch.Kind)).
			SetNumberNumeric(ch.NumberNumeric).
			SetNumberDisplay(ch.NumberDisplay).
			SetTitle(ch.Title).
			SetMonitored(chMonitored).
			SetMetadataSource(chapter.MetadataSource(ch.Source))

		if ch.VolumeNumber != nil {
			if volID, ok := volIDByNum[*ch.VolumeNumber]; ok {
				builder.SetVolumeID(volID)
			}
		}
		if ch.ReleasedAt != nil {
			builder.SetReleasedAt(*ch.ReleasedAt)
		}

		if _, err := builder.Save(ctx); err != nil {
			return fmt.Errorf("save chapter %s: %w", ch.NumberDisplay, err)
		}
	}

	return nil
}
