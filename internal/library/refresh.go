package library

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/ent/seriesalias"
	"github.com/ddervisis/ChapterCity/internal/metadata"
)

// RefreshResult summarizes updates applied during a Series metadata refresh.
type RefreshResult struct {
	VolumesAdded    int
	ChaptersAdded   int
	ChaptersUpdated int
}

// RefreshSeries re-fetches merged AniList/MangaDex/MangaUpdates metadata for a tracked Series,
// backfills contiguous chapters/volumes, enriches chapter titles/volumes/dates, and preserves
// locked display titles, existing monitoring choices, and disk MediaFile links.
func (s *Service) RefreshSeries(ctx context.Context, seriesID uuid.UUID) (*RefreshResult, error) {
	if s.meta == nil {
		return nil, fmt.Errorf("%w: metadata service unavailable", domain.ErrInvalidInput)
	}

	row, err := s.store.ReadClient().Series.Query().
		Where(series.IDEQ(seriesID)).
		WithAliases().
		WithVolumes().
		WithChapters(func(cq *ent.ChapterQuery) {
			cq.WithMediaFile()
		}).
		Only(ctx)
	if err != nil {
		return nil, mapNotFound("series", err)
	}

	nsfwEnabled, err := s.GetNSFWEnabled(ctx)
	if err != nil {
		return nil, err
	}

	mdID := ""
	if row.MangadexID != nil {
		mdID = *row.MangadexID
	}

	resolved, err := s.meta.ResolveSeries(ctx, metadata.ResolveRequest{
		AniListID:      row.AnilistID,
		MangaDexID:     mdID,
		MangaUpdatesID: row.MangaupdatesID,
		TitleHint:      row.TitleCanonical,
		AllowNSFW:      nsfwEnabled || row.IsAdult,
	})
	if err != nil {
		return nil, err
	}

	coverKey := row.CoverKey
	if coverKey == "" && resolved.CoverURL != "" {
		coverKey = s.cacheCoverBestEffort(ctx, row.ID, resolved.CoverURL)
	}

	tx, err := s.store.WriteClient().Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refresh series tx: %w", err)
	}

	hideDecimals := domain.EffectiveHideDecimalChapters(row.HideDecimalChapters, s.GetHideDecimalChapters(ctx))
	res, err := applyRefreshTx(ctx, tx, row, resolved, coverKey, hideDecimals)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refresh series tx: %w", err)
	}

	return res, nil
}

func applyRefreshTx(ctx context.Context, tx *ent.Tx, row *ent.Series, resolved *metadata.ResolvedSeries, coverKey string, hideDecimals bool) (*RefreshResult, error) {
	if err := updateSeriesMetaTx(ctx, tx, row, resolved, coverKey); err != nil {
		return nil, err
	}

	if err := upsertMissingAliasesTx(ctx, tx, row, resolved.Aliases); err != nil {
		return nil, err
	}

	volIDByNum, addedVols, err := upsertVolumesTx(ctx, tx, row, resolved.Volumes)
	if err != nil {
		return nil, err
	}

	addedCh, updatedCh, err := upsertChaptersTx(ctx, tx, row, resolved.Chapters, volIDByNum, hideDecimals)
	if err != nil {
		return nil, err
	}

	return &RefreshResult{
		VolumesAdded:    addedVols,
		ChaptersAdded:   addedCh,
		ChaptersUpdated: updatedCh,
	}, nil
}

func updateSeriesMetaTx(ctx context.Context, tx *ent.Tx, row *ent.Series, resolved *metadata.ResolvedSeries, coverKey string) error {
	now := time.Now().UTC()
	u := tx.Series.UpdateOneID(row.ID).
		SetTitleRomaji(resolved.TitleRomaji).
		SetTitleNative(resolved.TitleNative).
		SetPublicationStatus(series.PublicationStatus(resolved.Status)).
		SetSynopsisHTML(resolved.SynopsisHTML).
		SetGenresJSON(resolved.Genres).
		SetExtraMetaJSON(resolved.ExtraMeta).
		SetLastMetadataSyncAt(now)

	applyOptionalSeriesRefreshFields(u, row, resolved, coverKey)

	if _, err := u.Save(ctx); err != nil {
		return fmt.Errorf("update refreshed series metadata: %w", err)
	}

	return nil
}

func applyOptionalSeriesRefreshFields(u *ent.SeriesUpdateOne, row *ent.Series, resolved *metadata.ResolvedSeries, coverKey string) {
	if !row.TitleCanonicalLocked && strings.TrimSpace(resolved.TitleCanonical) != "" {
		u.SetTitleCanonical(resolved.TitleCanonical)
	}
	if coverKey != "" && row.CoverKey == "" {
		u.SetCoverKey(coverKey)
	}
	if resolved.CoverURL != "" {
		u.SetCoverSourceURL(resolved.CoverURL)
	}
	if row.StartYear == nil && resolved.StartYear != nil && *resolved.StartYear > 0 {
		u.SetStartYear(*resolved.StartYear)
	}
	if row.StartDate == "" && resolved.StartDate != "" {
		u.SetStartDate(resolved.StartDate)
	}

	applyMissingExternalIDs(u, row, resolved)
}

func applyMissingExternalIDs(u *ent.SeriesUpdateOne, row *ent.Series, resolved *metadata.ResolvedSeries) {
	if row.AnilistID == nil && resolved.AniListID != nil && *resolved.AniListID > 0 {
		u.SetAnilistID(*resolved.AniListID)
	}
	if (row.MangadexID == nil || *row.MangadexID == "") && resolved.MangaDexID != "" {
		u.SetMangadexID(resolved.MangaDexID)
	}
	if row.MangaupdatesID == nil && resolved.MangaUpdatesID != nil && *resolved.MangaUpdatesID > 0 {
		u.SetMangaupdatesID(*resolved.MangaUpdatesID)
	}
	if row.MalID == nil && resolved.MALID != nil && *resolved.MALID > 0 {
		u.SetMalID(*resolved.MALID)
	}
}

func upsertMissingAliasesTx(ctx context.Context, tx *ent.Tx, row *ent.Series, incoming []metadata.AliasEntry) error {
	existing := make(map[string]struct{}, len(row.Edges.Aliases))
	for _, a := range row.Edges.Aliases {
		existing[a.AliasNormalized] = struct{}{}
	}

	for _, a := range incoming {
		norm := domain.NormalizeTitle(a.Alias)
		if norm == "" {
			continue
		}
		if _, ok := existing[norm]; ok {
			continue
		}
		existing[norm] = struct{}{}

		src := seriesalias.SourceAnilist
		switch a.Source {
		case "mangadex":
			src = seriesalias.SourceMangadex
		case "mangaupdates":
			src = seriesalias.SourceMangaupdates
		}

		if _, err := tx.SeriesAlias.Create().
			SetSeriesID(row.ID).
			SetAlias(a.Alias).
			SetAliasNormalized(norm).
			SetSource(src).
			Save(ctx); err != nil {
			return fmt.Errorf("add series alias %q: %w", a.Alias, err)
		}
	}

	return nil
}

func upsertVolumesTx(ctx context.Context, tx *ent.Tx, row *ent.Series, incoming []metadata.CanonicalVolume) (map[float64]uuid.UUID, int, error) {
	volIDByNum := make(map[float64]uuid.UUID, len(row.Edges.Volumes)+len(incoming))
	for _, v := range row.Edges.Volumes {
		volIDByNum[v.VolumeNumber] = v.ID
	}

	added := 0
	for _, v := range incoming {
		if _, ok := volIDByNum[v.VolumeNumber]; ok {
			continue
		}
		b := tx.Volume.Create().
			SetSeriesID(row.ID).
			SetVolumeNumber(v.VolumeNumber).
			SetVolumeDisplay(v.VolumeDisplay).
			SetTitle(v.Title).
			SetMonitored(row.MonitorNewChapters)
		if v.ReleaseDate != nil {
			b.SetReleaseDate(*v.ReleaseDate)
		}
		created, err := b.Save(ctx)
		if err != nil {
			return nil, added, fmt.Errorf("create volume %s: %w", v.VolumeDisplay, err)
		}
		volIDByNum[v.VolumeNumber] = created.ID
		added++
	}

	return volIDByNum, added, nil
}

type chapterLookupKey struct {
	kind domain.ChapterKind
	num  float64
}

func upsertChaptersTx(
	ctx context.Context,
	tx *ent.Tx,
	row *ent.Series,
	incoming []metadata.CanonicalChapter,
	volIDByNum map[float64]uuid.UUID,
	hideDecimals bool,
) (added, updated int, err error) {
	existing := make(map[chapterLookupKey]*ent.Chapter, len(row.Edges.Chapters))
	for _, ch := range row.Edges.Chapters {
		existing[chapterLookupKey{kind: domain.ChapterKind(ch.ChapterKind), num: ch.NumberNumeric}] = ch
	}

	for _, ch := range incoming {
		key := chapterLookupKey{kind: ch.Kind, num: ch.NumberNumeric}
		cur, ok := existing[key]
		if !ok {
			if err := createRefreshedChapterTx(ctx, tx, row, ch, volIDByNum, hideDecimals); err != nil {
				return added, updated, err
			}
			added++
			continue
		}

		changed, err := enrichExistingChapterTx(ctx, tx, cur, ch, volIDByNum)
		if err != nil {
			return added, updated, err
		}
		if changed {
			updated++
		}
	}

	return added, updated, nil
}

func createRefreshedChapterTx(ctx context.Context, tx *ent.Tx, row *ent.Series, ch metadata.CanonicalChapter, volIDByNum map[float64]uuid.UUID, hideDecimals bool) error {
	chMonitored := row.MonitorNewChapters && !(hideDecimals && domain.IsDecimalChapterNumber(ch.NumberNumeric))
	b := tx.Chapter.Create().
		SetSeriesID(row.ID).
		SetChapterKind(chapter.ChapterKind(ch.Kind)).
		SetNumberNumeric(ch.NumberNumeric).
		SetNumberDisplay(ch.NumberDisplay).
		SetTitle(ch.Title).
		SetMonitored(chMonitored).
		SetMetadataSource(chapter.MetadataSource(ch.Source))

	if ch.VolumeNumber != nil {
		if volID, ok := volIDByNum[*ch.VolumeNumber]; ok {
			b.SetVolumeID(volID)
		}
	}
	if ch.ReleasedAt != nil {
		b.SetReleasedAt(*ch.ReleasedAt)
	}

	if _, err := b.Save(ctx); err != nil {
		return fmt.Errorf("create refreshed chapter %s: %w", ch.NumberDisplay, err)
	}

	return nil
}

func enrichExistingChapterTx(ctx context.Context, tx *ent.Tx, cur *ent.Chapter, ch metadata.CanonicalChapter, volIDByNum map[float64]uuid.UUID) (bool, error) {
	u := tx.Chapter.UpdateOneID(cur.ID)
	changed := false

	if cur.MetadataSource == chapter.MetadataSourceMangadex && ch.Source == domain.MetadataSourceMangaDex && cur.Title != ch.Title {
		u.SetTitle(ch.Title)
		changed = true
	} else if cur.Title == "" && ch.Title != "" {
		u.SetTitle(ch.Title)
		changed = true
	}
	if applyChapterVolumeSync(u, cur, ch, volIDByNum) {
		changed = true
	}
	if cur.ReleasedAt == nil && ch.ReleasedAt != nil {
		u.SetReleasedAt(*ch.ReleasedAt)
		changed = true
	}

	if !changed {
		return false, nil
	}

	if _, err := u.Save(ctx); err != nil {
		return false, fmt.Errorf("enrich chapter %s: %w", cur.NumberDisplay, err)
	}

	return true, nil
}

func applyChapterVolumeSync(u *ent.ChapterUpdateOne, cur *ent.Chapter, ch metadata.CanonicalChapter, volIDByNum map[float64]uuid.UUID) bool {
	if cur.MetadataSource == chapter.MetadataSourceMangadex && ch.Source == domain.MetadataSourceMangaDex && cur.VolumeID != nil && ch.VolumeNumber == nil {
		u.ClearVolume()
		if cur.Edges.MediaFile != nil && cur.Edges.MediaFile.IsVolumePack {
			u.ClearMediaFile()
		}
		return true
	}
	if cur.VolumeID == nil && ch.VolumeNumber != nil {
		if volID, ok := volIDByNum[*ch.VolumeNumber]; ok {
			u.SetVolumeID(volID)
			return true
		}
	}
	return false
}
