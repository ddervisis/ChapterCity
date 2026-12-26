package sysops

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/appsetting"
	entdl "github.com/ddervisis/ChapterCity/internal/ent/downloadclient"
	entindexer "github.com/ddervisis/ChapterCity/internal/ent/indexer"
	"github.com/ddervisis/ChapterCity/internal/netutil"
	"github.com/ddervisis/ChapterCity/internal/version"
)

const (
	reachabilityProbeTimeout = 2 * time.Second
	reachabilityCacheTTL     = 30 * time.Second
	healthSeverityWarn       = "warn"
	healthSeverityError      = "error"
)

// HealthIssue represents one actionable diagnostic finding on System -> Status.
type HealthIssue struct {
	Severity string `json:"severity"` // "error" | "warn"
	Source   string `json:"source"`
	Message  string `json:"message"`
}

// DiskSpaceInfo reports filesystem capacity for one Library root or Config directory.
type DiskSpaceInfo struct {
	Label      string `json:"label"`
	Path       string `json:"path"`
	FreeBytes  uint64 `json:"free_bytes"`
	TotalBytes uint64 `json:"total_bytes"`
	UsedPct    int    `json:"used_pct"`
	Missing    bool   `json:"missing"`
}

// SystemStatus bundles runtime, SQLite, disk space, and live health checks.
type SystemStatus struct {
	AppVersion      string          `json:"app_version"`
	GoVersion       string          `json:"go_version"`
	OSArch          string          `json:"os_arch"`
	StartTime       time.Time       `json:"start_time"`
	Uptime          string          `json:"uptime"`
	ConfigDir       string          `json:"config_dir"`
	DBPath          string          `json:"db_path"`
	DBSizeBytes     int64           `json:"db_size_bytes"`
	WALSizeBytes    int64           `json:"wal_size_bytes"`
	AuthMethod      string          `json:"auth_method"`
	HardlinksActive bool            `json:"hardlinks_active"`
	PendingRestore  bool            `json:"pending_restore"`
	DiskSpaces      []DiskSpaceInfo `json:"disk_spaces"`
	HealthIssues    []HealthIssue   `json:"health_issues"`
}

// PublicExposureChecker checks whether auth.method is unsafe for the incoming request host/headers.
type PublicExposureChecker interface {
	IsLikelyPublicExposure(reqHost, xForwardedFor string) bool
}

type authMethodProvider interface {
	Method() domain.AuthMethod
}

// Service coordinates System Status, Health Checks, Backups, and Structured Logs.
type Service struct {
	cfg        *config.Config
	store      *db.Store
	backups    *BackupManager
	logs       *LogStore
	httpClient *http.Client
	startedAt  time.Time

	probeMu     sync.RWMutex
	probeAt     time.Time
	probeIssues []HealthIssue
}

// NewService constructs the unified System operations service.
func NewService(cfg *config.Config, store *db.Store, logs *LogStore) *Service {
	return &Service{
		cfg:        cfg,
		store:      store,
		backups:    NewBackupManager(store, cfg.ConfigDir),
		logs:       logs,
		httpClient: netutil.NewLocalIntegrationHTTPClient(reachabilityProbeTimeout),
		startedAt:  time.Now().UTC(),
	}
}

// CreateBackup triggers an online VACUUM INTO backup ZIP.
func (s *Service) CreateBackup(ctx context.Context, trigger string) (*BackupInfo, error) {
	return s.backups.CreateBackup(ctx, trigger)
}

// ListBackups lists saved backup ZIPs newest first.
func (s *Service) ListBackups() ([]BackupInfo, error) {
	return s.backups.ListBackups()
}

// OpenBackup opens a validated backup ZIP for streaming download.
func (s *Service) OpenBackup(name string) (*os.File, os.FileInfo, error) {
	return s.backups.OpenBackup(name)
}

// DeleteBackup deletes a saved backup ZIP.
func (s *Service) DeleteBackup(name string) error {
	return s.backups.DeleteBackup(name)
}

// StageRestoreFromBackup verifies and stages a backup ZIP for atomic replacement on restart.
func (s *Service) StageRestoreFromBackup(ctx context.Context, name string) error {
	return s.backups.StageRestoreFromBackup(ctx, name)
}

// RecentLogs returns recent structured log entries filtered by optional level.
func (s *Service) RecentLogs(level string, limit int) []LogEntry {
	if s.logs == nil {
		return nil
	}
	return s.logs.RecentEntries(level, limit)
}

// ReadLogFile returns the raw structured log file bytes for download.
func (s *Service) ReadLogFile() ([]byte, error) {
	if s.logs == nil {
		return nil, os.ErrNotExist
	}
	return s.logs.ReadLogFile()
}

// CountHealthIssues computes the current health issue count for the sidebar badge without blocking on network probes.
func (s *Service) CountHealthIssues(ctx context.Context, exposureChecker PublicExposureChecker, reqHost, xff string) int {
	st := s.inspectLocalStatus(ctx, exposureChecker, reqHost, xff)
	s.probeMu.RLock()
	cached := len(s.probeIssues)
	s.probeMu.RUnlock()
	return len(st.HealthIssues) + cached
}

// InspectStatus evaluates runtime metrics, DB/WAL sizes, Library disk spaces, hardlink device alignment,
// indexer errors, and cached reachability probes for Download Clients & FlareSolverr.
func (s *Service) InspectStatus(ctx context.Context, exposureChecker PublicExposureChecker, reqHost, xff string) *SystemStatus {
	st := s.inspectLocalStatus(ctx, exposureChecker, reqHost, xff)
	st.HealthIssues = append(st.HealthIssues, s.probeExternalServices(ctx)...)
	return st
}

func (s *Service) inspectLocalStatus(ctx context.Context, exposureChecker PublicExposureChecker, reqHost, xff string) *SystemStatus {
	authMethod := string(s.cfg.Auth.Method)
	if amp, ok := exposureChecker.(authMethodProvider); ok {
		authMethod = string(amp.Method())
	}

	st := &SystemStatus{
		AppVersion: version.Version,
		GoVersion:  runtime.Version(),
		OSArch:     runtime.GOOS + "/" + runtime.GOARCH,
		StartTime:  s.startedAt,
		Uptime:     time.Since(s.startedAt).Round(time.Second).String(),
		ConfigDir:  s.cfg.ConfigDir,
		DBPath:     s.store.Path(),
		AuthMethod: authMethod,
	}

	if fi, err := os.Stat(st.DBPath); err == nil {
		st.DBSizeBytes = fi.Size()
	}
	if fi, err := os.Stat(st.DBPath + "-wal"); err == nil {
		st.WALSizeBytes = fi.Size()
	}
	if _, err := os.Stat(filepath.Join(s.cfg.ConfigDir, stagedRestoreFilename)); err == nil {
		st.PendingRestore = true
	}

	if err := s.store.HealthCheck(ctx); err != nil {
		st.HealthIssues = append(st.HealthIssues, HealthIssue{
			Severity: healthSeverityError,
			Source:   "Database",
			Message:  err.Error(),
		})
	}

	if exposureChecker != nil && exposureChecker.IsLikelyPublicExposure(reqHost, xff) {
		st.HealthIssues = append(st.HealthIssues, HealthIssue{
			Severity: healthSeverityWarn,
			Source:   "Authentication",
			Message:  fmt.Sprintf("Auth method is %q on an apparently public host (%s). Enable forms auth or verify reverse-proxy authentication.", st.AuthMethod, reqHost),
		})
	}

	if row, err := s.store.ReadClient().AppSetting.Query().Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).Only(ctx); err == nil {
		st.HardlinksActive = row.UseHardlinks
	} else {
		st.HardlinksActive = true
	}
	st.DiskSpaces = append(st.DiskSpaces, statDiskSpace("Config", s.cfg.ConfigDir))

	libs := s.inspectLibraries(ctx, st)
	if st.HardlinksActive && len(libs) > 0 {
		s.inspectHardlinkDevices(ctx, st, libs)
	}
	s.inspectIndexers(ctx, st)

	return st
}

func (s *Service) inspectLibraries(ctx context.Context, st *SystemStatus) []*ent.Library {
	libs, err := s.store.ReadClient().Library.Query().All(ctx)
	if err != nil {
		return nil
	}
	for _, lib := range libs {
		ds := statDiskSpace(lib.Name, lib.RootPath)
		st.DiskSpaces = append(st.DiskSpaces, ds)
		if ds.Missing {
			st.HealthIssues = append(st.HealthIssues, HealthIssue{
				Severity: healthSeverityError,
				Source:   "Root Folder: " + lib.Name,
				Message:  fmt.Sprintf("Root folder %q is missing or unreadable.", lib.RootPath),
			})
		} else if ds.FreeBytes < (1 << 30) {
			st.HealthIssues = append(st.HealthIssues, HealthIssue{
				Severity: healthSeverityWarn,
				Source:   "Disk Space: " + lib.Name,
				Message:  fmt.Sprintf("Less than 1 GiB free on %q.", lib.RootPath),
			})
		}
	}
	return libs
}

func (s *Service) inspectHardlinkDevices(ctx context.Context, st *SystemStatus, libs []*ent.Library) {
	dlDirs := s.discoverDownloadDirs(ctx)
	if len(dlDirs) == 0 {
		return
	}
	for _, dlDir := range dlDirs {
		dlDev, ok := fileDeviceID(dlDir)
		if !ok {
			continue
		}
		for _, lib := range libs {
			libDev, lOK := fileDeviceID(lib.RootPath)
			if !lOK || libDev == dlDev {
				continue
			}
			st.HealthIssues = append(st.HealthIssues, HealthIssue{
				Severity: healthSeverityWarn,
				Source:   "Hardlinks: " + lib.Name,
				Message:  fmt.Sprintf("Root folder %q is on a different mount than %q; torrent imports will fall back to copy. Mount a single shared /data volume for zero-copy hardlinks.", lib.RootPath, dlDir),
			})
		}
	}
}

func (s *Service) discoverDownloadDirs(ctx context.Context) []string {
	var dirs []string
	seen := make(map[string]struct{})
	addIfExists := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			seen[p] = struct{}{}
			dirs = append(dirs, p)
		}
	}

	if clients, err := s.store.ReadClient().DownloadClient.Query().
		Where(entdl.EnabledEQ(true)).
		All(ctx); err == nil {
		for _, cl := range clients {
			if cl.Kind == entdl.KindBuiltinCbz {
				continue
			}
			addIfExists(cl.RemotePathMappingTo)
		}
	}
	if len(dirs) == 0 {
		addIfExists("/data/downloads")
	}
	return dirs
}

func (s *Service) inspectIndexers(ctx context.Context, st *SystemStatus) {
	rows, err := s.store.ReadClient().Indexer.Query().
		Where(entindexer.EnabledEQ(true)).
		All(ctx)
	if err != nil {
		return
	}
	for _, idx := range rows {
		if msg := strings.TrimSpace(idx.LastError); msg != "" {
			st.HealthIssues = append(st.HealthIssues, HealthIssue{
				Severity: healthSeverityWarn,
				Source:   "Indexer: " + idx.Name,
				Message:  msg,
			})
		}
	}
}

func (s *Service) probeExternalServices(ctx context.Context) []HealthIssue {
	s.probeMu.RLock()
	if !s.probeAt.IsZero() && time.Since(s.probeAt) < reachabilityCacheTTL {
		out := append([]HealthIssue(nil), s.probeIssues...)
		s.probeMu.RUnlock()
		return out
	}
	s.probeMu.RUnlock()

	var issues []HealthIssue
	probeCtx, cancel := context.WithTimeout(ctx, reachabilityProbeTimeout)
	defer cancel()

	// Check enabled external download clients (qBittorrent / SABnzbd).
	if clients, err := s.store.ReadClient().DownloadClient.Query().
		Where(entdl.EnabledEQ(true)).
		All(probeCtx); err == nil {
		for _, cl := range clients {
			if cl.Kind == entdl.KindBuiltinCbz || strings.TrimSpace(cl.Host) == "" {
				continue
			}
			endpoint := buildClientProbeURL(cl)
			if err := s.probeHTTPReachable(probeCtx, endpoint); err != nil {
				issues = append(issues, HealthIssue{
					Severity: healthSeverityWarn,
					Source:   "Download Client: " + cl.Name,
					Message:  fmt.Sprintf("Unreachable at %s (%v).", endpoint, err),
				})
			}
		}
	}

	if issue := s.probeFlareSolverrIssue(probeCtx); issue != nil {
		issues = append(issues, *issue)
	}

	s.probeMu.Lock()
	s.probeIssues = append([]HealthIssue(nil), issues...)
	s.probeAt = time.Now()
	s.probeMu.Unlock()

	return issues
}

func (s *Service) probeFlareSolverrIssue(ctx context.Context) *HealthIssue {
	flareNeeded, err := s.store.ReadClient().Indexer.Query().
		Where(entindexer.EnabledEQ(true), entindexer.UseFlaresolverrEQ(true)).
		Exist(ctx)
	if err != nil || !flareNeeded {
		return nil
	}
	row, err := s.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		return nil
	}
	flareURL := strings.TrimSpace(row.FlaresolverrURL)
	if flareURL == "" {
		return nil
	}
	if err := s.probeHTTPReachable(ctx, flareURL); err != nil {
		return &HealthIssue{
			Severity: healthSeverityWarn,
			Source:   "FlareSolverr",
			Message:  fmt.Sprintf("Unreachable at %s (%v).", flareURL, err),
		}
	}
	return nil
}

func buildClientProbeURL(cl *ent.DownloadClient) string {
	scheme := "http"
	if cl.UseSsl {
		scheme = "https"
	}
	host := strings.TrimSpace(cl.Host)
	if cl.Port > 0 {
		return fmt.Sprintf("%s://%s:%d/", scheme, host, cl.Port)
	}
	return fmt.Sprintf("%s://%s/", scheme, host)
}

func (s *Service) probeHTTPReachable(ctx context.Context, rawURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

func fileDeviceID(p string) (uint64, bool) {
	info, err := os.Stat(p)
	if err != nil {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, false
	}
	return st.Dev, true
}

func statDiskSpace(label, dir string) DiskSpaceInfo {
	info := DiskSpaceInfo{Label: label, Path: dir}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		info.Missing = true
		return info
	}
	bsize := uint64(max(fs.Bsize, 0))
	info.TotalBytes = fs.Blocks * bsize
	info.FreeBytes = fs.Bavail * bsize
	if info.TotalBytes > 0 {
		used := info.TotalBytes - min(info.TotalBytes, info.FreeBytes)
		pct := min(uint64(100), (used*100)/info.TotalBytes)
		info.UsedPct = int(pct)
	}
	return info
}
