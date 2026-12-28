package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humaecho"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/sysops"
)

func registerAPIV1(
	e *echo.Echo,
	authSvc AuthService,
	libSvc LibraryService,
	tasks TaskQueueService,
	acq AcquisitionService,
	sysSvc SystemOpsService,
) huma.API {
	apiGroup := e.Group("", apiRequestMetaMiddleware(), apiKeyMiddleware(authSvc))
	api := humaecho.NewV4WithGroup(e, apiGroup, newHumaConfig())

	registerAPISystemOps(api, authSvc, sysSvc)
	registerAPILibrarySeriesOps(api, libSvc)
	registerAPIAcquisitionOps(api, libSvc, acq)
	registerAPITaskOps(api, tasks)

	return api
}

// --- System endpoints ---

type apiSystemStatusBody struct {
	App             string                 `json:"app"`
	AppVersion      string                 `json:"app_version,omitempty"`
	GoVersion       string                 `json:"go_version,omitempty"`
	OSArch          string                 `json:"os_arch,omitempty"`
	Uptime          string                 `json:"uptime,omitempty"`
	AuthMethod      domain.AuthMethod      `json:"auth_method"`
	DBSizeBytes     int64                  `json:"db_size_bytes"`
	WALSizeBytes    int64                  `json:"wal_size_bytes"`
	HardlinksActive bool                   `json:"hardlinks_active"`
	PendingRestore  bool                   `json:"pending_restore"`
	DiskSpaces      []sysops.DiskSpaceInfo `json:"disk_spaces,omitempty"`
	HealthIssues    []sysops.HealthIssue   `json:"health_issues,omitempty"`
	Status          string                 `json:"status"`
}

type apiSystemStatusOutput struct{ Body apiSystemStatusBody }

type apiSystemHealthOutput struct {
	Body struct {
		Issues []sysops.HealthIssue `json:"issues"`
	}
}

type apiBackupsListOutput struct {
	Body struct {
		Backups []sysops.BackupInfo `json:"backups"`
	}
}

type apiBackupCreateOutput struct{ Body *sysops.BackupInfo }

func registerAPISystemOps(api huma.API, authSvc AuthService, sysSvc SystemOpsService) {
	huma.Register(api, huma.Operation{
		OperationID: "get-system-status",
		Method:      http.MethodGet,
		Path:        "/api/v1/system/status",
		Summary:     "Runtime info, database size, disk spaces, and active health issues",
		Tags:        []string{apiTagSystem},
	}, func(ctx context.Context, _ *struct{}) (*apiSystemStatusOutput, error) {
		if sysSvc == nil {
			return &apiSystemStatusOutput{Body: apiSystemStatusBody{
				App:        "Chapter City",
				AuthMethod: authSvc.Method(),
				Status:     "ok",
			}}, nil
		}
		meta := apiReqMetaFromContext(ctx)
		st := sysSvc.InspectStatus(ctx, authSvc, meta.Host, meta.XFF)
		return &apiSystemStatusOutput{Body: apiSystemStatusBody{
			App:             "Chapter City",
			AppVersion:      st.AppVersion,
			GoVersion:       st.GoVersion,
			OSArch:          st.OSArch,
			Uptime:          st.Uptime,
			AuthMethod:      authSvc.Method(),
			DBSizeBytes:     st.DBSizeBytes,
			WALSizeBytes:    st.WALSizeBytes,
			HardlinksActive: st.HardlinksActive,
			PendingRestore:  st.PendingRestore,
			DiskSpaces:      st.DiskSpaces,
			HealthIssues:    st.HealthIssues,
			Status:          "ok",
		}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-system-health",
		Method:      http.MethodGet,
		Path:        "/api/v1/system/health",
		Summary:     "Active health checks and exposure warnings",
		Tags:        []string{apiTagSystem},
	}, func(ctx context.Context, _ *struct{}) (*apiSystemHealthOutput, error) {
		out := &apiSystemHealthOutput{}
		out.Body.Issues = []sysops.HealthIssue{}
		if sysSvc != nil {
			meta := apiReqMetaFromContext(ctx)
			st := sysSvc.InspectStatus(ctx, authSvc, meta.Host, meta.XFF)
			if st.HealthIssues != nil {
				out.Body.Issues = st.HealthIssues
			}
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-system-backups",
		Method:      http.MethodGet,
		Path:        "/api/v1/system/backups",
		Summary:     "List saved backup ZIPs",
		Tags:        []string{apiTagSystem},
	}, func(ctx context.Context, _ *struct{}) (*apiBackupsListOutput, error) {
		out := &apiBackupsListOutput{}
		out.Body.Backups = []sysops.BackupInfo{}
		if sysSvc == nil {
			return out, nil
		}
		list, err := sysSvc.ListBackups()
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		if list != nil {
			out.Body.Backups = list
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-system-backup",
		Method:        http.MethodPost,
		Path:          "/api/v1/system/backups",
		Summary:       "Create a new backup ZIP immediately",
		Tags:          []string{apiTagSystem},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, _ *struct{}) (*apiBackupCreateOutput, error) {
		if sysSvc == nil {
			return nil, newAPIStatusError(ctx, http.StatusServiceUnavailable, "backup service unavailable")
		}
		info, err := sysSvc.CreateBackup(ctx, "api")
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		return &apiBackupCreateOutput{Body: info}, nil
	})
}

// --- Root Folders & Series endpoints ---

type apiRootFolderItem struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	RootPath    string `json:"root_path"`
	SeriesCount int    `json:"series_count,omitempty"`
}

type apiRootFoldersListOutput struct {
	Body struct {
		RootFolders []apiRootFolderItem `json:"root_folders"`
	}
}

type apiRootFolderCreateInput struct {
	Body struct {
		Name                  string `json:"name" required:"true"`
		RootPath              string `json:"root_path" required:"true"`
		DefaultQualityProfile string `json:"default_quality_profile_id,omitempty"`
	}
}

type apiRootFolderCreateOutput struct{ Body apiRootFolderItem }

type apiSeriesListInput struct {
	Query        string `query:"q" doc:"Full-text search query"`
	RootFolderID string `query:"root_folder_id" doc:"Filter by Root Folder UUID"`
	Status       string `query:"status" doc:"Filter by publication status"`
	Sort         string `query:"sort" doc:"Sort column"`
}

type apiSeriesListOutput struct {
	Body struct {
		Series []library.SeriesListItem `json:"series"`
		Total  int                      `json:"total"`
	}
}

type apiIDPathInput struct {
	ID string `path:"id" doc:"Resource UUID"`
}

type apiSeriesDetailBody struct {
	ID                string `json:"id"`
	TitleCanonical    string `json:"title_canonical"`
	TitleRomaji       string `json:"title_romaji"`
	MediaType         string `json:"media_type"`
	PublicationStatus string `json:"publication_status"`
	Monitored         bool   `json:"monitored"`
	OwnedChapters     int    `json:"owned_chapters"`
	TotalChapters     int    `json:"total_chapters"`
	MissingMonitored  int    `json:"missing_monitored"`
}

type apiSeriesDetailOutput struct{ Body apiSeriesDetailBody }

type apiSeriesRefreshOutput struct{ Body *library.RefreshResult }

type apiSeriesDeleteInput struct {
	ID          string `path:"id" doc:"Series UUID"`
	DeleteFiles bool   `query:"delete_files" doc:"Set true to also delete library files on disk"`
}

type apiChapterItem struct {
	ID            string     `json:"id"`
	Volume        string     `json:"volume"`
	NumberNumeric float64    `json:"number_numeric"`
	NumberDisplay string     `json:"number_display"`
	Title         string     `json:"title"`
	Monitored     bool       `json:"monitored"`
	Owned         bool       `json:"owned"`
	ReleasedAt    *time.Time `json:"released_at,omitempty"`
}

type apiChaptersListOutput struct {
	Body struct {
		Chapters []apiChapterItem `json:"chapters"`
		Total    int              `json:"total"`
	}
}

type apiChapterMonitorOutput struct {
	Body struct {
		ID        string `json:"id"`
		Monitored bool   `json:"monitored"`
	}
}

func registerAPILibrarySeriesOps(api huma.API, libSvc LibraryService) {
	registerAPILibraryOps(api, libSvc)
	registerAPISeriesOps(api, libSvc)
	registerAPIChapterOps(api, libSvc)
}

func registerAPILibraryOps(api huma.API, libSvc LibraryService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-root-folders",
		Method:      http.MethodGet,
		Path:        "/api/v1/root-folders",
		Summary:     "List configured Root Folders",
		Tags:        []string{apiTagRootFoldersSeries},
	}, func(ctx context.Context, _ *struct{}) (*apiRootFoldersListOutput, error) {
		libs, err := libSvc.ListLibraries(ctx)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		out := &apiRootFoldersListOutput{}
		out.Body.RootFolders = make([]apiRootFolderItem, 0, len(libs))
		for _, l := range libs {
			out.Body.RootFolders = append(out.Body.RootFolders, apiRootFolderItem{
				ID:          l.Entity.ID.String(),
				Name:        l.Entity.Name,
				RootPath:    l.Entity.RootPath,
				SeriesCount: l.SeriesCount,
			})
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-root-folder",
		Method:        http.MethodPost,
		Path:          "/api/v1/root-folders",
		Summary:       "Create a Root Folder",
		Tags:          []string{apiTagRootFoldersSeries},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *apiRootFolderCreateInput) (*apiRootFolderCreateOutput, error) {
		qpID, err := uuid.Parse(strings.TrimSpace(in.Body.DefaultQualityProfile))
		if err != nil {
			qps, qErr := libSvc.ListQualityProfiles(ctx)
			if qErr != nil || len(qps) == 0 {
				return nil, newAPIStatusError(ctx, http.StatusBadRequest, "default_quality_profile_id is required")
			}
			qpID = qps[0].ID
		}
		created, err := libSvc.CreateLibrary(ctx, library.CreateInput{
			Name:                  in.Body.Name,
			RootPath:              in.Body.RootPath,
			DefaultQualityProfile: qpID,
		})
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		return &apiRootFolderCreateOutput{Body: apiRootFolderItem{
			ID:       created.ID.String(),
			Name:     created.Name,
			RootPath: created.RootPath,
		}}, nil
	})
}

func registerAPISeriesOps(api huma.API, libSvc LibraryService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-series",
		Method:      http.MethodGet,
		Path:        "/api/v1/series",
		Summary:     "List tracked Series",
		Tags:        []string{apiTagRootFoldersSeries},
	}, func(ctx context.Context, in *apiSeriesListInput) (*apiSeriesListOutput, error) {
		filter := library.SeriesListFilter{
			Query:  strings.TrimSpace(in.Query),
			Status: strings.TrimSpace(in.Status),
			Sort:   strings.TrimSpace(in.Sort),
		}
		if rawLib := strings.TrimSpace(in.RootFolderID); rawLib != "" {
			if id, err := uuid.Parse(rawLib); err == nil {
				filter.LibraryID = &id
			}
		}
		items, err := libSvc.ListSeries(ctx, filter)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		if items == nil {
			items = []library.SeriesListItem{}
		}
		out := &apiSeriesListOutput{}
		out.Body.Series = items
		out.Body.Total = len(items)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-series",
		Method:      http.MethodGet,
		Path:        "/api/v1/series/{id}",
		Summary:     "Get Series metadata and chapter counts",
		Tags:        []string{apiTagRootFoldersSeries},
	}, func(ctx context.Context, in *apiIDPathInput) (*apiSeriesDetailOutput, error) {
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, newAPIStatusError(ctx, http.StatusNotFound, errInvalidSeriesID)
		}
		d, err := libSvc.GetSeriesDetail(ctx, id)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		return &apiSeriesDetailOutput{Body: apiSeriesDetailBody{
			ID:                d.Series.ID.String(),
			TitleCanonical:    d.Series.TitleCanonical,
			TitleRomaji:       d.Series.TitleRomaji,
			MediaType:         string(d.Series.MediaType),
			PublicationStatus: string(d.Series.PublicationStatus),
			Monitored:         d.Series.Monitored,
			OwnedChapters:     d.OwnedChapters,
			TotalChapters:     d.TotalChapters,
			MissingMonitored:  d.MissingMonitored,
		}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "refresh-series",
		Method:      http.MethodPost,
		Path:        "/api/v1/series/{id}/refresh",
		Summary:     "Refresh Series metadata from AniList/MangaDex/MangaUpdates",
		Tags:        []string{apiTagRootFoldersSeries},
	}, func(ctx context.Context, in *apiIDPathInput) (*apiSeriesRefreshOutput, error) {
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, newAPIStatusError(ctx, http.StatusNotFound, errInvalidSeriesID)
		}
		res, err := libSvc.RefreshSeries(ctx, id)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		return &apiSeriesRefreshOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-series",
		Method:        http.MethodDelete,
		Path:          "/api/v1/series/{id}",
		Summary:       "Remove Series (pass ?delete_files=true to also delete files on disk)",
		Tags:          []string{apiTagRootFoldersSeries},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *apiSeriesDeleteInput) (*struct{}, error) {
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, newAPIStatusError(ctx, http.StatusNotFound, errInvalidSeriesID)
		}
		if err := libSvc.DeleteSeries(ctx, id, in.DeleteFiles); err != nil {
			return nil, toHumaError(ctx, err)
		}
		return nil, nil
	})
}

func registerAPIChapterOps(api huma.API, libSvc LibraryService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-series-chapters",
		Method:      http.MethodGet,
		Path:        "/api/v1/series/{id}/chapters",
		Summary:     "List canonical Chapters for a Series",
		Tags:        []string{apiTagRootFoldersSeries},
	}, func(ctx context.Context, in *apiIDPathInput) (*apiChaptersListOutput, error) {
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, newAPIStatusError(ctx, http.StatusNotFound, errInvalidSeriesID)
		}
		d, err := libSvc.GetSeriesDetail(ctx, id)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		out := &apiChaptersListOutput{}
		out.Body.Chapters = make([]apiChapterItem, 0, d.TotalChapters)
		for _, g := range d.VolumeGroups {
			volDisplay := ""
			if g.Volume != nil {
				volDisplay = g.Volume.VolumeDisplay
			}
			for _, ch := range g.Chapters {
				out.Body.Chapters = append(out.Body.Chapters, apiChapterItem{
					ID:            ch.ID.String(),
					Volume:        volDisplay,
					NumberNumeric: ch.NumberNumeric,
					NumberDisplay: ch.NumberDisplay,
					Title:         ch.Title,
					Monitored:     ch.Monitored,
					Owned:         ch.MediaFileID != nil,
					ReleasedAt:    ch.ReleasedAt,
				})
			}
		}
		out.Body.Total = len(out.Body.Chapters)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "toggle-chapter-monitor",
		Method:      http.MethodPost,
		Path:        "/api/v1/chapters/{id}/monitor",
		Summary:     "Toggle monitored flag on a Chapter",
		Tags:        []string{apiTagRootFoldersSeries},
	}, func(ctx context.Context, in *apiIDPathInput) (*apiChapterMonitorOutput, error) {
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, newAPIStatusError(ctx, http.StatusNotFound, "invalid chapter id")
		}
		next, err := libSvc.ToggleChapterMonitored(ctx, id)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		out := &apiChapterMonitorOutput{}
		out.Body.ID = id.String()
		out.Body.Monitored = next
		return out, nil
	})
}

// --- Search, Queue, History & Wanted endpoints ---

type apiSeriesSearchInput struct {
	ID        string `path:"id" doc:"Series UUID"`
	ChapterID string `query:"chapter_id" doc:"Optional Chapter UUID"`
	VolumeID  string `query:"volume_id" doc:"Optional Volume UUID"`
}

type apiSeriesSearchOutput struct{ Body *acquisition.SearchResponse }

type apiSeriesGrabInput struct {
	ID   string `path:"id" doc:"Series UUID"`
	Body struct {
		ChapterID      string `json:"chapter_id,omitempty"`
		VolumeID       string `json:"volume_id,omitempty"`
		IndexerID      string `json:"indexer_id,omitempty"`
		ReleaseTitle   string `json:"release_title" required:"true"`
		IndexerName    string `json:"indexer_name,omitempty"`
		Protocol       string `json:"protocol" required:"true"`
		DownloadURL    string `json:"download_url" required:"true"`
		QualityTier    string `json:"quality_tier,omitempty"`
		LanguageCode   string `json:"language_code,omitempty"`
		ScanlatorGroup string `json:"scanlator_group,omitempty"`
	}
}

type apiStatusQueuedOutput struct {
	Body struct {
		Status string `json:"status"`
	}
}

type apiQueueItem struct {
	ID            string  `json:"id"`
	SeriesID      string  `json:"series_id"`
	SeriesTitle   string  `json:"series_title"`
	ClientName    string  `json:"client_name"`
	ReleaseTitle  string  `json:"release_title"`
	Protocol      string  `json:"protocol"`
	State         string  `json:"state"`
	ProgressPct   float64 `json:"progress_pct"`
	PagesDone     int     `json:"pages_done"`
	PagesTotal    int     `json:"pages_total"`
	StatusMessage string  `json:"status_message"`
}

type apiQueueListOutput struct {
	Body struct {
		Queue []apiQueueItem `json:"queue"`
		Total int            `json:"total"`
	}
}

type apiQueueDeleteInput struct {
	ID        string `path:"id" doc:"TrackedDownload UUID"`
	Blocklist bool   `query:"blocklist" doc:"Set true to also add release to blocklist"`
	Reason    string `query:"reason" doc:"Optional blocklist reason"`
}

type apiHistoryListInput struct {
	Event string `query:"event" doc:"Filter by event type (grabbed, imported, upgraded, failed, deleted)"`
	Limit int    `query:"limit" default:"50" minimum:"1" maximum:"200" doc:"Max history events to return"`
}

type apiHistoryItem struct {
	ID           string    `json:"id"`
	SeriesID     string    `json:"series_id"`
	SeriesTitle  string    `json:"series_title"`
	EventType    string    `json:"event_type"`
	ReleaseTitle string    `json:"release_title"`
	QualityTier  string    `json:"quality_tier"`
	LanguageCode string    `json:"language_code"`
	OccurredAt   time.Time `json:"occurred_at"`
}

type apiHistoryListOutput struct {
	Body struct {
		History []apiHistoryItem `json:"history"`
		Total   int              `json:"total"`
	}
}

type apiWantedListInput struct {
	Page   int    `query:"page" default:"1" minimum:"1" doc:"1-based page number"`
	Filter string `query:"filter" default:"monitored" doc:"monitored or all"`
	Sort   string `query:"sort" default:"released" doc:"Sort column (released, series, chapter, quality)"`
	Dir    string `query:"dir" default:"desc" doc:"Sort direction (asc or desc)"`
}

type apiWantedListOutput struct {
	Body struct {
		Items []library.WantedChapterItem `json:"items"`
		Total int                         `json:"total"`
		Page  int                         `json:"page"`
	}
}

func registerAPIAcquisitionOps(api huma.API, libSvc LibraryService, acq AcquisitionService) {
	huma.Register(api, huma.Operation{
		OperationID: "search-series-releases",
		Method:      http.MethodGet,
		Path:        "/api/v1/series/{id}/search",
		Summary:     "Run Interactive Search for a Series, Volume, or Chapter",
		Tags:        []string{apiTagAcquisition},
	}, func(ctx context.Context, in *apiSeriesSearchInput) (*apiSeriesSearchOutput, error) {
		if acq == nil {
			return nil, newAPIStatusError(ctx, http.StatusServiceUnavailable, "acquisition service unavailable")
		}
		seriesID, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, newAPIStatusError(ctx, http.StatusNotFound, errInvalidSeriesID)
		}
		resp, err := acq.InteractiveSearch(ctx, acquisition.SearchRequest{
			SeriesID:  seriesID,
			ChapterID: parseOptionalUUID(in.ChapterID),
			VolumeID:  parseOptionalUUID(in.VolumeID),
		})
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		return &apiSeriesSearchOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "grab-series-release",
		Method:        http.MethodPost,
		Path:          "/api/v1/series/{id}/grab",
		Summary:       "Grab a candidate release and dispatch to a Download Client",
		Tags:          []string{apiTagAcquisition},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *apiSeriesGrabInput) (*apiStatusQueuedOutput, error) {
		if acq == nil {
			return nil, newAPIStatusError(ctx, http.StatusServiceUnavailable, "acquisition service unavailable")
		}
		seriesID, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, newAPIStatusError(ctx, http.StatusNotFound, errInvalidSeriesID)
		}
		if err := acq.GrabRelease(ctx, acquisition.GrabInput{
			SeriesID:       seriesID,
			ChapterID:      parseOptionalUUID(in.Body.ChapterID),
			VolumeID:       parseOptionalUUID(in.Body.VolumeID),
			IndexerID:      parseOptionalUUID(in.Body.IndexerID),
			ReleaseTitle:   in.Body.ReleaseTitle,
			IndexerName:    in.Body.IndexerName,
			Protocol:       domain.Protocol(strings.TrimSpace(in.Body.Protocol)),
			DownloadURL:    in.Body.DownloadURL,
			QualityTier:    in.Body.QualityTier,
			LanguageCode:   in.Body.LanguageCode,
			ScanlatorGroup: in.Body.ScanlatorGroup,
		}); err != nil {
			return nil, toHumaError(ctx, err)
		}
		out := &apiStatusQueuedOutput{}
		out.Body.Status = "queued"
		return out, nil
	})

	registerAPIQueueOps(api, acq)
	registerAPIHistoryAndWantedOps(api, libSvc, acq)
}

func registerAPIQueueOps(api huma.API, acq AcquisitionService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-queue",
		Method:      http.MethodGet,
		Path:        "/api/v1/queue",
		Summary:     "List active and pending downloads",
		Tags:        []string{apiTagAcquisition},
	}, func(ctx context.Context, _ *struct{}) (*apiQueueListOutput, error) {
		out := &apiQueueListOutput{}
		out.Body.Queue = []apiQueueItem{}
		if acq == nil {
			return out, nil
		}
		items, err := acq.ListQueue(ctx)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		for _, it := range items {
			out.Body.Queue = append(out.Body.Queue, apiQueueItem{
				ID:            it.Entity.ID.String(),
				SeriesID:      it.Entity.SeriesID.String(),
				SeriesTitle:   it.SeriesName,
				ClientName:    it.ClientName,
				ReleaseTitle:  it.Entity.ReleaseTitle,
				Protocol:      string(it.Entity.Protocol),
				State:         string(it.Entity.State),
				ProgressPct:   it.Entity.ProgressPct,
				PagesDone:     it.Entity.PagesDone,
				PagesTotal:    it.Entity.PagesTotal,
				StatusMessage: it.Entity.StatusMessage,
			})
		}
		out.Body.Total = len(out.Body.Queue)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-queue-item",
		Method:        http.MethodDelete,
		Path:          "/api/v1/queue/{id}",
		Summary:       "Cancel download (pass ?blocklist=true to also blocklist)",
		Tags:          []string{apiTagAcquisition},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *apiQueueDeleteInput) (*struct{}, error) {
		if acq == nil {
			return nil, newAPIStatusError(ctx, http.StatusServiceUnavailable, "acquisition service unavailable")
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, newAPIStatusError(ctx, http.StatusNotFound, "invalid download id")
		}
		if in.Blocklist {
			if err := acq.RemoveAndBlocklist(ctx, id, in.Reason); err != nil {
				return nil, toHumaError(ctx, err)
			}
			return nil, nil
		}
		if err := acq.CancelDownload(ctx, id); err != nil {
			return nil, toHumaError(ctx, err)
		}
		return nil, nil
	})
}

func registerAPIHistoryAndWantedOps(api huma.API, libSvc LibraryService, acq AcquisitionService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-history",
		Method:      http.MethodGet,
		Path:        "/api/v1/history",
		Summary:     "List recent download and import history events",
		Tags:        []string{apiTagAcquisition},
	}, func(ctx context.Context, in *apiHistoryListInput) (*apiHistoryListOutput, error) {
		out := &apiHistoryListOutput{}
		out.Body.History = []apiHistoryItem{}
		if acq == nil {
			return out, nil
		}
		limit := in.Limit
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		items, err := acq.ListHistory(ctx, strings.TrimSpace(in.Event), limit)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		for _, it := range items {
			out.Body.History = append(out.Body.History, apiHistoryItem{
				ID:           it.Entity.ID.String(),
				SeriesID:     it.Entity.SeriesID.String(),
				SeriesTitle:  it.SeriesName,
				EventType:    string(it.Entity.EventType),
				ReleaseTitle: it.Entity.ReleaseTitle,
				QualityTier:  it.Entity.QualityTier,
				LanguageCode: it.Entity.LanguageCode,
				OccurredAt:   it.Entity.OccurredAt,
			})
		}
		out.Body.Total = len(out.Body.History)
		return out, nil
	})

	registerAPIWantedOp(api, libSvc, "list-wanted-missing", "/api/v1/wanted/missing", "List monitored missing chapters", wantedTabMissing)
	registerAPIWantedOp(api, libSvc, "list-wanted-cutoff", "/api/v1/wanted/cutoff", "List cutoff-unmet upgradeable chapters", wantedTabCutoff)
}

func registerAPIWantedOp(api huma.API, libSvc LibraryService, opID, path, summary, tab string) {
	huma.Register(api, huma.Operation{
		OperationID: opID,
		Method:      http.MethodGet,
		Path:        path,
		Summary:     summary,
		Tags:        []string{apiTagAcquisition},
	}, func(ctx context.Context, in *apiWantedListInput) (*apiWantedListOutput, error) {
		page := max(in.Page, 1)
		includeUnmon := strings.EqualFold(strings.TrimSpace(in.Filter), wantedFilterAll)
		sortCol := sanitizeWantedSortCol(in.Sort)
		sortDir := sortDirDesc
		if strings.EqualFold(strings.TrimSpace(in.Dir), sortDirAsc) {
			sortDir = sortDirAsc
		}

		var (
			items []library.WantedChapterItem
			total int
			err   error
		)
		if tab == wantedTabCutoff {
			items, total, err = libSvc.ListWantedCutoffUnmet(ctx, page, wantedPageSize, includeUnmon, nil, sortCol, sortDir)
		} else {
			items, total, err = libSvc.ListWantedMissing(ctx, page, wantedPageSize, includeUnmon, nil, sortCol, sortDir)
		}
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		if items == nil {
			items = []library.WantedChapterItem{}
		}
		out := &apiWantedListOutput{}
		out.Body.Items = items
		out.Body.Total = total
		out.Body.Page = page
		return out, nil
	})
}

func sanitizeWantedSortCol(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case colKeySeries, colKeyChapter, colKeyQuality:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return colKeyReleased
	}
}

// --- Tasks endpoints ---

type apiScheduledTaskItem struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	IntervalMinutes int        `json:"interval_minutes"`
	LastExecutionAt *time.Time `json:"last_execution_at,omitempty"`
	LastDurationMS  int64      `json:"last_duration_ms"`
	NextExecutionAt *time.Time `json:"next_execution_at,omitempty"`
}

type apiCommandItem struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Lane      string     `json:"lane"`
	Status    string     `json:"status"`
	Message   string     `json:"message,omitempty"`
	QueuedAt  time.Time  `json:"queued_at"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

type apiTasksListOutput struct {
	Body struct {
		Scheduled []apiScheduledTaskItem `json:"scheduled"`
		Recent    []apiCommandItem       `json:"recent"`
	}
}

type apiTaskRunInput struct {
	Body struct {
		Task string `json:"task" required:"true" doc:"Scheduled task name (e.g. RssSync, RefreshSeries, BackupDatabase)"`
	}
}

type apiTaskRunOutput struct {
	Body struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Created bool   `json:"created"`
		Status  string `json:"status"`
	}
}

func registerAPITaskOps(api huma.API, tasks TaskQueueService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-tasks",
		Method:      http.MethodGet,
		Path:        "/api/v1/tasks",
		Summary:     "List scheduled tasks and recent command executions",
		Tags:        []string{apiTagTasks},
	}, func(ctx context.Context, _ *struct{}) (*apiTasksListOutput, error) {
		out := &apiTasksListOutput{}
		out.Body.Scheduled = []apiScheduledTaskItem{}
		out.Body.Recent = []apiCommandItem{}
		if tasks == nil {
			return out, nil
		}
		sched, err := tasks.ListScheduledTasks(ctx)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		cmds, err := tasks.ListRecentCommands(ctx, 30)
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		for _, t := range sched {
			out.Body.Scheduled = append(out.Body.Scheduled, apiScheduledTaskItem{
				ID:              t.ID.String(),
				Name:            t.Name,
				IntervalMinutes: t.IntervalMinutes,
				LastExecutionAt: t.LastExecutionAt,
				LastDurationMS:  t.LastDurationMs,
				NextExecutionAt: t.NextExecutionAt,
			})
		}
		for _, c := range cmds {
			out.Body.Recent = append(out.Body.Recent, apiCommandItem{
				ID:        c.ID.String(),
				Name:      string(c.Name),
				Lane:      string(c.Lane),
				Status:    string(c.Status),
				Message:   c.Message,
				QueuedAt:  c.CreatedAt,
				StartedAt: c.StartedAt,
				EndedAt:   c.EndedAt,
			})
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "run-task",
		Method:        http.MethodPost,
		Path:          "/api/v1/tasks/run",
		Summary:       "Trigger a named scheduled task immediately",
		Tags:          []string{apiTagTasks},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *apiTaskRunInput) (*apiTaskRunOutput, error) {
		if tasks == nil {
			return nil, newAPIStatusError(ctx, http.StatusServiceUnavailable, "task queue unavailable")
		}
		cmd, created, err := tasks.RunTaskNow(ctx, strings.TrimSpace(in.Body.Task))
		if err != nil {
			return nil, toHumaError(ctx, err)
		}
		out := &apiTaskRunOutput{}
		out.Body.ID = cmd.ID.String()
		out.Body.Name = string(cmd.Name)
		out.Body.Created = created
		out.Body.Status = string(cmd.Status)
		return out, nil
	})
}
