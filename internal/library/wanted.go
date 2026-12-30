package library

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
)

// WantedChapterItem represents one chapter on Wanted -> Missing or Wanted -> Cutoff Unmet.
type WantedChapterItem struct {
	ChapterID       uuid.UUID
	SeriesID        uuid.UUID
	SeriesTitle     string
	SeriesMonitored bool
	LibraryID       uuid.UUID
	LibraryName     string
	VolumeDisplay   string
	NumberNumeric   float64
	NumberDisplay   string
	ChapterTitle    string
	ReleasedAt      *time.Time
	CurrentQuality  string
	CutoffQuality   string
	DownloadState   string
	DownloadLabel   string
}

// ListWantedMissing returns monitored chapters lacking a MediaFile, sorted globally before pagination.
// By default (includeUnmonitoredSeries == false), only monitored series are included (Sonarr master switch).
func (s *Service) ListWantedMissing(ctx context.Context, page, pageSize int, includeUnmonitoredSeries bool, libraryID *uuid.UUID, sortCol, sortDir string) ([]WantedChapterItem, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}

	q := s.store.ReadClient().Chapter.Query().
		Where(
			chapter.MonitoredEQ(true),
			chapter.MediaFileIDIsNil(),
		)
	if !includeUnmonitoredSeries {
		q = q.Where(chapter.HasSeriesWith(series.MonitoredEQ(true)))
	}
	if libraryID != nil && *libraryID != uuid.Nil {
		q = q.Where(chapter.HasSeriesWith(series.LibraryIDEQ(*libraryID)))
	}

	rows, err := q.
		WithSeries(func(sq *ent.SeriesQuery) {
			sq.WithLibrary().WithQualityProfile()
		}).
		WithVolume().
		All(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("list wanted missing: %w", err)
	}

	globalHide := s.GetHideDecimalChapters(ctx)
	activeMap := s.activeDownloadStateByChapter(ctx)
	all := make([]WantedChapterItem, 0, len(rows))
	for _, ch := range rows {
		if ch.Edges.Series != nil && domain.IsChapterHiddenDecimal(
			ch.NumberNumeric,
			false,
			domain.EffectiveHideDecimalChapters(ch.Edges.Series.HideDecimalChapters, globalHide),
		) {
			continue
		}
		all = append(all, mapWantedItem(ch, activeMap))
	}
	return sortAndPaginateWanted(all, page, pageSize, sortCol, sortDir), len(all), nil
}

// ListWantedCutoffUnmet returns monitored owned chapters below their QualityProfile cutoff, sorted globally before pagination.
func (s *Service) ListWantedCutoffUnmet(ctx context.Context, page, pageSize int, includeUnmonitoredSeries bool, libraryID *uuid.UUID, sortCol, sortDir string) ([]WantedChapterItem, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}

	q := s.store.ReadClient().Chapter.Query().
		Where(
			chapter.MonitoredEQ(true),
			chapter.MediaFileIDNotNil(),
		)
	if !includeUnmonitoredSeries {
		q = q.Where(chapter.HasSeriesWith(series.MonitoredEQ(true)))
	}
	if libraryID != nil && *libraryID != uuid.Nil {
		q = q.Where(chapter.HasSeriesWith(series.LibraryIDEQ(*libraryID)))
	}

	rows, err := q.
		WithSeries(func(sq *ent.SeriesQuery) {
			sq.WithLibrary().WithQualityProfile()
		}).
		WithVolume().
		WithMediaFile().
		All(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("list wanted cutoff unmet: %w", err)
	}

	activeMap := s.activeDownloadStateByChapter(ctx)
	var all []WantedChapterItem
	for _, ch := range rows {
		if ch.Edges.Series == nil || ch.Edges.MediaFile == nil {
			continue
		}
		qp := QualityProfileToSpec(ch.Edges.Series.Edges.QualityProfile)
		if !qp.UpgradeAllowed {
			continue
		}
		cutoffRank, _ := qp.TierRank(qp.CutoffTier)
		existingTier := domain.QualityTier(ch.Edges.MediaFile.QualityTier)
		existingRank, _ := qp.TierRank(existingTier)
		if existingRank >= cutoffRank {
			continue
		}

		item := mapWantedItem(ch, activeMap)
		item.CurrentQuality = existingTier.Label()
		item.CutoffQuality = qp.CutoffTier.Label()
		all = append(all, item)
	}

	return sortAndPaginateWanted(all, page, pageSize, sortCol, sortDir), len(all), nil
}

// UnmonitorChapters marks the specified chapter IDs as unmonitored in a single update.
func (s *Service) UnmonitorChapters(ctx context.Context, chapterIDs []uuid.UUID) (int, error) {
	if len(chapterIDs) == 0 {
		return 0, nil
	}
	n, err := s.store.WriteClient().Chapter.Update().
		Where(chapter.IDIn(chapterIDs...)).
		SetMonitored(false).
		Save(ctx)
	if err != nil {
		return 0, fmt.Errorf("unmonitor chapters: %w", err)
	}
	return n, nil
}

func sortAndPaginateWanted(all []WantedChapterItem, page, pageSize int, sortCol, sortDir string) []WantedChapterItem {
	slices.SortStableFunc(all, func(a, b WantedChapterItem) int {
		var order int
		switch sortCol {
		case "series":
			order = cmp.Compare(strings.ToLower(a.SeriesTitle), strings.ToLower(b.SeriesTitle))
		case "library":
			order = cmp.Compare(strings.ToLower(a.LibraryName), strings.ToLower(b.LibraryName))
		case "chapter":
			order = cmp.Compare(a.NumberNumeric, b.NumberNumeric)
		case "title":
			order = cmp.Compare(strings.ToLower(a.ChapterTitle), strings.ToLower(b.ChapterTitle))
		case "quality":
			order = cmp.Compare(strings.ToLower(a.CurrentQuality), strings.ToLower(b.CurrentQuality))
		default: // "released"
			order = cmp.Compare(timePtrUnix(a.ReleasedAt), timePtrUnix(b.ReleasedAt))
		}
		if order == 0 {
			order = cmp.Compare(strings.ToLower(a.SeriesTitle), strings.ToLower(b.SeriesTitle))
		}
		if order == 0 {
			order = cmp.Compare(a.NumberNumeric, b.NumberNumeric)
		}
		if sortDir == "desc" {
			return -order
		}
		return order
	})

	start := (page - 1) * pageSize
	if start >= len(all) {
		return nil
	}
	return all[start:min(start+pageSize, len(all))]
}

func timePtrUnix(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func (s *Service) activeDownloadStateByChapter(ctx context.Context) map[uuid.UUID]string {
	out := make(map[uuid.UUID]string)
	rows, err := s.store.ReadClient().TrackedDownload.Query().
		Where(
			trackeddownload.ChapterIDNotNil(),
			trackeddownload.StateIn(
				trackeddownload.StateQueued,
				trackeddownload.StateDownloading,
				trackeddownload.StateCompleted,
				trackeddownload.StateImporting,
				trackeddownload.StateImportPending,
			),
		).
		All(ctx)
	if err != nil {
		return out
	}
	for _, r := range rows {
		if r.ChapterID != nil {
			out[*r.ChapterID] = string(r.State)
		}
	}
	return out
}

func mapWantedItem(ch *ent.Chapter, activeMap map[uuid.UUID]string) WantedChapterItem {
	item := WantedChapterItem{
		ChapterID:     ch.ID,
		SeriesID:      ch.SeriesID,
		NumberNumeric: ch.NumberNumeric,
		NumberDisplay: ch.NumberDisplay,
		ChapterTitle:  ch.Title,
		ReleasedAt:    ch.ReleasedAt,
		DownloadState: activeMap[ch.ID],
	}
	if item.DownloadState != "" {
		item.DownloadLabel = item.DownloadState
	}
	if ch.Edges.Volume != nil {
		item.VolumeDisplay = ch.Edges.Volume.VolumeDisplay
	}
	if ch.Edges.Series != nil {
		item.SeriesTitle = ch.Edges.Series.TitleCanonical
		item.SeriesMonitored = ch.Edges.Series.Monitored
		item.LibraryID = ch.Edges.Series.LibraryID
		if ch.Edges.Series.Edges.Library != nil {
			item.LibraryName = ch.Edges.Series.Edges.Library.Name
		}
		if ch.Edges.Series.Edges.QualityProfile != nil {
			item.CutoffQuality = domain.QualityTier(ch.Edges.Series.Edges.QualityProfile.CutoffTier).Label()
		}
	}
	return item
}
