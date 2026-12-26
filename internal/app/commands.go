package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/auth"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/command"
	"github.com/ddervisis/ChapterCity/internal/jobs"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/notify"
	"github.com/ddervisis/ChapterCity/internal/sysops"
)

func registerCommandHandlers(q *jobs.Queue, store *db.Store, authSvc *auth.Service, libSvc *library.Service, acqSvc *acquisition.Service, sysSvc *sysops.Service, notifier notify.Dispatcher) {
	q.Register(command.NameCheckHealth, func(ctx context.Context, _ *ent.Command) (string, error) {
		if err := store.HealthCheck(ctx); err != nil {
			if notifier != nil {
				notifier.Dispatch(ctx, notify.Event{
					Kind:    notify.EventHealthIssue,
					Message: "Health check failed: " + err.Error(),
				})
			}
			return "", err
		}
		return "Database and services healthy.", nil
	})

	q.Register(command.NameHousekeeping, func(ctx context.Context, _ *ent.Command) (string, error) {
		removed, err := libSvc.CleanupRecycleBin(ctx)
		if err != nil {
			return "", err
		}
		purged := 0
		if authSvc != nil {
			n, pErr := authSvc.PurgeExpiredSessions(ctx)
			if pErr != nil {
				return "", pErr
			}
			purged = n
		}
		return fmt.Sprintf("Housekeeping complete (%d recycled file(s) pruned, %d expired session(s) purged).", removed, purged), nil
	})

	q.Register(command.NameSyncDefinitions, func(ctx context.Context, _ *ent.Command) (string, error) {
		res, err := acqSvc.SyncDefinitions(ctx)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Definitions synced: %d updated, %d skipped, %d removed.", res.Synced, res.Skipped, res.Removed), nil
	})

	q.Register(command.NameRefreshSeries, buildRefreshHandler(libSvc))
	q.Register(command.NameDiskScan, buildDiskScanHandler(libSvc))
	q.Register(command.NameSeriesSearch, buildAutoSearchHandler(store, acqSvc))
	q.Register(command.NameVolumeSearch, buildAutoSearchHandler(store, acqSvc))
	q.Register(command.NameChapterSearch, buildAutoSearchHandler(store, acqSvc))

	q.Register(command.NameRssSync, func(ctx context.Context, _ *ent.Command) (string, error) {
		res, err := acqSvc.RunRSSSync(ctx)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("RSS sync polled %d indexer(s) across %d series: grabbed %d release(s).",
			res.IndexersPolled, res.SeriesChecked, res.ReleasesGrabbed), nil
	})

	q.Register(command.NameBackupDatabase, func(ctx context.Context, _ *ent.Command) (string, error) {
		if sysSvc == nil {
			return "Backup service unavailable.", nil
		}
		info, err := sysSvc.CreateBackup(ctx, "scheduled")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Scheduled backup created: %s (%d bytes).", info.Name, info.SizeBytes), nil
	})
}

func buildRefreshHandler(libSvc *library.Service) jobs.Handler {
	return func(ctx context.Context, cmd *ent.Command) (string, error) {
		if sid, ok := parseCommandUUID(cmd.BodyJSON, "series_id"); ok {
			res, err := libSvc.RefreshSeries(ctx, sid)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Refreshed series (+%d ch / +%d vol).", res.ChaptersAdded, res.VolumesAdded), nil
		}
		items, err := libSvc.ListSeries(ctx, library.SeriesListFilter{})
		if err != nil {
			return "", err
		}
		refreshed := 0
		for _, it := range items {
			if _, rErr := libSvc.RefreshSeries(ctx, it.ID); rErr == nil {
				refreshed++
			}
		}
		return fmt.Sprintf("Refreshed %d / %d series.", refreshed, len(items)), nil
	}
}

func buildDiskScanHandler(libSvc *library.Service) jobs.Handler {
	return func(ctx context.Context, cmd *ent.Command) (string, error) {
		if sid, ok := parseCommandUUID(cmd.BodyJSON, "series_id"); ok {
			res, err := libSvc.RescanSeriesDisk(ctx, sid)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Scanned %d file(s), %d chapter(s) matched.", res.FilesFound, res.ChaptersMatched), nil
		}
		items, err := libSvc.ListSeries(ctx, library.SeriesListFilter{})
		if err != nil {
			return "", err
		}
		files := 0
		for _, it := range items {
			if res, sErr := libSvc.RescanSeriesDisk(ctx, it.ID); sErr == nil {
				files += res.FilesFound
			}
		}
		return fmt.Sprintf("Scanned %d series (%d file(s) indexed).", len(items), files), nil
	}
}

func buildAutoSearchHandler(store *db.Store, acqSvc *acquisition.Service) jobs.Handler {
	return func(ctx context.Context, cmd *ent.Command) (string, error) {
		seriesID, ok := parseCommandUUID(cmd.BodyJSON, "series_id")
		if !ok {
			return "No series_id supplied.", nil
		}

		req := acquisition.SearchRequest{
			SeriesID: seriesID,
			Auto:     true,
		}
		if vid, vOk := parseCommandUUID(cmd.BodyJSON, "volume_id"); vOk {
			req.VolumeID = &vid
		}
		if cid, cOk := parseCommandUUID(cmd.BodyJSON, "chapter_id"); cOk {
			req.ChapterID = &cid
		}

		// For Series-level automatic search, skip cleanly when zero chapters are monitored.
		if req.VolumeID == nil && req.ChapterID == nil {
			monCount, err := store.ReadClient().Chapter.Query().
				Where(chapter.SeriesIDEQ(seriesID), chapter.MonitoredEQ(true)).
				Count(ctx)
			if err != nil {
				return "", err
			}
			if monCount == 0 {
				return "Skipped series search: no monitored chapters.", nil
			}
		}

		resp, err := acqSvc.InteractiveSearch(ctx, req)
		if err != nil {
			return "", err
		}

		for _, cand := range resp.Candidates {
			if !cand.Score.Accepted {
				continue
			}
			var idxUUID *uuid.UUID
			if parsedIdx, pErr := uuid.Parse(cand.Release.IndexerID); pErr == nil {
				idxUUID = &parsedIdx
			}
			if gErr := acqSvc.GrabRelease(ctx, acquisition.GrabInput{
				SeriesID:       seriesID,
				ChapterID:      req.ChapterID,
				VolumeID:       req.VolumeID,
				IndexerID:      idxUUID,
				ReleaseTitle:   cand.Release.Title,
				IndexerName:    cand.Release.IndexerName,
				Protocol:       cand.Release.Protocol,
				DownloadURL:    cand.Release.DownloadURL,
				QualityTier:    string(cand.Parsed.QualityTier),
				LanguageCode:   cand.Parsed.LanguageCode,
				ScanlatorGroup: cand.Parsed.ScanlatorGroup,
			}); gErr != nil {
				return "", gErr
			}
			return fmt.Sprintf("Grabbed top candidate: %s (%s).", cand.Release.Title, cand.Release.IndexerName), nil
		}

		return fmt.Sprintf("Searched %s (%d candidate(s), none accepted by profile).", resp.TargetLabel, len(resp.Candidates)), nil
	}
}

func parseCommandUUID(body map[string]any, key string) (uuid.UUID, bool) {
	if body == nil {
		return uuid.Nil, false
	}
	raw, ok := body[key].(string)
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, false
	}

	return id, true
}
