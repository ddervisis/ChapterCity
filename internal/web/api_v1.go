package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
)

const jsonKeyMonitored = "monitored"

func registerAPIV1Routes(
	apiV1 *echo.Group,
	authSvc AuthService,
	libSvc LibraryService,
	tasks TaskQueueService,
	acq AcquisitionService,
	sysSvc SystemOpsService,
) {
	apiV1.GET("/system/status", handleAPISystemStatus(authSvc, sysSvc))
	apiV1.GET("/system/health", handleAPISystemHealth(authSvc, sysSvc))
	apiV1.GET("/system/backups", handleAPIBackupsList(sysSvc))
	apiV1.POST("/system/backups", handleAPIBackupsCreate(sysSvc))

	apiV1.GET("/libraries", handleAPILibrariesList(libSvc))
	apiV1.POST("/libraries", handleAPILibrariesCreate(libSvc))

	apiV1.GET("/series", handleAPISeriesList(libSvc))
	apiV1.GET("/series/:id", handleAPISeriesGet(libSvc))
	apiV1.POST("/series/:id/refresh", handleAPISeriesRefresh(libSvc))
	apiV1.DELETE("/series/:id", handleAPISeriesDelete(libSvc))
	apiV1.GET("/series/:id/chapters", handleAPISeriesChapters(libSvc))
	apiV1.POST("/chapters/:id/monitor", handleAPIChapterMonitor(libSvc))

	apiV1.GET("/series/:id/search", handleAPISeriesSearch(acq))
	apiV1.POST("/series/:id/grab", handleAPISeriesGrab(acq))

	apiV1.GET("/queue", handleAPIQueueList(acq))
	apiV1.DELETE("/queue/:id", handleAPIQueueDelete(acq))
	apiV1.GET("/history", handleAPIHistoryList(acq))

	apiV1.GET("/wanted/missing", handleAPIWantedList(libSvc, wantedTabMissing))
	apiV1.GET("/wanted/cutoff", handleAPIWantedList(libSvc, wantedTabCutoff))

	apiV1.GET("/tasks", handleAPITasksList(tasks))
	apiV1.POST("/tasks/run", handleAPITasksRun(tasks))
}

func handleAPISystemStatus(authSvc AuthService, sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sysSvc == nil {
			return c.JSON(http.StatusOK, map[string]any{
				"app":         "Chapter City",
				"auth_method": authSvc.Method(),
				jsonKeyStatus: "ok",
			})
		}
		st := sysSvc.InspectStatus(c.Request().Context(), authSvc, c.Request().Host, c.Request().Header.Get("X-Forwarded-For"))
		return c.JSON(http.StatusOK, map[string]any{
			"app":              "Chapter City",
			"app_version":      st.AppVersion,
			"go_version":       st.GoVersion,
			"os_arch":          st.OSArch,
			"uptime":           st.Uptime,
			"auth_method":      authSvc.Method(),
			"db_size_bytes":    st.DBSizeBytes,
			"wal_size_bytes":   st.WALSizeBytes,
			"hardlinks_active": st.HardlinksActive,
			"pending_restore":  st.PendingRestore,
			"disk_spaces":      st.DiskSpaces,
			"health_issues":    st.HealthIssues,
			jsonKeyStatus:      "ok",
		})
	}
}

func handleAPISystemHealth(authSvc AuthService, sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sysSvc == nil {
			return c.JSON(http.StatusOK, map[string]any{"issues": []any{}})
		}
		st := sysSvc.InspectStatus(c.Request().Context(), authSvc, c.Request().Host, c.Request().Header.Get("X-Forwarded-For"))
		return c.JSON(http.StatusOK, map[string]any{"issues": st.HealthIssues})
	}
}

func handleAPIBackupsList(sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sysSvc == nil {
			return c.JSON(http.StatusOK, map[string]any{"backups": []any{}})
		}
		list, err := sysSvc.ListBackups()
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, map[string]any{"backups": list})
	}
}

func handleAPIBackupsCreate(sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sysSvc == nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "backup service unavailable")
		}
		info, err := sysSvc.CreateBackup(c.Request().Context(), "api")
		if err != nil {
			return err
		}
		return c.JSON(http.StatusCreated, info)
	}
}

func handleAPILibrariesList(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		libs, err := libSvc.ListLibraries(c.Request().Context())
		if err != nil {
			return err
		}
		out := make([]map[string]any, 0, len(libs))
		for _, l := range libs {
			out = append(out, map[string]any{
				"id":           l.Entity.ID.String(),
				jsonKeyName:    l.Entity.Name,
				"root_path":    l.Entity.RootPath,
				"series_count": l.SeriesCount,
			})
		}
		return c.JSON(http.StatusOK, map[string]any{"libraries": out})
	}
}

func handleAPILibrariesCreate(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var body struct {
			Name                  string `json:"name"`
			RootPath              string `json:"root_path"`
			DefaultQualityProfile string `json:"default_quality_profile_id"`
		}
		if err := c.Bind(&body); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON body")
		}
		qpID, err := uuid.Parse(strings.TrimSpace(body.DefaultQualityProfile))
		if err != nil {
			qps, qErr := libSvc.ListQualityProfiles(c.Request().Context())
			if qErr != nil || len(qps) == 0 {
				return echo.NewHTTPError(http.StatusBadRequest, "default_quality_profile_id is required")
			}
			qpID = qps[0].ID
		}
		created, err := libSvc.CreateLibrary(c.Request().Context(), library.CreateInput{
			Name:                  body.Name,
			RootPath:              body.RootPath,
			DefaultQualityProfile: qpID,
		})
		if err != nil {
			return err
		}
		return c.JSON(http.StatusCreated, map[string]any{
			"id":        created.ID.String(),
			jsonKeyName: created.Name,
			"root_path": created.RootPath,
		})
	}
}

func handleAPISeriesList(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		filter := library.SeriesListFilter{
			Query:  strings.TrimSpace(c.QueryParam("q")),
			Status: strings.TrimSpace(c.QueryParam("status")),
			Sort:   strings.TrimSpace(c.QueryParam("sort")),
		}
		if rawLib := strings.TrimSpace(c.QueryParam("library_id")); rawLib != "" {
			if id, err := uuid.Parse(rawLib); err == nil {
				filter.LibraryID = &id
			}
		}
		items, err := libSvc.ListSeries(c.Request().Context(), filter)
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, map[string]any{"series": items, jsonKeyTotal: len(items)})
	}
}

func handleAPISeriesGet(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, errInvalidSeriesID)
		}
		d, err := libSvc.GetSeriesDetail(c.Request().Context(), id)
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, map[string]any{
			"id":                 d.Series.ID.String(),
			"title_canonical":    d.Series.TitleCanonical,
			"title_romaji":       d.Series.TitleRomaji,
			"media_type":         d.Series.MediaType,
			"publication_status": d.Series.PublicationStatus,
			jsonKeyMonitored:     d.Series.Monitored,
			"owned_chapters":     d.OwnedChapters,
			"total_chapters":     d.TotalChapters,
			"missing_monitored":  d.MissingMonitored,
		})
	}
}

func handleAPISeriesRefresh(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, errInvalidSeriesID)
		}
		res, err := libSvc.RefreshSeries(c.Request().Context(), id)
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, res)
	}
}

func handleAPISeriesDelete(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, errInvalidSeriesID)
		}
		deleteFiles := c.QueryParam("delete_files") == boolTrue
		if err := libSvc.DeleteSeries(c.Request().Context(), id, deleteFiles); err != nil {
			return err
		}
		return c.NoContent(http.StatusNoContent)
	}
}

func handleAPISeriesChapters(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, errInvalidSeriesID)
		}
		d, err := libSvc.GetSeriesDetail(c.Request().Context(), id)
		if err != nil {
			return err
		}
		var out []map[string]any
		for _, g := range d.VolumeGroups {
			volDisplay := ""
			if g.Volume != nil {
				volDisplay = g.Volume.VolumeDisplay
			}
			for _, ch := range g.Chapters {
				out = append(out, map[string]any{
					"id":             ch.ID.String(),
					"volume":         volDisplay,
					"number_numeric": ch.NumberNumeric,
					"number_display": ch.NumberDisplay,
					"title":          ch.Title,
					jsonKeyMonitored: ch.Monitored,
					"owned":          ch.MediaFileID != nil,
					"released_at":    ch.ReleasedAt,
				})
			}
		}
		return c.JSON(http.StatusOK, map[string]any{"chapters": out, jsonKeyTotal: len(out)})
	}
}

func handleAPIChapterMonitor(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "invalid chapter id")
		}
		next, err := libSvc.ToggleChapterMonitored(c.Request().Context(), id)
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, map[string]any{"id": id.String(), jsonKeyMonitored: next})
	}
}

func handleAPISeriesSearch(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "acquisition service unavailable")
		}
		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, errInvalidSeriesID)
		}
		resp, err := acq.InteractiveSearch(c.Request().Context(), acquisition.SearchRequest{
			SeriesID:  seriesID,
			ChapterID: parseOptionalUUID(c.QueryParam("chapter_id")),
			VolumeID:  parseOptionalUUID(c.QueryParam("volume_id")),
		})
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, resp)
	}
}

func handleAPISeriesGrab(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "acquisition service unavailable")
		}
		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, errInvalidSeriesID)
		}
		var body struct {
			ChapterID      string `json:"chapter_id"`
			VolumeID       string `json:"volume_id"`
			IndexerID      string `json:"indexer_id"`
			ReleaseTitle   string `json:"release_title"`
			IndexerName    string `json:"indexer_name"`
			Protocol       string `json:"protocol"`
			DownloadURL    string `json:"download_url"`
			QualityTier    string `json:"quality_tier"`
			LanguageCode   string `json:"language_code"`
			ScanlatorGroup string `json:"scanlator_group"`
		}
		if err := c.Bind(&body); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON body")
		}
		if err := acq.GrabRelease(c.Request().Context(), acquisition.GrabInput{
			SeriesID:       seriesID,
			ChapterID:      parseOptionalUUID(body.ChapterID),
			VolumeID:       parseOptionalUUID(body.VolumeID),
			IndexerID:      parseOptionalUUID(body.IndexerID),
			ReleaseTitle:   body.ReleaseTitle,
			IndexerName:    body.IndexerName,
			Protocol:       domain.Protocol(strings.TrimSpace(body.Protocol)),
			DownloadURL:    body.DownloadURL,
			QualityTier:    body.QualityTier,
			LanguageCode:   body.LanguageCode,
			ScanlatorGroup: body.ScanlatorGroup,
		}); err != nil {
			return err
		}
		return c.JSON(http.StatusAccepted, map[string]string{jsonKeyStatus: "queued"})
	}
}

func handleAPIQueueList(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return c.JSON(http.StatusOK, map[string]any{"queue": []any{}})
		}
		items, err := acq.ListQueue(c.Request().Context())
		if err != nil {
			return err
		}
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			out = append(out, map[string]any{
				"id":             it.Entity.ID.String(),
				jsonKeySeriesID:  it.Entity.SeriesID.String(),
				"series_title":   it.SeriesName,
				"client_name":    it.ClientName,
				"release_title":  it.Entity.ReleaseTitle,
				"protocol":       it.Entity.Protocol,
				"state":          it.Entity.State,
				"progress_pct":   it.Entity.ProgressPct,
				"pages_done":     it.Entity.PagesDone,
				"pages_total":    it.Entity.PagesTotal,
				"status_message": it.Entity.StatusMessage,
			})
		}
		return c.JSON(http.StatusOK, map[string]any{"queue": out, jsonKeyTotal: len(out)})
	}
}

func handleAPIQueueDelete(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "acquisition service unavailable")
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "invalid download id")
		}
		if c.QueryParam("blocklist") == boolTrue {
			if err := acq.RemoveAndBlocklist(c.Request().Context(), id, c.QueryParam("reason")); err != nil {
				return err
			}
			return c.NoContent(http.StatusNoContent)
		}
		if err := acq.CancelDownload(c.Request().Context(), id); err != nil {
			return err
		}
		return c.NoContent(http.StatusNoContent)
	}
}

func handleAPIHistoryList(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return c.JSON(http.StatusOK, map[string]any{"history": []any{}})
		}
		limit := 50
		if raw := strings.TrimSpace(c.QueryParam("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
				limit = n
			}
		}
		items, err := acq.ListHistory(c.Request().Context(), strings.TrimSpace(c.QueryParam("event")), limit)
		if err != nil {
			return err
		}
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			out = append(out, map[string]any{
				"id":            it.Entity.ID.String(),
				jsonKeySeriesID: it.Entity.SeriesID.String(),
				"series_title":  it.SeriesName,
				"event_type":    it.Entity.EventType,
				"release_title": it.Entity.ReleaseTitle,
				"quality_tier":  it.Entity.QualityTier,
				"language_code": it.Entity.LanguageCode,
				"occurred_at":   it.Entity.OccurredAt,
			})
		}
		return c.JSON(http.StatusOK, map[string]any{"history": out, jsonKeyTotal: len(out)})
	}
}

func handleAPIWantedList(libSvc LibraryService, tab string) echo.HandlerFunc {
	return func(c echo.Context) error {
		page := 1
		if raw := strings.TrimSpace(c.QueryParam("page")); raw != "" {
			if p, err := strconv.Atoi(raw); err == nil && p > 0 {
				page = p
			}
		}
		includeUnmon := strings.EqualFold(strings.TrimSpace(c.QueryParam("filter")), wantedFilterAll)
		sortCol, sortDir := parseTableSort(c, "released", sortDirDesc, "released", colKeySeries, colKeyChapter, colKeyQuality)

		var (
			items []library.WantedChapterItem
			total int
			err   error
		)
		if tab == wantedTabCutoff {
			items, total, err = libSvc.ListWantedCutoffUnmet(c.Request().Context(), page, wantedPageSize, includeUnmon, sortCol, sortDir)
		} else {
			items, total, err = libSvc.ListWantedMissing(c.Request().Context(), page, wantedPageSize, includeUnmon, sortCol, sortDir)
		}
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, map[string]any{"items": items, jsonKeyTotal: total, "page": page})
	}
}

func handleAPITasksList(tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if tasks == nil {
			return c.JSON(http.StatusOK, map[string]any{"scheduled": []any{}, "recent": []any{}})
		}
		sched, err := tasks.ListScheduledTasks(c.Request().Context())
		if err != nil {
			return err
		}
		cmds, err := tasks.ListRecentCommands(c.Request().Context(), 30)
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, map[string]any{"scheduled": sched, "recent": cmds})
	}
}

func handleAPITasksRun(tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if tasks == nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "task queue unavailable")
		}
		var body struct {
			Task string `json:"task"`
		}
		if err := c.Bind(&body); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON body")
		}
		cmd, created, err := tasks.RunTaskNow(c.Request().Context(), strings.TrimSpace(body.Task))
		if err != nil {
			return err
		}
		return c.JSON(http.StatusAccepted, map[string]any{
			"id":          cmd.ID.String(),
			jsonKeyName:   cmd.Name,
			"created":     created,
			jsonKeyStatus: cmd.Status,
		})
	}
}
