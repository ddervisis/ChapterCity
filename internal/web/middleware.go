package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/auth"
	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/importer"
	"github.com/ddervisis/ChapterCity/internal/indexer/scanlator"
	"github.com/ddervisis/ChapterCity/internal/jobs"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/notify"
	"github.com/ddervisis/ChapterCity/internal/sysops"
)

const (
	sessionCookieName = "chaptercity_session"
	sessionContextKey = "chaptercity.auth.username"
	sysOpsContextKey  = "chaptercity.sysops"
	redactedValue     = "[REDACTED]"
)

// AuthService defines the authentication operations required by HTTP middleware and handlers.
type AuthService interface {
	Method() domain.AuthMethod
	HasAdminUser(ctx context.Context) (bool, error)
	AdminUsername(ctx context.Context) string
	BootstrapSnapshot() auth.BootstrapSnapshot
	ValidateBootstrapSettings(addr, baseURL, logLevel string, authMethod domain.AuthMethod) error
	SetupAdmin(ctx context.Context, username, password string) error
	UpdateAdminCredentials(ctx context.Context, username, password string) error
	UpdateBootstrapSettings(addr, baseURL, logLevel string, authMethod domain.AuthMethod) (restartRequired bool, err error)
	AuthenticateUser(ctx context.Context, clientIP, username, password, userAgent string) (string, error)
	ValidateSession(ctx context.Context, rawToken string) (string, error)
	DeleteSession(ctx context.Context, rawToken string) error
	VerifyAPIKey(candidate string) bool
	APIKey() string
	RegenerateAPIKey() (string, error)
	VerifyOPDSBasic(ctx context.Context, clientIP, username, password string) bool
	IsLikelyPublicExposure(reqHost, xForwardedFor string) bool
}

// HealthChecker verifies application dependencies for /readyz probes.
type HealthChecker interface {
	CheckReadiness(ctx context.Context) error
}

// LibraryService defines the library, profile, and series operations consumed by HTTP handlers.
type LibraryService interface {
	GetNSFWEnabled(ctx context.Context) (bool, error)
	SetNSFWEnabled(ctx context.Context, enabled bool) error
	GetMediaManagementSettings(ctx context.Context) (library.MediaManagementSettings, error)
	UpdateMediaManagementSettings(ctx context.Context, in library.MediaManagementSettings) error
	GetBackupSettings(ctx context.Context) (intervalDays, retentionCount int, err error)
	UpdateBackupSettings(ctx context.Context, intervalDays, retentionCount int) error
	ListQualityProfiles(ctx context.Context) ([]*ent.QualityProfile, error)
	CreateQualityProfile(ctx context.Context, in library.QualityProfileInput) (*ent.QualityProfile, error)
	UpdateQualityProfile(ctx context.Context, id uuid.UUID, in library.QualityProfileInput) (*ent.QualityProfile, error)
	MoveQualityTier(ctx context.Context, id uuid.UUID, tier domain.QualityTier, delta int) (*ent.QualityProfile, error)
	DeleteQualityProfile(ctx context.Context, id uuid.UUID) error
	ListReleaseProfiles(ctx context.Context) ([]*ent.ReleaseProfile, error)
	CreateReleaseProfile(ctx context.Context, in library.ReleaseProfileInput) (*ent.ReleaseProfile, error)
	UpdateReleaseProfile(ctx context.Context, id uuid.UUID, in library.ReleaseProfileInput) (*ent.ReleaseProfile, error)
	DeleteReleaseProfile(ctx context.Context, id uuid.UUID) error
	ListLibraries(ctx context.Context) ([]library.Summary, error)
	CreateLibrary(ctx context.Context, in library.CreateInput) (*ent.Library, error)
	UpdateLibrary(ctx context.Context, id uuid.UUID, in library.CreateInput) (*ent.Library, error)
	DeleteLibrary(ctx context.Context, id uuid.UUID) error
	SearchExternal(ctx context.Context, query string, includeNSFW bool) ([]library.ExternalSearchHit, error)
	AddSeries(ctx context.Context, in library.AddSeriesInput) (*ent.Series, error)
	ListSeries(ctx context.Context, filter library.SeriesListFilter) ([]library.SeriesListItem, error)
	GetSeriesDetail(ctx context.Context, id uuid.UUID) (*library.SeriesDetail, error)
	UpdateSeries(ctx context.Context, seriesID uuid.UUID, in library.UpdateSeriesInput) error
	ToggleSeriesMonitored(ctx context.Context, id uuid.UUID) (bool, error)
	ApplySeriesMonitoring(ctx context.Context, seriesID uuid.UUID, preset domain.BulkMonitorPreset) (int, error)
	ToggleVolumeMonitored(ctx context.Context, volumeID uuid.UUID) (bool, error)
	ToggleChapterMonitored(ctx context.Context, chapterID uuid.UUID) (bool, error)
	UnmonitorChapters(ctx context.Context, chapterIDs []uuid.UUID) (int, error)
	SetDisplayTitle(ctx context.Context, seriesID uuid.UUID, title string) error
	DeleteSeries(ctx context.Context, seriesID uuid.UUID, deleteFiles bool) error
	RescanSeriesDisk(ctx context.Context, seriesID uuid.UUID) (*library.ScanResult, error)
	MapSeriesFiles(ctx context.Context, seriesID uuid.UUID, mappings []library.FileMapping) (int, error)
	UpdateMediaFilesBulk(ctx context.Context, seriesID uuid.UUID, fileIDs []uuid.UUID, upd library.BulkFileUpdate) (int, error)
	DeleteMediaFiles(ctx context.Context, seriesID uuid.UUID, fileIDs []uuid.UUID) (int, error)
	RefreshSeries(ctx context.Context, seriesID uuid.UUID) (*library.RefreshResult, error)
	CountUnmappedFolders(ctx context.Context, libraryID uuid.UUID) (int, error)
	ScanUnmappedFolders(ctx context.Context, libraryID uuid.UUID) ([]library.UnmappedFolder, error)
	ImportExistingFolder(ctx context.Context, in library.ImportExistingInput) (*ent.Series, *library.ScanResult, error)
	CountMissingMonitored(ctx context.Context) (int, error)
	CountActiveDownloads(ctx context.Context) (int, error)
	ListWantedMissing(ctx context.Context, page, pageSize int, includeUnmonitoredSeries bool, libraryID *uuid.UUID, sortCol, sortDir string) ([]library.WantedChapterItem, int, error)
	ListWantedCutoffUnmet(ctx context.Context, page, pageSize int, includeUnmonitoredSeries bool, libraryID *uuid.UUID, sortCol, sortDir string) ([]library.WantedChapterItem, int, error)
	ListCalendarEntries(ctx context.Context, from, to time.Time) ([]library.CalendarEntry, error)
	GetMediaFileForOPDS(ctx context.Context, fileID uuid.UUID) (*library.OPDSFileInfo, error)
}

// NotifyService exposes Connection CRUD and connectivity testing to Settings -> Connections.
type NotifyService interface {
	ListConnections(ctx context.Context) ([]notify.ConnectionSummary, error)
	CreateConnection(ctx context.Context, in notify.ConnectionInput) (*notify.ConnectionSummary, error)
	UpdateConnection(ctx context.Context, id uuid.UUID, in notify.ConnectionInput) (*notify.ConnectionSummary, error)
	DeleteConnection(ctx context.Context, id uuid.UUID) error
	TestConnection(ctx context.Context, id uuid.UUID) error
}

// SystemOpsService exposes System health checks, SQLite online backups/restore, and live logs.
type SystemOpsService interface {
	InspectStatus(ctx context.Context, exposureChecker sysops.PublicExposureChecker, reqHost, xff string) *sysops.SystemStatus
	CountHealthIssues(ctx context.Context, exposureChecker sysops.PublicExposureChecker, reqHost, xff string) int
	CreateBackup(ctx context.Context, trigger string) (*sysops.BackupInfo, error)
	ListBackups() ([]sysops.BackupInfo, error)
	OpenBackup(name string) (*os.File, os.FileInfo, error)
	DeleteBackup(name string) error
	StageRestoreFromBackup(ctx context.Context, name string) error
	RecentLogs(level string, limit int) []sysops.LogEntry
	ReadLogFile() ([]byte, error)
}

// CoverReader opens locally cached WebP cover files for /media/covers/:key.
type CoverReader interface {
	Open(key string) (io.ReadCloser, error)
}

// TaskQueueService exposes the SQLite Command Queue and Scheduled Tasks to System -> Tasks and triggers.
type TaskQueueService interface {
	Enqueue(ctx context.Context, in jobs.EnqueueInput) (*ent.Command, bool, error)
	RunTaskNow(ctx context.Context, taskName string) (*ent.Command, bool, error)
	ListScheduledTasks(ctx context.Context) ([]*ent.ScheduledTask, error)
	ListRecentCommands(ctx context.Context, limit int) ([]*ent.Command, error)
	HasActiveCommands(ctx context.Context) bool
}

// AcquisitionService exposes Indexer CRUD, YAML scanlator definitions, Interactive Search, and Grab.
type AcquisitionService interface {
	GetGlobalSettings(ctx context.Context) (acquisition.GlobalSettings, error)
	UpdateGlobalSettings(ctx context.Context, in acquisition.GlobalSettings) error
	TestFlareSolverr(ctx context.Context, rawURL string) error
	TestBrowserCDP(ctx context.Context, rawURL string) error
	ReloadDefinitions() error
	ListDefinitions() []scanlator.LoadedDefinition
	SaveCustomDefinition(rawYAML []byte) (scanlator.Definition, error)
	DeleteCustomDefinition(id string) error
	SyncDefinitions(ctx context.Context) (*scanlator.SyncResult, error)
	GetManifestSelection() (scanlator.SelectionConfig, error)
	BrowseManifest(ctx context.Context) (acquisition.ManifestCatalog, error)
	SaveManifestSelectionAndSync(ctx context.Context, selectedIDs []string, autoEnable bool) (*scanlator.SyncResult, int, error)
	TestDefinition(ctx context.Context, defID, sampleQuery string) (scanlator.TestReport, error)
	TestDefinitionWithProgress(ctx context.Context, defID, sampleQuery string, onProgress func(step string, partial scanlator.TestReport)) (scanlator.TestReport, error)
	ListIndexers(ctx context.Context) ([]acquisition.IndexerSummary, error)
	CreateIndexer(ctx context.Context, in acquisition.IndexerInput) (*ent.Indexer, error)
	UpdateIndexer(ctx context.Context, id uuid.UUID, in acquisition.IndexerInput) (*ent.Indexer, error)
	DeleteIndexer(ctx context.Context, id uuid.UUID) error
	TestIndexer(ctx context.Context, id uuid.UUID) error
	InteractiveSearch(ctx context.Context, req acquisition.SearchRequest) (*acquisition.SearchResponse, error)
	InteractiveSearchWithProgress(ctx context.Context, req acquisition.SearchRequest, onProgress func(acquisition.SearchProgressSnapshot)) (*acquisition.SearchResponse, error)
	InspectDirectCandidate(ctx context.Context, indexerID uuid.UUID, downloadURL string) (*acquisition.CandidateInspectResult, error)
	GrabRelease(ctx context.Context, in acquisition.GrabInput) error
	ListDownloadClients(ctx context.Context) ([]acquisition.DownloadClientSummary, error)
	CreateDownloadClient(ctx context.Context, in acquisition.DownloadClientInput) (*ent.DownloadClient, error)
	UpdateDownloadClient(ctx context.Context, id uuid.UUID, in acquisition.DownloadClientInput) (*ent.DownloadClient, error)
	DeleteDownloadClient(ctx context.Context, id uuid.UUID) error
	TestDownloadClient(ctx context.Context, id uuid.UUID) error
	TestDownloadClientInput(ctx context.Context, existingID *uuid.UUID, in acquisition.DownloadClientInput) error
	ListQueue(ctx context.Context) ([]acquisition.QueueItem, error)
	GetQueueItem(ctx context.Context, id uuid.UUID) (*acquisition.QueueItem, error)
	CountActiveQueue(ctx context.Context) (int, error)
	CancelDownload(ctx context.Context, id uuid.UUID) error
	RemoveAndBlocklist(ctx context.Context, id uuid.UUID, reason string) error
	ManualImport(ctx context.Context, trackedID uuid.UUID, targetChapterID, targetVolumeID *uuid.UUID) (*importer.ImportResult, error)
	ListHistory(ctx context.Context, eventType string, limit int) ([]acquisition.HistoryItem, error)
	ListSeriesHistory(ctx context.Context, seriesID uuid.UUID, scope string, volumeID *uuid.UUID, limit int) ([]acquisition.HistoryItem, error)
	ListHistoryPage(ctx context.Context, eventType string, page, pageSize int, sortCol, sortDir string) ([]acquisition.HistoryItem, int, error)
	GetHistoryEvent(ctx context.Context, id uuid.UUID) (*acquisition.HistoryItem, error)
	MarkHistoryFailed(ctx context.Context, id uuid.UUID) error
	ListBlocklist(ctx context.Context) ([]acquisition.BlocklistRow, error)
	GetBlocklistItem(ctx context.Context, id uuid.UUID) (*acquisition.BlocklistRow, error)
	RemoveBlocklistItem(ctx context.Context, id uuid.UUID) error
	RemoveBlocklistItems(ctx context.Context, ids []uuid.UUID) (int, error)
	ClearBlocklist(ctx context.Context) (int, error)
}

// RedactAttr strips or masks secret keys and sensitive query parameters from slog output.
func RedactAttr(_ []string, a slog.Attr) slog.Attr {
	lowerKey := strings.ToLower(a.Key)
	switch lowerKey {
	case "x-api-key", "api_key", "apikey", "authorization", "cookie", "set-cookie",
		"password", "password_hash", "secret", "token", "master_key":
		return slog.String(a.Key, redactedValue)
	case "query", "raw_query", "url", "path":
		if a.Value.Kind() == slog.KindString {
			return slog.String(a.Key, scrubSensitiveQuery(a.Value.String()))
		}
	}

	return a
}

func scrubSensitiveQuery(raw string) string {
	if !strings.Contains(raw, "=") {
		return raw
	}

	prefix := ""
	queryPart := raw
	if idx := strings.IndexByte(raw, '?'); idx >= 0 {
		prefix = raw[:idx+1]
		queryPart = raw[idx+1:]
	}

	values, err := url.ParseQuery(queryPart)
	if err != nil {
		return raw
	}

	changed := false
	for k := range values {
		switch strings.ToLower(k) {
		case "apikey", "api_key", "key", "token", "password", "secret":
			values.Set(k, redactedValue)
			changed = true
		}
	}

	if !changed {
		return raw
	}

	return prefix + values.Encode()
}

func securityHeadersMiddleware() echo.MiddlewareFunc {
	const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; font-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'self'"

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			h := c.Response().Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Content-Security-Policy", csp)

			return next(c)
		}
	}
}

func csrfMiddleware(cfg *config.Config) echo.MiddlewareFunc {
	cop := http.NewCrossOriginProtection()
	if cfg.Server.BaseURL != "" {
		if parsed, err := url.Parse(cfg.Server.BaseURL); err == nil && parsed.Scheme != "" && parsed.Host != "" {
			_ = cop.AddTrustedOrigin(parsed.Scheme + "://" + parsed.Host)
		}
	}

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if err := cop.Check(c.Request()); err != nil {
				return echo.NewHTTPError(http.StatusForbidden, "cross-origin request blocked")
			}

			return next(c)
		}
	}
}

func webAuthMiddleware(authSvc AuthService) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if authSvc.Method() != domain.AuthForms {
				return next(c)
			}

			hasAdmin, err := authSvc.HasAdminUser(c.Request().Context())
			if err != nil {
				return err
			}
			if !hasAdmin {
				return redirectForAuth(c, "/setup")
			}

			cookie, err := c.Cookie(sessionCookieName)
			if err != nil || strings.TrimSpace(cookie.Value) == "" {
				return redirectForAuth(c, loginRedirectURL(c.Request().URL.RequestURI()))
			}

			username, err := authSvc.ValidateSession(c.Request().Context(), cookie.Value)
			if err != nil {
				return redirectForAuth(c, loginRedirectURL(c.Request().URL.RequestURI()))
			}

			c.Set(sessionContextKey, username)
			return next(c)
		}
	}
}

// openAPIAuthMiddleware allows /api/v1/openapi.json access with either a valid header-only X-Api-Key
// or an authenticated Web UI session (so the Download openapi.json link on /api/v1/docs works in browsers).
func openAPIAuthMiddleware(authSvc AuthService) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			q := c.QueryParams()
			if q.Has("apikey") || q.Has("api_key") {
				return echo.NewHTTPError(http.StatusUnauthorized, "API keys in query strings are rejected; pass X-Api-Key header instead")
			}
			if key := strings.TrimSpace(c.Request().Header.Get("X-Api-Key")); key != "" {
				if authSvc.VerifyAPIKey(key) {
					return next(c)
				}
				return echo.NewHTTPError(http.StatusUnauthorized, "missing or invalid X-Api-Key header")
			}
			if authSvc.Method() != domain.AuthForms {
				return next(c)
			}
			if cookie, err := c.Cookie(sessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
				if _, vErr := authSvc.ValidateSession(c.Request().Context(), cookie.Value); vErr == nil {
					return next(c)
				}
			}
			return echo.NewHTTPError(http.StatusUnauthorized, "missing or invalid X-Api-Key header")
		}
	}
}

// apiKeyMiddleware enforces header-only X-Api-Key authentication on /api/v1/*.
// Query-string API keys (?apikey= / ?api_key=) are explicitly rejected so credentials
// never leak into proxy logs, browser history, or Referer headers.
func apiKeyMiddleware(authSvc AuthService) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			q := c.QueryParams()
			if q.Has("apikey") || q.Has("api_key") {
				return echo.NewHTTPError(http.StatusUnauthorized, "API key must be provided via the X-Api-Key header, not query parameters")
			}

			key := strings.TrimSpace(c.Request().Header.Get("X-Api-Key"))
			if !authSvc.VerifyAPIKey(key) {
				return echo.NewHTTPError(http.StatusUnauthorized, "missing or invalid X-Api-Key header")
			}

			return next(c)
		}
	}
}

// opdsAuthMiddleware accepts X-Api-Key header or HTTP Basic auth on /opds/* when auth is enabled.
func opdsAuthMiddleware(authSvc AuthService) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if authSvc.Method() == domain.AuthNone {
				return next(c)
			}

			if key := strings.TrimSpace(c.Request().Header.Get("X-Api-Key")); key != "" {
				if authSvc.VerifyAPIKey(key) {
					return next(c)
				}
			}

			if user, pass, ok := c.Request().BasicAuth(); ok {
				if authSvc.VerifyOPDSBasic(c.Request().Context(), c.RealIP(), user, pass) {
					return next(c)
				}
			}

			c.Response().Header().Set("WWW-Authenticate", `Basic realm="Chapter City OPDS"`)
			return echo.NewHTTPError(http.StatusUnauthorized, "authentication required for OPDS feed")
		}
	}
}

func redirectForAuth(c echo.Context, location string) error {
	SetVaryHTMX(c)
	if IsHTMXPartial(c.Request()) {
		c.Response().Header().Set("HX-Redirect", location)
		return c.NoContent(http.StatusUnauthorized)
	}

	return c.Redirect(http.StatusSeeOther, location)
}

func loginRedirectURL(requestURI string) string {
	target := sanitizeReturnPath(requestURI)
	if target == "/" {
		return "/login"
	}

	return "/login?return_to=" + url.QueryEscape(target)
}

func currentUsername(c echo.Context) string {
	if v, ok := c.Get(sessionContextKey).(string); ok {
		return v
	}

	return ""
}
