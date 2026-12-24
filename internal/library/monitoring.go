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
	if _, err := s.store.ReadClient().Series.Get(ctx, seriesID); err != nil {
		return 0, mapNotFound("series", err)
	}

	if preset == domain.BulkMonitorNoChange {
		return s.store.ReadClient().Chapter.Query().
			Where(chapter.SeriesIDEQ(seriesID), chapter.MonitoredEQ(true)).
			Count(ctx)
	}

	tx, err := s.store.WriteClient().Tx(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin bulk monitoring tx: %w", err)
	}

	if err := applyBulkPresetTx(ctx, tx, seriesID, preset); err != nil {
		_ = tx.Rollback()
		return 0, err
	}

	monitoredCount, err := tx.Chapter.Query().
		Where(chapter.SeriesIDEQ(seriesID), chapter.MonitoredEQ(true)).
		Count(ctx)
	if err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("count monitored chapters: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit bulk monitoring tx: %w", err)
	}

	return monitoredCount, nil
}

func applyBulkPresetTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, preset domain.BulkMonitorPreset) error {
	switch preset {
	case domain.BulkMonitorAll:
		return setAllMonitoredTx(ctx, tx, seriesID, true)
	case domain.BulkMonitorNone, domain.BulkMonitorFuture:
		return setAllMonitoredTx(ctx, tx, seriesID, false)
	case domain.BulkMonitorMissing:
		return setOwnershipMonitoredTx(ctx, tx, seriesID, true)
	case domain.BulkMonitorExisting:
		return setOwnershipMonitoredTx(ctx, tx, seriesID, false)
	case domain.BulkMonitorFirst:
		return setEdgeItemMonitoredTx(ctx, tx, seriesID, true)
	case domain.BulkMonitorLatest:
		return setEdgeItemMonitoredTx(ctx, tx, seriesID, false)
	case domain.BulkMonitorNoChange:
		return nil
	default:
		return fmt.Errorf("%w: unsupported preset %q", domain.ErrInvalidInput, preset)
	}
}

func setAllMonitoredTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, monitored bool) error {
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

	return nil
}

func setOwnershipMonitoredTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, monitorMissing bool) error {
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

func setEdgeItemMonitoredTx(ctx context.Context, tx *ent.Tx, seriesID uuid.UUID, pickFirst bool) error {
	if err := setAllMonitoredTx(ctx, tx, seriesID, false); err != nil {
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
		return nil
	}
	if !ent.IsNotFound(err) {
		return fmt.Errorf("query target volume: %w", err)
	}

	// Series has no volumes (e.g. unassigned webtoon/manhwa chapters): target first or latest chapter.
	chOrder := ent.Desc(chapter.FieldNumberNumeric)
	if pickFirst {
		chOrder = ent.Asc(chapter.FieldNumberNumeric)
	}
	targetCh, chErr := tx.Chapter.Query().
		Where(chapter.SeriesIDEQ(seriesID)).
		Order(chOrder).
		First(ctx)
	if chErr != nil {
		if ent.IsNotFound(chErr) {
			return nil
		}
		return fmt.Errorf("query target chapter: %w", chErr)
	}

	if _, uErr := tx.Chapter.UpdateOneID(targetCh.ID).SetMonitored(true).Save(ctx); uErr != nil {
		return fmt.Errorf("monitor target chapter: %w", uErr)
	}

	return nil
}
