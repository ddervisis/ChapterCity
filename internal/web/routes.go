package web

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	slogecho "github.com/samber/slog-echo"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/static"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	readHeaderTimeout  = 10 * time.Second
	readTimeout        = 30 * time.Second
	writeTimeout       = 60 * time.Second
	idleTimeout        = 120 * time.Second
	readyzTimeout      = 3 * time.Second
	jsonKeyStatus      = "status"
	jsonKeyError       = "error"
	jsonKeyName        = "name"
	jsonKeyTotal       = "total"
	jsonKeySeriesID    = "series_id"
	errInvalidSeriesID = "invalid series id"
)

// Server wraps the Echo HTTP server and its lifecycle hooks.
type Server struct {
	cfg      *config.Config
	echo     *echo.Echo
	httpSrv  *http.Server
	logger   *slog.Logger
	bgCancel context.CancelFunc
}

// ServerDeps bundles all dependencies injected into the Echo HTTP server.
type ServerDeps struct {
	Config      *config.Config
	Logger      *slog.Logger
	LogLevelVar *slog.LevelVar
	Auth        AuthService
	Health      HealthChecker
	Library     LibraryService
	Covers      CoverReader
	PublicHTTP  *http.Client
	Tasks       TaskQueueService
	Acquisition AcquisitionService
	Notify      NotifyService
	SysOps      SystemOpsService
}

// NewServer builds and wires Echo routes, middleware, static assets, Web UI, /api/v1, and /opds.
func NewServer(deps ServerDeps) *Server {
	cfg := deps.Config
	logger := deps.Logger
	authSvc := deps.Auth
	health := deps.Health
	libSvc := deps.Library
	covers := deps.Covers
	tasks := deps.Tasks
	acq := deps.Acquisition
	notifySvc := deps.Notify
	sysSvc := deps.SysOps
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true
	// Use direct peer IP so spoofed X-Forwarded-For / X-Real-IP headers cannot bypass per-IP rate limiting.
	e.IPExtractor = echo.ExtractIPDirect()
	e.HTTPErrorHandler = newHTTPErrorHandler(logger)

	e.Use(middleware.Recover())
	e.Use(middleware.RequestID())
	e.Use(securityHeadersMiddleware())
	e.Use(slogecho.NewWithConfig(logger, slogecho.Config{
		DefaultLevel:     slog.LevelInfo,
		ClientErrorLevel: slog.LevelWarn,
		ServerErrorLevel: slog.LevelError,
		WithRequestID:    true,
		WithClientIP:     true,
		Filters:          []slogecho.Filter{filterNoisyAccessLogs},
	}))

	// Liveness & readiness probes (unauthenticated for container healthchecks).
	e.GET("/healthz", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{jsonKeyStatus: "ok"})
	})
	e.GET("/readyz", func(c echo.Context) error {
		ctx, cancel := context.WithTimeout(c.Request().Context(), readyzTimeout)
		defer cancel()

		if err := health.CheckReadiness(ctx); err != nil {
			return c.JSON(http.StatusServiceUnavailable, map[string]string{
				jsonKeyStatus: "unhealthy",
				jsonKeyError:  err.Error(),
			})
		}

		return c.JSON(http.StatusOK, map[string]string{jsonKeyStatus: "ready"})
	})

	// Embedded static assets (/static/*) with no-cache so browser picks up updated site.css/icons.svg immediately on upgrades.
	staticHandler := http.StripPrefix("/static/", http.FileServer(http.FS(static.FS)))
	e.GET("/static/*", func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-cache")
		staticHandler.ServeHTTP(c.Response(), c.Request())
		return nil
	})

	// Public Web UI routes (CSRF-protected; theme + auth forms).
	publicWeb := e.Group("", csrfMiddleware(cfg))
	publicWeb.POST("/preferences/theme", handleSetTheme(cfg))
	publicWeb.POST("/preferences/advanced", handleSetShowAdvanced(cfg))
	publicWeb.POST("/preferences/table", handleTablePrefsPost(cfg))
	publicWeb.GET("/login", handleLoginGet(authSvc))
	publicWeb.POST("/login", handleLoginPost(cfg, authSvc))
	publicWeb.POST("/logout", handleLogoutPost(cfg, authSvc))
	publicWeb.GET("/setup", handleSetupGet(authSvc))
	publicWeb.POST("/setup", handleSetupPost(cfg, authSvc))

	// Versioned JSON API (/api/v1/*) via Huma v2 — strict header-only X-Api-Key auth + auto-generated OpenAPI 3.0.3.
	api := registerAPIV1(e, authSvc, libSvc, tasks, acq, sysSvc)

	// Protected Web UI routes (Servarr .app-shell console).
	ui := e.Group("", csrfMiddleware(cfg), webAuthMiddleware(authSvc), func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if sysSvc != nil {
				c.Set(sysOpsContextKey, sysSvc)
			}
			return next(c)
		}
	})
	scraperTests := newScraperTestTracker()
	searchRuns := newInteractiveSearchTracker()

	ui.GET("/ui/toast/clear", func(c echo.Context) error {
		return c.HTML(http.StatusOK, "")
	})
	ui.GET("/media/covers/:key", handleCoverServe(covers))
	ui.GET("/api/v1/docs", handleAPIDocsPage(authSvc, libSvc, api))
	registerShellRoutes(ui, cfg, deps.LogLevelVar, authSvc, libSvc, deps.PublicHTTP, tasks, acq, notifySvc, sysSvc, scraperTests, searchRuns)

	// OpenAPI 3.0.3 JSON spec accepts either header-only X-Api-Key or an authenticated Web UI session.
	e.GET("/api/v1/openapi.json", handleOpenAPISpec(api), openAPIAuthMiddleware(authSvc))

	// OPDS v1.2 feed (/opds/*) — accepts X-Api-Key header or HTTP Basic auth.
	opds := e.Group("/opds", opdsAuthMiddleware(authSvc))
	opdsBase := strings.TrimRight(strings.TrimSpace(cfg.Server.BaseURL), "/")
	opds.GET("", handleOPDSRoot(opdsBase))
	opds.GET("/", handleOPDSRoot(opdsBase))
	opds.GET("/search.xml", handleOPDSSearchDescription(opdsBase))
	opds.GET("/libraries", handleOPDSLibraries(libSvc, opdsBase))
	opds.GET("/libraries/:id", handleOPDSSeriesList(libSvc, "title", opdsBase))
	opds.GET("/series", handleOPDSSeriesList(libSvc, "title", opdsBase))
	opds.GET("/recent", handleOPDSSeriesList(libSvc, "added", opdsBase))
	opds.GET("/series/:id", handleOPDSSeriesAcquisitions(libSvc, opdsBase))
	opds.GET("/covers/:key", handleCoverServe(covers))
	opds.GET("/download/:id", handleOPDSDownload(libSvc))

	httpSrv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           e,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}

	return &Server{
		cfg:     cfg,
		echo:    e,
		httpSrv: httpSrv,
		logger:  logger,
		bgCancel: func() {
			scraperTests.stopAll()
			searchRuns.stopAll()
		},
	}
}

// Handler returns the underlying http.Handler (primarily for httptest integration tests).
func (s *Server) Handler() http.Handler {
	return s.echo
}

// Start begins serving HTTP traffic until ShutdownWithContext is called.
func (s *Server) Start() error {
	s.logger.Info("starting chapter city http server", slog.String("addr", s.cfg.Server.Addr))
	err := s.httpSrv.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

// Shutdown implements do.ShutdownerWithContextAndError for graceful HTTP draining.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.bgCancel != nil {
		s.bgCancel()
	}
	return s.httpSrv.Shutdown(ctx)
}

func registerShellRoutes(g *echo.Group, cfg *config.Config, logLevelVar *slog.LevelVar, authSvc AuthService, libSvc LibraryService, publicHTTP *http.Client, tasks TaskQueueService, acq AcquisitionService, notifySvc NotifyService, sysSvc SystemOpsService, scraperTests *scraperTestTracker, searchRuns *interactiveSearchTracker) {
	g.POST("/preferences/posters", handlePosterPrefsPost(cfg, libSvc))
	g.POST("/preferences/calendar", handleCalendarPrefsPost(cfg))
	g.GET("/partials/nav-badges", handleNavBadgesGet(authSvc, libSvc, sysSvc))
	registerConsoleRoutes(g, authSvc, libSvc, publicHTTP, tasks, acq, searchRuns)
	registerSettingsRoutes(g, cfg, logLevelVar, authSvc, libSvc, acq, notifySvc, scraperTests)
	registerSystemRoutes(g, authSvc, libSvc, tasks, sysSvc)
}

func registerConsoleRoutes(g *echo.Group, authSvc AuthService, libSvc LibraryService, publicHTTP *http.Client, tasks TaskQueueService, acq AcquisitionService, searchRuns *interactiveSearchTracker) {
	searchCache := newInteractiveSearchCache()
	coverProxy := newCoverPreviewCache(publicHTTP)
	addHits := newAddSearchHitCache()
	g.GET("/", handleSeriesIndex(authSvc, libSvc))
	g.GET("/add", handleAddSeriesGet(authSvc, libSvc, coverProxy, addHits))
	g.GET("/add/modal", handleAddSeriesModalGet(libSvc, addHits))
	g.GET("/add/cover/:token", handleAddCoverProxy(coverProxy))
	g.POST("/add", handleAddSeriesPost(libSvc, tasks, addHits))
	g.GET("/add/import", handleImportExistingGet(authSvc, libSvc))
	g.GET("/add/import/scan", handleImportScanGet(libSvc))
	g.GET("/add/import/search", handleImportExistingSearch(libSvc))
	g.POST("/add/import/select-match", handleImportSelectMatch())
	g.POST("/add/import/selection", handleImportSelection())
	g.POST("/add/import/apply-defaults", handleImportApplyDefaults(libSvc))
	g.POST("/add/import/batch", handleImportBatchPost(libSvc, tasks))
	g.POST("/add/import", handleImportExistingPost(libSvc))
	g.GET("/series/:id", handleSeriesDetail(authSvc, libSvc))
	g.GET("/series/:id/chapters-page", handleSeriesChaptersPage(libSvc))
	g.GET("/series/:id/chapters-poll", handleSeriesChaptersPoll(libSvc))
	g.GET("/series/:id/files-dialog", handleSeriesManageFilesDialog(libSvc))
	g.GET("/series/:id/history-dialog", handleSeriesHistoryDialog(libSvc, acq))
	g.GET("/series/:id/search", handleSeriesInteractiveSearch(acq, searchCache, searchRuns))
	g.GET("/series/:id/search/poll/:searchID", handleSeriesInteractiveSearchPoll(searchRuns))
	g.GET("/series/:id/search/filter/:searchID", handleSeriesInteractiveSearchFilter(searchCache))
	g.POST("/series/:id/search/compare/:searchID", handleSeriesInteractiveSearchCompare(acq, searchCache))
	g.GET("/series/:id/search/preview/:searchID/:token", handleSeriesInteractiveSearchPreview(searchCache))
	g.POST("/series/:id/search/auto", handleSeriesAutoSearch(libSvc, tasks))
	g.POST("/series/:id/grab", handleSeriesGrab(libSvc, acq))
	g.POST("/series/:id/monitor", handleSeriesToggleMonitor(libSvc))
	g.POST("/series/:id/monitoring", handleSeriesBulkMonitor(libSvc))
	g.POST("/series/:id/refresh", handleSeriesRefresh(libSvc))
	g.POST("/series/:id/files/manage", handleSeriesManageFiles(libSvc))
	g.POST("/series/:id/files/bulk", handleSeriesFilesBulkUpdate(libSvc))
	g.POST("/series/:id/display-title", handleSeriesSetDisplayTitle(libSvc))
	g.POST("/series/:id/edit", handleSeriesEdit(libSvc))
	g.POST("/series/:id/delete", handleSeriesDelete(libSvc))
	g.POST("/volumes/:id/monitor", handleVolumeToggleMonitor(libSvc))
	g.POST("/chapters/:id/monitor", handleChapterToggleMonitor(libSvc))

	g.GET("/wanted/missing", handleWantedGet(authSvc, libSvc, "missing"))
	g.GET("/wanted/cutoff", handleWantedGet(authSvc, libSvc, "cutoff"))
	g.POST("/wanted/selection", handleWantedSelection(libSvc))
	g.POST("/wanted/unmonitor", handleWantedUnmonitorPost(libSvc))
	g.POST("/wanted/search", handleWantedSearchPost(libSvc, tasks))

	g.GET("/activity/queue", handleActivityQueueGet(authSvc, libSvc, acq))
	g.GET("/activity/queue/:id/remove-dialog", handleActivityQueueRemoveDialogGet(acq))
	g.GET("/activity/queue/:id/manual-import-dialog", handleActivityQueueManualImportDialogGet(libSvc, acq))
	g.POST("/activity/queue/selection", handleActivityQueueSelection(acq))
	g.POST("/activity/queue/bulk-delete", handleActivityQueueBulkDelete(libSvc, acq))
	g.POST("/activity/queue/:id/cancel", handleActivityQueueCancel(libSvc, acq))
	g.POST("/activity/queue/:id/blocklist", handleActivityQueueBlocklist(libSvc, acq))
	g.POST("/activity/queue/:id/manual-import", handleActivityQueueManualImport(acq))
	g.GET("/activity/history", handleActivityHistoryGet(authSvc, libSvc, acq))
	g.GET("/activity/history/:id", handleActivityHistoryDetailsGet(acq))
	g.POST("/activity/history/:id/failed", handleActivityHistoryMarkFailedPost(libSvc, acq))
	g.GET("/activity/blocklist", handleActivityBlocklistGet(authSvc, libSvc, acq))
	g.GET("/activity/blocklist/:id", handleActivityBlocklistDetailsGet(acq))
	g.POST("/activity/blocklist/selection", handleActivityBlocklistSelection())
	g.POST("/activity/blocklist/remove-bulk", handleActivityBlocklistBulkDelete(acq))
	g.POST("/activity/blocklist/clear", handleActivityBlocklistClear(acq))
	g.POST("/activity/blocklist/:id/delete", handleActivityBlocklistDelete(acq))

	g.GET("/calendar", handleCalendarGet(authSvc, libSvc))
	g.GET("/calendar.ics", handleCalendarICalGet(libSvc))
	g.GET("/calendar/ical-url", handleCalendarICalURLGet())
	g.POST("/calendar/search-missing", handleCalendarSearchMissingPost(libSvc, tasks))
}

func registerSettingsRoutes(g *echo.Group, cfg *config.Config, logLevelVar *slog.LevelVar, authSvc AuthService, libSvc LibraryService, acq AcquisitionService, notifySvc NotifyService, scraperTests *scraperTestTracker) {
	g.GET("/settings", handleSettingsIndexGet(authSvc, libSvc))
	g.GET("/settings/fs-browse", handleFSBrowserGet())
	g.GET("/settings/fs-browse/apply", handleFSBrowserApply())
	g.POST("/settings/root-folders", handleLibrariesCreate(libSvc))
	g.POST("/settings/root-folders/:id", handleLibrariesUpdate(libSvc))
	g.POST("/settings/root-folders/:id/delete", handleLibrariesDelete(libSvc))

	g.GET("/settings/profiles", handleProfilesGet(authSvc, libSvc))
	g.POST("/settings/profiles/quality", handleQualityProfileCreate(libSvc))
	g.POST("/settings/profiles/quality/:id", handleQualityProfileUpdate(libSvc))
	g.POST("/settings/profiles/quality/:id/move", handleQualityProfileMove(libSvc))
	g.POST("/settings/profiles/quality/:id/delete", handleQualityProfileDelete(libSvc))
	g.POST("/settings/profiles/release", handleReleaseProfileCreate(libSvc))
	g.POST("/settings/profiles/release/:id", handleReleaseProfileUpdate(libSvc))
	g.POST("/settings/profiles/release/:id/delete", handleReleaseProfileDelete(libSvc))

	g.GET("/settings/media", handleMediaManagementGet(authSvc, libSvc))
	g.POST("/settings/media", handleMediaManagementPost(libSvc))
	g.POST("/settings/media/dirty", handleMediaManagementDirtyCheck(libSvc))
	g.GET("/settings/media/preview", handleMediaNamingPreview())

	g.GET("/settings/indexers", handleIndexersGet(authSvc, libSvc, acq))
	g.POST("/settings/indexers/global", handleIndexersGlobalPost(acq))
	g.POST("/settings/indexers/dirty", handleIndexersDirtyCheck(acq))
	g.POST("/settings/indexers/flaresolverr/test", handleIndexersTestFlareSolverr(acq))
	g.POST("/settings/indexers/browser/test", handleIndexersTestBrowserCDP(acq))
	g.POST("/settings/indexers/sync", handleIndexersSyncPost(acq))
	g.GET("/settings/indexers/manifest/sources", handleIndexersManifestBrowse(acq))
	g.POST("/settings/indexers/manifest/selection", handleIndexersManifestSave(acq))
	g.POST("/settings/indexers/reload", handleIndexersReloadDefinitions(acq))
	g.POST("/settings/indexers", handleIndexersCreate(acq))
	g.POST("/settings/indexers/:id", handleIndexersUpdate(acq))
	g.POST("/settings/indexers/:id/toggle", handleIndexersToggle(acq))
	g.POST("/settings/indexers/:id/delete", handleIndexersDelete(acq))
	g.POST("/settings/indexers/:id/test", handleIndexersTest(acq))
	g.POST("/settings/indexers/definitions", handleYAMLDefinitionSave(acq))
	g.POST("/settings/indexers/definitions/:id/toggle", handleYAMLDefinitionToggle(acq))
	g.POST("/settings/indexers/definitions/:id/delete", handleYAMLDefinitionDelete(acq))
	g.GET("/settings/indexers/definitions/:id/test/reset", handleYAMLDefinitionTestReset())
	g.POST("/settings/indexers/definitions/:id/test", handleYAMLDefinitionTest(acq, scraperTests))
	g.GET("/settings/indexers/definitions/:id/test/:runID", handleYAMLDefinitionTestPoll(scraperTests))

	g.GET("/settings/downloaders", handleDownloadClientsGet(authSvc, libSvc, acq))
	g.POST("/settings/downloaders", handleDownloadClientsCreate(acq))
	g.POST("/settings/downloaders/test", handleDownloadClientsTestDraft(acq))
	g.POST("/settings/downloaders/:id", handleDownloadClientsUpdate(acq))
	g.POST("/settings/downloaders/:id/delete", handleDownloadClientsDelete(acq))
	g.POST("/settings/downloaders/:id/test", handleDownloadClientsTest(acq))

	g.GET("/settings/general", handleGeneralSettingsGet(cfg, authSvc, libSvc))
	g.POST("/settings/general", handleGeneralSettingsPost(cfg, logLevelVar, authSvc, libSvc))
	g.POST("/settings/general/dirty", handleGeneralSettingsDirtyCheck(authSvc, libSvc))
	g.POST("/settings/general/nsfw", handleGeneralNSFWPost(libSvc))
	g.POST("/settings/general/api-key/reveal", handleGeneralAPIKeyReveal(authSvc))
	g.POST("/settings/general/api-key/regenerate", handleGeneralAPIKeyRegenerate(authSvc))

	g.GET("/settings/connections", handleConnectionsGet(authSvc, libSvc, notifySvc))
	g.POST("/settings/connections", handleConnectionsCreate(notifySvc))
	g.POST("/settings/connections/:id/edit", handleConnectionsUpdate(notifySvc))
	g.POST("/settings/connections/:id/delete", handleConnectionsDelete(notifySvc))
	g.POST("/settings/connections/:id/test", handleConnectionsTest(notifySvc))
}

func registerSystemRoutes(g *echo.Group, authSvc AuthService, libSvc LibraryService, tasks TaskQueueService, sysSvc SystemOpsService) {
	g.GET("/system/status", handleSystemStatusGet(authSvc, libSvc, sysSvc))
	g.GET("/system/tasks", handleSystemTasksGet(authSvc, libSvc, tasks))
	g.POST("/system/tasks/run", handleSystemTaskRunNow(tasks))
	g.GET("/system/backup", handleSystemBackupGet(authSvc, libSvc, sysSvc))
	g.POST("/system/backup/now", handleSystemBackupNow(sysSvc))
	g.GET("/system/backup/:name/download", handleSystemBackupDownload(sysSvc))
	g.POST("/system/backup/:name/restore", handleSystemBackupRestore(sysSvc))
	g.POST("/system/backup/:name/delete", handleSystemBackupDelete(sysSvc))
	g.GET("/system/logs", handleSystemLogsGet(authSvc, libSvc, sysSvc))
	g.GET("/system/logs/download", handleSystemLogsDownload(sysSvc))
}

func buildPageMeta(c echo.Context, authSvc AuthService, libSvc LibraryService, title, activeNav, activeSub string) view.PageMeta {
	reqHost := c.Request().Host
	xff := c.Request().Header.Get("X-Forwarded-For")
	exposed := authSvc.IsLikelyPublicExposure(reqHost, xff)
	healthIssues := 0
	if sysSvc, ok := c.Get(sysOpsContextKey).(SystemOpsService); ok && sysSvc != nil {
		healthIssues = sysSvc.CountHealthIssues(c.Request().Context(), authSvc, reqHost, xff)
	} else if exposed {
		healthIssues = 1
	}

	wantedCount := 0
	queueCount := 0
	if libSvc != nil {
		if n, err := libSvc.CountMissingMonitored(c.Request().Context()); err == nil {
			wantedCount = n
		}
		if n, err := libSvc.CountActiveDownloads(c.Request().Context()); err == nil {
			queueCount = n
		}
	}

	notice, flashErr := popFlash(c)

	return view.PageMeta{
		Title:                 title,
		Description:           "Chapter City — self-hosted manga, manhwa, and manhua automation manager.",
		ActiveNav:             activeNav,
		ActiveSubNav:          activeSub,
		ThemeChoice:           ReadThemeChoice(c.Request()),
		ShowAdvanced:          ReadShowAdvanced(c.Request()),
		CurrentPath:           c.Request().URL.RequestURI(),
		Username:              currentUsername(c),
		AuthMethod:            authSvc.Method(),
		PublicExposureWarning: exposed,
		FlashNotice:           notice,
		FlashError:            flashErr,
		Badges: view.NavBadges{
			WantedCount:  wantedCount,
			QueueCount:   queueCount,
			HealthIssues: healthIssues,
		},
	}
}

func filterNoisyAccessLogs(c echo.Context) bool {
	// Always log 4xx/5xx responses and non-GET requests regardless of route.
	if c.Response().Status >= http.StatusBadRequest || c.Request().Method != http.MethodGet {
		return true
	}
	p := c.Request().URL.Path
	if isAlwaysQuietPollPath(p) {
		return false
	}
	if !IsHTMXPartial(c.Request()) {
		return true
	}
	return !isQuietHTMXPollPath(p)
}

func isAlwaysQuietPollPath(p string) bool {
	switch p {
	case "/healthz", "/readyz", "/system/logs", "/partials/nav-badges":
		return true
	default:
		return strings.HasSuffix(p, "/chapters-poll")
	}
}

func isQuietHTMXPollPath(p string) bool {
	switch p {
	case "/activity/queue", "/activity/history", "/wanted/missing", "/wanted/cutoff", "/system/tasks", "/system/status":
		return true
	default:
		return strings.Contains(p, "/search/poll/") ||
			(strings.HasPrefix(p, "/settings/indexers/definitions/") && strings.Contains(p, "/test/"))
	}
}

var _ fs.FS = static.FS
