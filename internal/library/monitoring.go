package library

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/volume"
)

// ApplySeriesMonitoring performs a one-off Servarr bulk monitoring adjustment across all
// existing volumes and chapters of seriesID inside a single transaction.
func (s *Service) ApplySeriesMonitoring(ctx context.Context, seriesID uuid.UUID, preset domain.BulkMonitorPreset) (int, error) {
	ser, err := s.store.ReadClient().Series.Get(ctx, seriesID)
	if err != nil {
		return 0, mapNotFound("series", err)
	}
	hideDecimals := domain.EffectiveHideDecimalChapters(ser.HideDecimalChapters, s.GetHideDecimalChapters(ctx))

	if preset == domain.BulkMonitorNoChange {
		return countVisibleMonitoredChapters(ctx, s.store.ReadClient().Chapter, seriesID, hideDecimals)
	}

	tx, err := s.store.WriteClient().Tx(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin bulk monitoring tx: %w", err)
	}

	if err := applyBulkPresetTx(ctx, tx, seriesID, preset, hideDecimals); err != nil {
		_ = tx.Rollback()
		return 0, err
	}

	monitoredCount, err := countVisibleMonitoredChapters(ctx, tx.Chapter, seriesID, hideDecimals)
	if err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("count monitored chapters: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit bulk monitoring tx: %w", err)
	}

	return monitoredCount, nil
}

func countVisibleMonitoredChapters(ctx context.Context, chClient *ent.ChapterClient, seriesID uuid.UUID, hideDecimals bool) (int, error) {
	rows, err := chClient.Query().
		Where(chapter.SeriesIDEQ(seriesID), chapter.MonitoredEQ(true)).
		All(ctx)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, ch := range rows {
		if domain.IsChapterHiddenDecimal(ch.NumberNumeric, ch.MediaFileID != nil, hideDecimals) {
			continue
		}
		count++
	}
	return count, nil
}

func unmonitorHiddenDecimalChaptersTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID) error {
	rows, err := tx.Chapter.Query().
		Where(chapter.SeriesIDEQ(seriesID), chapter.MediaFileIDIsNil(), chapter.MonitoredEQ(true)).
		All(ctx)
	if err != nil {
		return fmt.Errorf("query unowned decimal chapters: %w", err)
	}
	var ids []uuid.UUID
	for _, ch := range rows {
		if domain.IsDecimalChapterNumber(ch.NumberNumeric) {
			ids = append(ids, ch.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Chapter.Update().
		Where(chapter.IDIn(ids...)).
		SetMonitored(false).
		Save(ctx); err != nil {
		return fmt.Errorf("unmonitor hidden decimal chapters: %w", err)
	}
	return nil
}

func applyBulkPresetTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, preset domain.BulkMonitorPreset, hideDecimals bool) error {
	switch preset {
	case domain.BulkMonitorAll:
		return setAllMonitoredTx(ctx, tx, seriesID, true, hideDecimals)
	case domain.BulkMonitorNone, domain.BulkMonitorFuture:
		return setAllMonitoredTx(ctx, tx, seriesID, false, hideDecimals)
	case domain.BulkMonitorMissing:
		return setOwnershipMonitoredTx(ctx, tx, seriesID, true, hideDecimals)
	case domain.BulkMonitorExisting:
		return setOwnershipMonitoredTx(ctx, tx, seriesID, false, hideDecimals)
	case domain.BulkMonitorFirst:
		return setEdgeItemMonitoredTx(ctx, tx, seriesID, true, hideDecimals)
	case domain.BulkMonitorLatest:
		return setEdgeItemMonitoredTx(ctx, tx, seriesID, false, hideDecimals)
	case domain.BulkMonitorNoChange:
		return nil
	default:
		return fmt.Errorf("%w: unsupported preset %q", domain.ErrInvalidInput, preset)
	}
}

func setAllMonitoredTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, monitored, hideDecimals bool) error {
	if _, err := tx.Volume.Update().
		Where(volume.SeriesIDEQ(seriesID)).
		SetMonitored(monitored).
		Save(ctx); err != nil {
		return fmt.Errorf("update volumes monitored=%t: %w", monitored, err)
	}
	if _, err := tx.Chapter.Update().
		Where(chapter.SeriesIDEQ(seriesID)).
		SetMonitored(monitored).
		Save(ctx); err != nil {
		return fmt.Errorf("update chapters monitored=%t: %w", monitored, err)
	}
	if monitored && hideDecimals {
		return unmonitorHiddenDecimalChaptersTx(ctx, tx, seriesID)
	}

	return nil
}

func setOwnershipMonitoredTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, monitorMissing, hideDecimals bool) error {
	if _, err := tx.Chapter.Update().
		Where(chapter.SeriesIDEQ(seriesID), chapter.MediaFileIDIsNil()).
		SetMonitored(monitorMissing).
		Save(ctx); err != nil {
		return fmt.Errorf("update missing chapters monitored: %w", err)
	}
	if _, err := tx.Chapter.Update().
		Where(chapter.SeriesIDEQ(seriesID), chapter.MediaFileIDNotNil()).
		SetMonitored(!monitorMissing).
		Save(ctx); err != nil {
		return fmt.Errorf("update existing chapters monitored: %w", err)
	}
	if monitorMissing && hideDecimals {
		if err := unmonitorHiddenDecimalChaptersTx(ctx, tx, seriesID); err != nil {
			return err
		}
	}

	// Sync each volume's monitored flag to match whether any of its chapters are monitored.
	vols, err := tx.Volume.Query().
		Where(volume.SeriesIDEQ(seriesID)).
		WithChapters().
		All(ctx)
	if err != nil {
		return fmt.Errorf("load volumes for sync: %w", err)
	}

	for _, vol := range vols {
		want := len(vol.Edges.Chapters) == 0 && monitorMissing
		for _, ch := range vol.Edges.Chapters {
			if ch.Monitored {
				want = true
				break
			}
		}
		if vol.Monitored != want {
			if _, err := tx.Volume.UpdateOneID(vol.ID).SetMonitored(want).Save(ctx); err != nil {
				return fmt.Errorf("sync volume %s monitored: %w", vol.VolumeDisplay, err)
			}
		}
	}

	return nil
}

func setEdgeItemMonitoredTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, pickFirst, hideDecimals bool) error {
	if err := setAllMonitoredTx(ctx, tx, seriesID, false, hideDecimals); err != nil {
		return err
	}

	volOrder := ent.Desc(volume.FieldVolumeNumber)
	if pickFirst {
		volOrder = ent.Asc(volume.FieldVolumeNumber)
	}

	targetVol, err := tx.Volume.Query().
		Where(volume.SeriesIDEQ(seriesID)).
		Order(volOrder).
		First(ctx)
	if err == nil {
		if _, uErr := tx.Volume.UpdateOneID(targetVol.ID).SetMonitored(true).Save(ctx); uErr != nil {
			return fmt.Errorf("monitor target volume: %w", uErr)
		}
		if _, uErr := tx.Chapter.Update().
			Where(chapter.SeriesIDEQ(seriesID), chapter.VolumeIDEQ(targetVol.ID)).
			SetMonitored(true).
			Save(ctx); uErr != nil {
			return fmt.Errorf("monitor target volume chapters: %w", uErr)
		}
		if hideDecimals {
			return unmonitorHiddenDecimalChaptersTx(ctx, tx, seriesID)
		}
		return nil
	}
	if !ent.IsNotFound(err) {
		return fmt.Errorf("query target volume: %w", err)
	}

	// Series has no volumes (e.g. unassigned webtoon/manhwa chapters): target first or latest visible chapter.
	chOrder := ent.Desc(chapter.FieldNumberNumeric)
	if pickFirst {
		chOrder = ent.Asc(chapter.FieldNumberNumeric)
	}
	chs, chErr := tx.Chapter.Query().
		Where(chapter.SeriesIDEQ(seriesID)).
		Order(chOrder).
		All(ctx)
	if chErr != nil {
		return fmt.Errorf("query target chapter: %w", chErr)
	}
	for _, targetCh := range chs {
		if domain.IsChapterHiddenDecimal(targetCh.NumberNumeric, targetCh.MediaFileID != nil, hideDecimals) {
			continue
		}
		if _, uErr := tx.Chapter.UpdateOneID(targetCh.ID).SetMonitored(true).Save(ctx); uErr != nil {
			return fmt.Errorf("monitor target chapter: %w", uErr)
		}
		return nil
	}

	return nil
}
