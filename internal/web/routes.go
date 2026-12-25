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
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = 60 * time.Second
	idleTimeout       = 120 * time.Second
	readyzTimeout     = 3 * time.Second
	jsonKeyStatus     = "status"
	eyebrowSystem     = "System"
)

// Server wraps the Echo HTTP server and its lifecycle hooks.
type Server struct {
	cfg     *config.Config
	echo    *echo.Echo
	httpSrv *http.Server
	logger  *slog.Logger
}

// ServerDeps bundles all dependencies injected into the Echo HTTP server.
type ServerDeps struct {
	Config      *config.Config
	Logger      *slog.Logger
	Auth        AuthService
	Health      HealthChecker
	Library     LibraryService
	Covers      CoverReader
	Tasks       TaskQueueService
	Acquisition AcquisitionService
	Notify      NotifyService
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
				"error":       err.Error(),
			})
		}

		return c.JSON(http.StatusOK, map[string]string{jsonKeyStatus: "ready"})
	})

	// Embedded static assets (/static/*).
	staticHandler := http.StripPrefix("/static/", http.FileServer(http.FS(static.FS)))
	e.GET("/static/*", echo.WrapHandler(staticHandler))

	// Public Web UI routes (CSRF-protected; theme + auth forms).
	publicWeb := e.Group("", csrfMiddleware(cfg))
	publicWeb.POST("/preferences/theme", handleSetTheme(cfg))
	publicWeb.POST("/preferences/table", handleTablePrefsPost(cfg))
	publicWeb.GET("/login", handleLoginGet(authSvc))
	publicWeb.POST("/login", handleLoginPost(cfg, authSvc))
	publicWeb.POST("/logout", handleLogoutPost(cfg, authSvc))
	publicWeb.GET("/setup", handleSetupGet(authSvc))
	publicWeb.POST("/setup", handleSetupPost(cfg, authSvc))

	// Protected Web UI routes (Servarr .app-shell console).
	ui := e.Group("", csrfMiddleware(cfg), webAuthMiddleware(authSvc))
	ui.GET("/ui/toast/clear", func(c echo.Context) error {
		return c.HTML(http.StatusOK, "")
	})
	ui.GET("/media/covers/:key", handleCoverServe(covers))
	registerShellRoutes(ui, cfg, authSvc, libSvc, tasks, acq, notifySvc)

	// Versioned JSON API (/api/v1/*) — strict header-only X-Api-Key auth.
	apiV1 := e.Group("/api/v1", apiKeyMiddleware(authSvc))
	apiV1.GET("/system/status", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]any{
			"app":         "Chapter City",
			"auth_method": authSvc.Method(),
			jsonKeyStatus: "ok",
		})
	})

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
	return s.httpSrv.Shutdown(ctx)
}

func registerShellRoutes(g *echo.Group, cfg *config.Config, authSvc AuthService, libSvc LibraryService, tasks TaskQueueService, acq AcquisitionService, notifySvc NotifyService) {
	registerConsoleRoutes(g, authSvc, libSvc, tasks, acq)
	registerSettingsRoutes(g, cfg, authSvc, libSvc, acq, notifySvc)
	registerSystemRoutes(g, cfg, authSvc, libSvc, tasks)
}

func registerWorkspaceRoute(g *echo.Group, authSvc AuthService, libSvc LibraryService, path, title, activeNav, activeSub string, section view.WorkspaceSection) {
	g.GET(path, func(c echo.Context) error {
		SetVaryHTMX(c)
		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, pages.WorkspaceFragment(section))
		}

		meta := buildPageMeta(c, authSvc, libSvc, title, activeNav, activeSub)
		return Render(c, http.StatusOK, pages.WorkspacePage(meta, section))
	})
}

func registerConsoleRoutes(g *echo.Group, authSvc AuthService, libSvc LibraryService, tasks TaskQueueService, acq AcquisitionService) {
	g.GET("/", handleSeriesIndex(authSvc, libSvc))
	g.GET("/add", handleAddSeriesGet(authSvc, libSvc))
	g.POST("/add", handleAddSeriesPost(libSvc))
	g.GET("/add/import", handleImportExistingGet(authSvc, libSvc))
	g.GET("/add/import/search", handleImportExistingSearch(libSvc))
	g.POST("/add/import", handleImportExistingPost(libSvc))
	g.GET("/series/:id", handleSeriesDetail(authSvc, libSvc))
	g.GET("/series/:id/chapters-poll", handleSeriesChaptersPoll(libSvc))
	g.GET("/series/:id/search", handleSeriesInteractiveSearch(acq))
	g.POST("/series/:id/search/auto", handleSeriesAutoSearch(libSvc, tasks))
	g.POST("/series/:id/grab", handleSeriesGrab(libSvc, acq))
	g.POST("/series/:id/monitor", handleSeriesToggleMonitor(libSvc))
	g.POST("/series/:id/monitoring", handleSeriesBulkMonitor(libSvc))
	g.POST("/series/:id/refresh", handleSeriesRefresh(libSvc))
	g.POST("/series/:id/rescan", handleSeriesRescan(libSvc))
	g.POST("/series/:id/files/map", handleSeriesManageFiles(libSvc))
	g.POST("/series/:id/files/manage", handleSeriesManageFiles(libSvc))
	g.POST("/series/:id/files/bulk", handleSeriesFilesBulkUpdate(libSvc))
	g.POST("/series/:id/display-title", handleSeriesSetDisplayTitle(libSvc))
	g.POST("/series/:id/edit", handleSeriesEdit(libSvc))
	g.POST("/series/:id/delete", handleSeriesDelete(libSvc))
	g.POST("/volumes/:id/monitor", handleVolumeToggleMonitor(libSvc))
	g.POST("/chapters/:id/monitor", handleChapterToggleMonitor(libSvc))
	g.POST("/chapters/:id/delete-file", handleChapterDeleteFile(libSvc))

	g.GET("/wanted/missing", handleWantedGet(authSvc, libSvc, "missing"))
	g.GET("/wanted/cutoff", handleWantedGet(authSvc, libSvc, "cutoff"))
	g.POST("/wanted/search", handleWantedSearchPost(libSvc, tasks))

	g.GET("/activity/queue", handleActivityQueueGet(authSvc, libSvc, acq))
	g.POST("/activity/queue/:id/cancel", handleActivityQueueCancel(acq))
	g.POST("/activity/queue/:id/blocklist", handleActivityQueueBlocklist(acq))
	g.POST("/activity/queue/:id/manual-import", handleActivityQueueManualImport(acq))
	g.GET("/activity/history", handleActivityHistoryGet(authSvc, libSvc, acq))
	g.GET("/activity/blocklist", handleActivityBlocklistGet(authSvc, libSvc, acq))
	g.POST("/activity/blocklist/:id/delete", handleActivityBlocklistDelete(acq))

	g.GET("/calendar", handleCalendarGet(authSvc, libSvc))
}

func registerSettingsRoutes(g *echo.Group, cfg *config.Config, authSvc AuthService, libSvc LibraryService, acq AcquisitionService, notifySvc NotifyService) {
	g.GET("/settings/libraries", handleLibrariesGet(authSvc, libSvc))
	g.POST("/settings/libraries", handleLibrariesCreate(libSvc))
	g.POST("/settings/libraries/:id", handleLibrariesUpdate(libSvc))
	g.POST("/settings/libraries/:id/delete", handleLibrariesDelete(libSvc))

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
	g.GET("/settings/media/preview", handleMediaNamingPreview())

	g.GET("/settings/indexers", handleIndexersGet(authSvc, libSvc, acq))
	g.POST("/settings/indexers/global", handleIndexersGlobalPost(acq))
	g.POST("/settings/indexers/flaresolverr/test", handleIndexersTestFlareSolverr(acq))
	g.POST("/settings/indexers/sync", handleIndexersSyncPost(acq))
	g.POST("/settings/indexers/reload", handleIndexersReloadDefinitions(acq))
	g.POST("/settings/indexers", handleIndexersCreate(acq))
	g.POST("/settings/indexers/:id", handleIndexersUpdate(acq))
	g.POST("/settings/indexers/:id/delete", handleIndexersDelete(acq))
	g.POST("/settings/indexers/:id/test", handleIndexersTest(acq))
	g.POST("/settings/indexers/definitions", handleYAMLDefinitionSave(acq))
	g.POST("/settings/indexers/definitions/:id/delete", handleYAMLDefinitionDelete(acq))
	g.POST("/settings/indexers/definitions/:id/test", handleYAMLDefinitionTest(acq))

	g.GET("/settings/downloaders", handleDownloadClientsGet(authSvc, libSvc, acq))
	g.POST("/settings/downloaders", handleDownloadClientsCreate(acq))
	g.POST("/settings/downloaders/:id", handleDownloadClientsUpdate(acq))
	g.POST("/settings/downloaders/:id/delete", handleDownloadClientsDelete(acq))
	g.POST("/settings/downloaders/:id/test", handleDownloadClientsTest(acq))

	g.GET("/settings/general", handleGeneralSettingsGet(cfg, authSvc, libSvc))
	g.POST("/settings/general/nsfw", handleGeneralNSFWPost(libSvc))

	g.GET("/settings/connections", handleConnectionsGet(authSvc, libSvc, notifySvc))
	g.POST("/settings/connections", handleConnectionsCreate(notifySvc))
	g.POST("/settings/connections/:id/edit", handleConnectionsUpdate(notifySvc))
	g.POST("/settings/connections/:id/delete", handleConnectionsDelete(notifySvc))
	g.POST("/settings/connections/:id/test", handleConnectionsTest(notifySvc))
}

func registerSystemRoutes(g *echo.Group, cfg *config.Config, authSvc AuthService, libSvc LibraryService, tasks TaskQueueService) {
	g.GET("/system/status", func(c echo.Context) error {
		SetVaryHTMX(c)
		authStatus := "ok"
		if authSvc.IsLikelyPublicExposure(c.Request().Host, c.Request().Header.Get("X-Forwarded-For")) {
			authStatus = "warn"
		}
		section := view.WorkspaceSection{
			Eyebrow:     eyebrowSystem,
			Heading:     "Status & Health",
			Summary:     "Runtime diagnostics for pure-Go SQLite WAL storage, AES-256-GCM encryption, and authentication posture.",
			StatusLabel: "Healthy",
			Checks: []view.StatusCheck{
				{Label: "SQLite Engine", Value: "modernc.org/sqlite (WAL)", Status: "ok"},
				{Label: "Credential Cipher", Value: "AES-256-GCM (master.key)", Status: "ok"},
				{Label: "Authentication", Value: string(cfg.Auth.Method), Status: authStatus},
			},
		}
		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, pages.WorkspaceFragment(section))
		}
		meta := buildPageMeta(c, authSvc, libSvc, "System — Status", "system", jsonKeyStatus)
		return Render(c, http.StatusOK, pages.WorkspacePage(meta, section))
	})

	g.GET("/system/tasks", handleSystemTasksGet(authSvc, libSvc, tasks))
	g.POST("/system/tasks/run", handleSystemTaskRunNow(tasks))
	registerWorkspaceRoute(g, authSvc, libSvc, "/system/backup", "System — Backup", "system", "backup", view.WorkspaceSection{
		Eyebrow:   eyebrowSystem,
		Heading:   "Backups",
		Summary:   "Zero-lock SQLite VACUUM INTO snapshots and restore controls.",
		Milestone: "M6",
	})
	registerWorkspaceRoute(g, authSvc, libSvc, "/system/logs", "System — Logs", "system", "logs", view.WorkspaceSection{
		Eyebrow:   eyebrowSystem,
		Heading:   "Logs",
		Summary:   "Structured secret-redacted application log viewer.",
		Milestone: "M6",
	})
}

func buildPageMeta(c echo.Context, authSvc AuthService, libSvc LibraryService, title, activeNav, activeSub string) view.PageMeta {
	exposed := authSvc.IsLikelyPublicExposure(c.Request().Host, c.Request().Header.Get("X-Forwarded-For"))
	healthIssues := 0
	if exposed {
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

var _ fs.FS = static.FS
