package library

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/ent/volume"
)

// CalendarEntry represents one actual chapter/volume release or estimated upcoming drop on the Calendar page.
type CalendarEntry struct {
	Date          time.Time
	SeriesID      uuid.UUID
	SeriesTitle   string
	ChapterID     uuid.UUID
	NumberDisplay string // e.g. "Ch. 42" or "Vol. 5"
	ChapterTitle  string
	Status        string // "owned" | "upcoming" | "missing" | "unmonitored"
	Monitored     bool
	Estimated     bool
}

// ListCalendarEntries returns dated chapters, dated volumes, and estimated upcoming drops inside [from, to].
func (s *Service) ListCalendarEntries(ctx context.Context, from, to time.Time) ([]CalendarEntry, error) {
	chEntries, err := s.listCalendarChapters(ctx, from, to)
	if err != nil {
		return nil, err
	}
	volEntries, err := s.listCalendarVolumes(ctx, from, to)
	if err != nil {
		return nil, err
	}

	entries := make([]CalendarEntry, 0, len(chEntries)+len(volEntries))
	entries = append(entries, chEntries...)
	entries = append(entries, volEntries...)

	// Project estimated upcoming chapters for RELEASING monitored series inside [max(today, from), to].
	nowDay := truncateDayUTC(time.Now().UTC())
	if !to.Before(nowDay) {
		estStart := nowDay
		if from.After(estStart) {
			estStart = from
		}
		entries = append(entries, s.estimateUpcomingReleases(ctx, estStart, to)...)
	}

	slices.SortStableFunc(entries, func(a, b CalendarEntry) int {
		if c := cmp.Compare(a.Date.Unix(), b.Date.Unix()); c != 0 {
			return c
		}
		return cmp.Compare(a.SeriesTitle, b.SeriesTitle)
	})

	return entries, nil
}

func (s *Service) listCalendarChapters(ctx context.Context, from, to time.Time) ([]CalendarEntry, error) {
	rows, err := s.store.ReadClient().Chapter.Query().
		Where(
			chapter.ReleasedAtGTE(from),
			chapter.ReleasedAtLTE(to),
		).
		WithSeries().
		Order(ent.Asc(chapter.FieldReleasedAt), ent.Asc(chapter.FieldNumberNumeric)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list calendar chapters: %w", err)
	}

	globalHide := s.GetHideDecimalChapters(ctx)
	nowDay := truncateDayUTC(time.Now().UTC())
	entries := make([]CalendarEntry, 0, len(rows))
	for _, ch := range rows {
		if ch.Edges.Series == nil || ch.ReleasedAt == nil {
			continue
		}
		if domain.IsChapterHiddenDecimal(
			ch.NumberNumeric,
			ch.MediaFileID != nil,
			domain.EffectiveHideDecimalChapters(ch.Edges.Series.HideDecimalChapters, globalHide),
		) {
			continue
		}
		monitored := ch.Edges.Series.Monitored && ch.Monitored
		relDay := truncateDayUTC(ch.ReleasedAt.UTC())
		st := "unmonitored"
		switch {
		case ch.MediaFileID != nil:
			st = "owned"
		case monitored && relDay.After(nowDay):
			st = "upcoming"
		case monitored:
			st = "missing"
		}
		entries = append(entries, CalendarEntry{
			Date:          ch.ReleasedAt.UTC(),
			SeriesID:      ch.SeriesID,
			SeriesTitle:   ch.Edges.Series.TitleCanonical,
			ChapterID:     ch.ID,
			NumberDisplay: "Ch. " + ch.NumberDisplay,
			ChapterTitle:  ch.Title,
			Status:        st,
			Monitored:     monitored,
		})
	}
	return entries, nil
}

func (s *Service) listCalendarVolumes(ctx context.Context, from, to time.Time) ([]CalendarEntry, error) {
	vols, err := s.store.ReadClient().Volume.Query().
		Where(
			volume.ReleaseDateNotNil(),
			volume.ReleaseDateGTE(from),
			volume.ReleaseDateLTE(to),
		).
		WithSeries().
		WithChapters().
		Order(ent.Asc(volume.FieldReleaseDate), ent.Asc(volume.FieldVolumeNumber)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list calendar volumes: %w", err)
	}

	nowDay := truncateDayUTC(time.Now().UTC())
	entries := make([]CalendarEntry, 0, len(vols))
	for _, vol := range vols {
		if vol.Edges.Series == nil || vol.ReleaseDate == nil {
			continue
		}
		ownedAll := len(vol.Edges.Chapters) > 0
		for _, ch := range vol.Edges.Chapters {
			if ch.MediaFileID == nil {
				ownedAll = false
				break
			}
		}
		monitored := vol.Edges.Series.Monitored && vol.Monitored
		relDay := truncateDayUTC(vol.ReleaseDate.UTC())
		st := "unmonitored"
		switch {
		case ownedAll:
			st = "owned"
		case monitored && relDay.After(nowDay):
			st = "upcoming"
		case monitored:
			st = "missing"
		}
		entries = append(entries, CalendarEntry{
			Date:          vol.ReleaseDate.UTC(),
			SeriesID:      vol.SeriesID,
			SeriesTitle:   vol.Edges.Series.TitleCanonical,
			NumberDisplay: "Vol. " + vol.VolumeDisplay,
			ChapterTitle:  vol.Title,
			Status:        st,
			Monitored:     monitored,
		})
	}
	return entries, nil
}

func (s *Service) estimateUpcomingReleases(ctx context.Context, from, to time.Time) []CalendarEntry {
	seriesRows, err := s.store.ReadClient().Series.Query().
		Where(
			series.MonitoredEQ(true),
			series.PublicationStatusEQ(series.PublicationStatusReleasing),
		).
		WithChapters(func(cq *ent.ChapterQuery) {
			cq.Where(chapter.ReleasedAtNotNil()).
				Order(ent.Desc(chapter.FieldReleasedAt), ent.Desc(chapter.FieldNumberNumeric)).
				Limit(8)
		}).
		All(ctx)
	if err != nil {
		return nil
	}

	var out []CalendarEntry
	for _, ser := range seriesRows {
		chs := ser.Edges.Chapters
		if len(chs) < 2 || chs[0].ReleasedAt == nil {
			continue
		}
		cadenceDays := estimateMedianCadenceDays(chs)
		if cadenceDays <= 0 {
			continue
		}

		lastDate := truncateDayUTC(chs[0].ReleasedAt.UTC())
		nextNum := math.Floor(chs[0].NumberNumeric) + 1
		step := time.Duration(cadenceDays) * 24 * time.Hour

		for d := lastDate.Add(step); !d.After(to); d = d.Add(step) {
			if !d.Before(from) {
				out = append(out, CalendarEntry{
					Date:          d,
					SeriesID:      ser.ID,
					SeriesTitle:   ser.TitleCanonical,
					NumberDisplay: "Ch. " + domain.FormatChapterNumber(nextNum),
					ChapterTitle:  "Estimated release",
					Status:        "upcoming",
					Monitored:     true,
					Estimated:     true,
				})
			}
			nextNum++
			if len(out) > 200 {
				break
			}
		}
	}
	return out
}

func estimateMedianCadenceDays(chs []*ent.Chapter) int {
	var diffs []int
	for i := 0; i+1 < len(chs); i++ {
		if chs[i].ReleasedAt == nil || chs[i+1].ReleasedAt == nil {
			continue
		}
		days := int(math.Round(chs[i].ReleasedAt.Sub(*chs[i+1].ReleasedAt).Hours() / 24))
		if days >= 1 && days <= 60 {
			diffs = append(diffs, days)
		}
	}
	if len(diffs) == 0 {
		return 0
	}
	slices.Sort(diffs)
	return diffs[len(diffs)/2]
}

func truncateDayUTC(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
