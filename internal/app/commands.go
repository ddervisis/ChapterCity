package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/auth"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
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
		return res.FormatSummary(), nil
	})

	q.Register(command.NameRefreshSeries, buildRefreshHandler(libSvc))
	q.Register(command.NameDiskScan, buildDiskScanHandler(libSvc))
	q.Register(command.NameLibraryImport, buildLibraryImportHandler(libSvc))
	q.Register(command.NameSeriesSearch, buildAutoSearchHandler(acqSvc))
	q.Register(command.NameVolumeSearch, buildAutoSearchHandler(acqSvc))
	q.Register(command.NameChapterSearch, buildAutoSearchHandler(acqSvc))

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

func buildLibraryImportHandler(libSvc *library.Service) jobs.Handler {
	return func(ctx context.Context, cmd *ent.Command) (string, error) {
		libID, ok := parseCommandUUID(cmd.BodyJSON, "library_id")
		if !ok {
			return "", fmt.Errorf("%w: library_id required for LibraryImport command", domain.ErrInvalidInput)
		}
		folderName := parseCommandString(cmd.BodyJSON, "folder_name")
		if folderName == "" {
			return "", fmt.Errorf("%w: folder_name required for LibraryImport command", domain.ErrInvalidInput)
		}

		qpID, _ := parseCommandUUID(cmd.BodyJSON, "quality_profile_id")
		var rpID *uuid.UUID
		if parsedRP, rpOk := parseCommandUUID(cmd.BodyJSON, "release_profile_id"); rpOk {
			rpID = &parsedRP
		}

		created, scanRes, err := libSvc.ImportExistingFolder(ctx, library.ImportExistingInput{
			FolderName: folderName,
			AddSeriesInput: library.AddSeriesInput{
				LibraryID:        libID,
				AniListID:        parseCommandIntPtr(cmd.BodyJSON, "anilist_id"),
				MangaDexID:       parseCommandString(cmd.BodyJSON, "mangadex_id"),
				MangaUpdatesID:   parseCommandInt64Ptr(cmd.BodyJSON, "mangaupdates_id"),
				TitleHint:        parseCommandString(cmd.BodyJSON, "title_hint"),
				QualityProfileID: qpID,
				ReleaseProfileID: rpID,
				MonitoringMode:   domain.ParseMonitoringMode(parseCommandString(cmd.BodyJSON, "monitoring_mode")),
			},
		})
		if err != nil {
			return "", err
		}

		matched, unmatched := 0, 0
		if scanRes != nil {
			matched = scanRes.ChaptersMatched
			unmatched = scanRes.UnmatchedFiles
		}
		if unmatched > 0 {
			return fmt.Sprintf("Imported %q (%d chapter(s) matched, %d unmatched).", created.TitleCanonical, matched, unmatched), nil
		}
		return fmt.Sprintf("Imported %q (%d chapter(s) matched).", created.TitleCanonical, matched), nil
	}
}

func parseCommandString(body map[string]any, key string) string {
	if body == nil {
		return ""
	}
	s, _ := body[key].(string)
	return strings.TrimSpace(s)
}

func parseCommandIntPtr(body map[string]any, key string) *int {
	if body == nil {
		return nil
	}
	switch v := body[key].(type) {
	case float64:
		if int(v) > 0 {
			n := int(v)
			return &n
		}
	case int:
		if v > 0 {
			return &v
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return &n
		}
	}
	return nil
}

func parseCommandInt64Ptr(body map[string]any, key string) *int64 {
	if body == nil {
		return nil
	}
	switch v := body[key].(type) {
	case float64:
		if int64(v) > 0 {
			n := int64(v)
			return &n
		}
	case int64:
		if v > 0 {
			return &v
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
			return &n
		}
	}
	return nil
}

func buildAutoSearchHandler(acqSvc *acquisition.Service) jobs.Handler {
	return func(ctx context.Context, cmd *ent.Command) (string, error) {
		seriesID, ok := parseCommandUUID(cmd.BodyJSON, "series_id")
		if !ok {
			return "No series_id supplied.", nil
		}

		req := acquisition.SearchRequest{
			SeriesID: seriesID,
			Scope:    parseCommandString(cmd.BodyJSON, "scope"),
			Auto:     true,
		}
		if vid, vOk := parseCommandUUID(cmd.BodyJSON, "volume_id"); vOk {
			req.VolumeID = &vid
		}
		if cid, cOk := parseCommandUUID(cmd.BodyJSON, "chapter_id"); cOk {
			req.ChapterID = &cid
		}

		res, err := acqSvc.AutoSearchAndGrab(ctx, req)
		if err != nil {
			return "", err
		}
		return res.FormatSummary(), nil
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
