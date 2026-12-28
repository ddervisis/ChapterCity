package web

import (
	"fmt"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/version"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleNavBadgesGet(authSvc AuthService, libSvc LibraryService, sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()
		var (
			wantedCount   int
			queueCount    int
			healthIssues  int
			publicWarning bool
		)
		if libSvc != nil {
			wantedCount, _ = libSvc.CountMissingMonitored(ctx)
			queueCount, _ = libSvc.CountActiveDownloads(ctx)
		}
		if authSvc != nil {
			publicWarning = authSvc.IsLikelyPublicExposure(c.Request().Host, c.Request().Header.Get("X-Forwarded-For"))
		}
		if sysSvc != nil {
			healthIssues = sysSvc.CountHealthIssues(ctx, authSvc, c.Request().Host, c.Request().Header.Get("X-Forwarded-For"))
		}
		return Render(c, http.StatusOK, components.NavBadgesPollOOB(wantedCount, queueCount, healthIssues, publicWarning))
	}
}

func handleSystemStatusGet(authSvc AuthService, libSvc LibraryService, sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		data := view.SystemStatusPageView{
			AppVersion: version.Version,
			AuthMethod: string(authSvc.Method()),
		}
		if sysSvc != nil {
			st := sysSvc.InspectStatus(c.Request().Context(), authSvc, c.Request().Host, c.Request().Header.Get("X-Forwarded-For"))
			data.AppVersion = st.AppVersion
			data.GoVersion = st.GoVersion
			data.OSArch = st.OSArch
			data.Uptime = st.Uptime
			data.ConfigDir = st.ConfigDir
			data.DBPath = st.DBPath
			data.DBSizeLabel = formatByteSize(st.DBSizeBytes)
			data.HardlinksActive = st.HardlinksActive
			data.PendingRestore = st.PendingRestore

			for _, d := range st.DiskSpaces {
				data.DiskSpaces = append(data.DiskSpaces, view.DiskSpaceRowView{
					Label:      d.Label,
					Path:       d.Path,
					FreeLabel:  formatUintBytes(d.FreeBytes),
					TotalLabel: formatUintBytes(d.TotalBytes),
					UsedPct:    d.UsedPct,
					Missing:    d.Missing,
				})
			}
			for _, h := range st.HealthIssues {
				data.HealthIssues = append(data.HealthIssues, view.HealthIssueView{
					Severity: h.Severity,
					Source:   h.Source,
					Message:  h.Message,
				})
			}
		}

		if IsHTMXPartial(c.Request()) {
			pubWarn := authSvc != nil && authSvc.IsLikelyPublicExposure(c.Request().Host, c.Request().Header.Get("X-Forwarded-For"))
			return Render(c, http.StatusOK, pages.SystemStatusPollResponse(data, len(data.HealthIssues), pubWarn))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "System — Status", "system", "status")
		meta.Badges.HealthIssues = len(data.HealthIssues)
		return Render(c, http.StatusOK, pages.SystemStatusPage(meta, data))
	}
}

func handleSystemBackupGet(authSvc AuthService, libSvc LibraryService, sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		var rows []view.BackupRowView
		pendingRestore := false
		if sysSvc != nil {
			st := sysSvc.InspectStatus(c.Request().Context(), authSvc, c.Request().Host, c.Request().Header.Get("X-Forwarded-For"))
			pendingRestore = st.PendingRestore
			list, err := sysSvc.ListBackups()
			if err != nil {
				return err
			}
			now := time.Now()
			for _, b := range list {
				ts := b.CreatedAt
				shaShort := b.SHA256
				if len(shaShort) > 12 {
					shaShort = shaShort[:12]
				}
				rows = append(rows, view.BackupRowView{
					Name:        b.Name,
					SizeLabel:   formatByteSize(b.SizeBytes),
					Trigger:     b.Trigger,
					SHA256Short: shaShort,
					CreatedAt:   toTimestampView(now, &ts, "—"),
				})
			}
		}

		meta := buildPageMeta(c, authSvc, libSvc, "System — Backup", "system", "backup")
		return Render(c, http.StatusOK, pages.SystemBackupPage(meta, view.SystemBackupPageView{
			PendingRestore: pendingRestore,
			Backups:        rows,
		}))
	}
}

func handleSystemBackupNow(sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sysSvc == nil {
			return redirectWithError(c, "/system/backup", "Backup service unavailable.")
		}
		info, err := sysSvc.CreateBackup(c.Request().Context(), "manual")
		if err != nil {
			return redirectWithError(c, "/system/backup", "Backup failed: "+err.Error())
		}
		return redirectWithNotice(c, "/system/backup", fmt.Sprintf("Created backup %s (%s).", info.Name, formatByteSize(info.SizeBytes)))
	}
}

func handleSystemBackupDownload(sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sysSvc == nil {
			return echo.NewHTTPError(http.StatusNotFound, "backup service unavailable")
		}
		f, stat, err := sysSvc.OpenBackup(c.Param("name"))
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()

		c.Response().Header().Set("Content-Type", "application/zip")
		c.Response().Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": stat.Name()}))
		http.ServeContent(c.Response(), c.Request(), stat.Name(), stat.ModTime(), f)
		return nil
	}
}

func handleSystemBackupRestore(sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sysSvc == nil {
			return redirectWithError(c, "/system/backup", "Backup service unavailable.")
		}
		name := strings.TrimSpace(c.Param("name"))
		if err := sysSvc.StageRestoreFromBackup(c.Request().Context(), name); err != nil {
			return redirectWithError(c, "/system/backup", "Restore verification failed: "+err.Error())
		}
		return redirectWithNotice(c, "/system/backup", fmt.Sprintf("Backup %s verified and staged. Restart Chapter City to apply the restore.", name))
	}
}

func handleSystemBackupDelete(sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sysSvc == nil {
			return redirectWithError(c, "/system/backup", "Backup service unavailable.")
		}
		if err := sysSvc.DeleteBackup(c.Param("name")); err != nil {
			return redirectWithError(c, "/system/backup", "Delete backup failed: "+err.Error())
		}
		return redirectWithNotice(c, "/system/backup", "Backup deleted.")
	}
}

func handleSystemLogsGet(authSvc AuthService, libSvc LibraryService, sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		level := strings.ToUpper(strings.TrimSpace(c.QueryParam("level")))
		switch level {
		case "INFO", "WARN", "ERROR":
		default:
			level = ""
		}

		now := time.Now()
		var rows []view.LogRowView
		if sysSvc != nil {
			for _, e := range sysSvc.RecentLogs(level, 200) {
				var tsPtr *time.Time
				if !e.Timestamp.IsZero() {
					t := e.Timestamp
					tsPtr = &t
				}
				rows = append(rows, view.LogRowView{
					Time:    toTimestampView(now, tsPtr, e.Time),
					Level:   e.Level,
					Message: e.Message,
					Attrs:   e.Attrs,
				})
			}
		}

		data := view.SystemLogsPageView{
			ActiveLevel: level,
			Entries:     rows,
		}
		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, pages.SystemLogsTableFragment(data))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "System — Logs", "system", "logs")
		return Render(c, http.StatusOK, pages.SystemLogsPage(meta, data))
	}
}

func handleSystemLogsDownload(sysSvc SystemOpsService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sysSvc == nil {
			return echo.NewHTTPError(http.StatusNotFound, "log store unavailable")
		}
		raw, err := sysSvc.ReadLogFile()
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "log file not available")
		}
		c.Response().Header().Set("Content-Disposition", `attachment; filename="chaptercity.log"`)
		return c.Blob(http.StatusOK, "text/plain; charset=utf-8", raw)
	}
}

func formatUintBytes(b uint64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
		tb = 1024 * gb
	)
	switch {
	case b >= tb:
		return fmt.Sprintf("%.2f TiB", float64(b)/float64(tb))
	case b >= gb:
		return fmt.Sprintf("%.1f GiB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
