package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
)

func handleIndexersDirtyCheck(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		flareRaw := strings.TrimSpace(c.FormValue("flaresolverr_url"))
		cdpRaw := strings.TrimSpace(c.FormValue("browser_cdp_url"))
		manifestRaw := strings.TrimSpace(c.FormValue("source_manifest_url"))

		dirty := false
		if acq != nil {
			if gs, err := acq.GetGlobalSettings(c.Request().Context()); err == nil {
				dirty = flareRaw != strings.TrimSpace(gs.FlareSolverrURL) ||
					cdpRaw != strings.TrimSpace(gs.BrowserCDPURL) ||
					manifestRaw != strings.TrimSpace(gs.SourceManifestURL)
			}
		}
		flareValid := flareRaw != "" && domain.ValidateHTTPURL(flareRaw) == nil
		cdpValid := cdpRaw != "" && domain.ValidateHTTPURL(cdpRaw) == nil
		return Render(c, http.StatusOK, pages.IndexersDirtyFragment(dirty, flareValid, cdpValid))
	}
}

func handleMediaManagementDirtyCheck(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		dirty := false
		if libSvc != nil {
			if cur, err := libSvc.GetMediaManagementSettings(c.Request().Context()); err == nil {
				dirty = isMediaManagementDirty(c, cur)
			}
		}
		return Render(c, http.StatusOK, components.SettingsSaveButton("media-mgmt-form", dirty))
	}
}

func isMediaManagementDirty(c echo.Context, cur library.MediaManagementSettings) bool {
	params, _ := c.FormParams()
	if strings.TrimSpace(c.FormValue("chapter_template")) != strings.TrimSpace(cur.DefaultChapterTemplate) ||
		strings.TrimSpace(c.FormValue("volume_template")) != strings.TrimSpace(cur.DefaultVolumeTemplate) ||
		(c.FormValue("use_hardlinks") == boolTrue) != cur.UseHardlinks ||
		(c.FormValue("hide_decimal_chapters") == boolTrue) != cur.HideDecimalChapters ||
		domain.ParseCBZImageFormat(c.FormValue("cbz_image_format")) != cur.CBZImageFormat {
		return true
	}
	if params.Has("recycle_bin_path") && strings.TrimSpace(c.FormValue("recycle_bin_path")) != strings.TrimSpace(cur.RecycleBinPath) {
		return true
	}
	if params.Has("recycle_bin_cleanup_days") && strings.TrimSpace(c.FormValue("recycle_bin_cleanup_days")) != strconv.Itoa(cur.RecycleBinCleanupDays) {
		return true
	}
	if params.Has("cbz_image_quality") && strings.TrimSpace(c.FormValue("cbz_image_quality")) != strconv.Itoa(cur.CBZImageQuality) {
		return true
	}
	return false
}

func handleGeneralSettingsDirtyCheck(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		dirty := isGeneralSettingsDirty(c, authSvc, libSvc)
		return Render(c, http.StatusOK, components.SettingsSaveButton("general-settings-form", dirty))
	}
}

func isGeneralSettingsDirty(c echo.Context, authSvc AuthService, libSvc LibraryService) bool {
	if authSvc == nil || libSvc == nil {
		return false
	}
	ctx := c.Request().Context()
	params, _ := c.FormParams()
	snap := authSvc.BootstrapSnapshot()

	if c.FormValue("admin_password") != "" || c.FormValue("admin_password_confirm") != "" {
		return true
	}
	if isGeneralBootstrapDirty(c, params.Has("listen_addr"), snap.ListenAddr, snap.BaseURL, string(snap.AuthMethod), snap.LogLevel) {
		return true
	}
	if strings.TrimSpace(c.FormValue("admin_username")) != strings.TrimSpace(authSvc.AdminUsername(ctx)) {
		return true
	}
	if nsfw, err := libSvc.GetNSFWEnabled(ctx); err == nil && (c.FormValue("nsfw_enabled") == boolTrue) != nsfw {
		return true
	}
	return isGeneralBackupsDirty(c, libSvc, params.Has("backup_interval_days"), params.Has("backup_retention_count"))
}

func isGeneralBootstrapDirty(c echo.Context, hasListen bool, listenAddr, baseURL, authMethod, logLevel string) bool {
	if hasListen && strings.TrimSpace(c.FormValue("listen_addr")) != strings.TrimSpace(listenAddr) {
		return true
	}
	return strings.TrimSpace(c.FormValue("base_url")) != strings.TrimSpace(baseURL) ||
		!strings.EqualFold(strings.TrimSpace(c.FormValue("auth_method")), strings.TrimSpace(authMethod)) ||
		!strings.EqualFold(strings.TrimSpace(c.FormValue("log_level")), strings.TrimSpace(logLevel))
}

func isGeneralBackupsDirty(c echo.Context, libSvc LibraryService, hasInterval, hasRetention bool) bool {
	if !hasInterval && !hasRetention {
		return false
	}
	interval, retention, err := libSvc.GetBackupSettings(c.Request().Context())
	if err != nil {
		return false
	}
	if hasInterval && strings.TrimSpace(c.FormValue("backup_interval_days")) != strconv.Itoa(interval) {
		return true
	}
	if hasRetention && strings.TrimSpace(c.FormValue("backup_retention_count")) != strconv.Itoa(retention) {
		return true
	}
	return false
}
