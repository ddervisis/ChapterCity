package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const rootFoldersRedirectURL = "/settings/media#root-folders"

func handleSettingsIndexGet(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		meta := buildPageMeta(c, authSvc, libSvc, "Settings", "settings", "")
		return Render(c, http.StatusOK, pages.SettingsIndexPage(meta))
	}
}

func loadLibraryViews(ctx context.Context, libSvc LibraryService) ([]view.LibraryView, []view.SelectOption, []view.SelectOption, error) {
	libs, err := libSvc.ListLibraries(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	qps, err := libSvc.ListQualityProfiles(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	rps, err := libSvc.ListReleaseProfiles(ctx)
	if err != nil {
		return nil, nil, nil, err
	}

	items := make([]view.LibraryView, 0, len(libs))
	for _, l := range libs {
		rpID := ""
		if l.Entity.DefaultReleaseProfileID != nil {
			rpID = l.Entity.DefaultReleaseProfileID.String()
		}
		items = append(items, view.LibraryView{
			ID:                   l.Entity.ID.String(),
			Name:                 l.Entity.Name,
			RootPath:             l.Entity.RootPath,
			QualityProfileID:     l.Entity.DefaultQualityProfileID.String(),
			QualityProfileName:   l.QualityProfileName,
			ReleaseProfileID:     rpID,
			ReleaseProfileName:   l.ReleaseProfileName,
			NamingTemplate:       l.Entity.NamingTemplate,
			VolumeNamingTemplate: l.Entity.VolumeNamingTemplate,
			TranscodeWebP:        l.Entity.TranscodeWebp,
			WebPQuality:          l.Entity.WebpQuality,
			WriteSidecarMetadata: l.Entity.WriteSidecarMetadata,
			SeriesCount:          l.SeriesCount,
			RootPathAccessible:   l.RootPathAccessible,
		})
	}
	return items, toQPOptions(qps), toRPOptions(rps), nil
}

func handleLibrariesCreate(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		in, errMsg := parseLibraryForm(c)
		if errMsg != "" {
			return redirectWithError(c, rootFoldersRedirectURL, errMsg)
		}

		if _, err := libSvc.CreateLibrary(c.Request().Context(), in); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, rootFoldersRedirectURL, err.Error())
			}

			return err
		}

		return redirectWithNotice(c, rootFoldersRedirectURL, "Root folder added.")
	}
}

func handleLibrariesUpdate(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		in, errMsg := parseLibraryForm(c)
		if errMsg != "" {
			return redirectWithError(c, rootFoldersRedirectURL, errMsg)
		}

		if _, err := libSvc.UpdateLibrary(c.Request().Context(), id, in); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, rootFoldersRedirectURL, err.Error())
			}

			return err
		}

		return redirectWithNotice(c, rootFoldersRedirectURL, "Root folder updated.")
	}
}

func parseLibraryForm(c echo.Context) (library.CreateInput, string) {
	qpID, err := uuid.Parse(strings.TrimSpace(c.FormValue("default_quality_profile_id")))
	if err != nil {
		return library.CreateInput{}, "Valid default quality profile is required."
	}

	webpQ, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("webp_quality")))
	return library.CreateInput{
		Name:                  c.FormValue("name"),
		RootPath:              c.FormValue("root_path"),
		DefaultQualityProfile: qpID,
		DefaultReleaseProfile: parseOptionalUUID(c.FormValue("default_release_profile_id")),
		NamingTemplate:        c.FormValue("naming_template"),
		VolumeNamingTemplate:  c.FormValue("volume_naming_template"),
		TranscodeWebP:         c.FormValue("transcode_webp") == boolTrue,
		WebPQuality:           webpQ,
		WriteSidecarMetadata:  c.FormValue("write_sidecar_metadata") == boolTrue,
	}, ""
}

func handleLibrariesDelete(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		if err := libSvc.DeleteLibrary(c.Request().Context(), id); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, rootFoldersRedirectURL, err.Error())
			}

			return err
		}

		return redirectWithNotice(c, rootFoldersRedirectURL, "Root folder removed.")
	}
}

func handleProfilesGet(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		qps, err := libSvc.ListQualityProfiles(ctx)
		if err != nil {
			return err
		}
		rps, err := libSvc.ListReleaseProfiles(ctx)
		if err != nil {
			return err
		}

		qpViews := make([]view.QualityProfileView, 0, len(qps))
		for _, qp := range qps {
			tiers := make([]view.QualityTierView, 0, len(qp.TierOrderJSON))
			for i, item := range qp.TierOrderJSON {
				tiers = append(tiers, view.QualityTierView{
					Tier:    string(item.Tier),
					Label:   item.Tier.Label(),
					Enabled: item.Enabled,
					IsFirst: i == 0,
					IsLast:  i == len(qp.TierOrderJSON)-1,
				})
			}
			cutoff := domain.QualityTier(qp.CutoffTier)
			qpViews = append(qpViews, view.QualityProfileView{
				ID:                        qp.ID.String(),
				Name:                      qp.Name,
				UpgradeAllowed:            qp.UpgradeAllowed,
				UpgradeVolumeOverChapters: qp.UpgradeVolumeOverChapters,
				CutoffTier:                string(cutoff),
				CutoffLabel:               cutoff.Label(),
				Tiers:                     tiers,
			})
		}

		rpViews := make([]view.ReleaseProfileView, 0, len(rps))
		for _, rp := range rps {
			rpViews = append(rpViews, view.ReleaseProfileView{
				ID:                 rp.ID.String(),
				Name:               rp.Name,
				PreferredLanguages: rp.PreferredLanguagesJSON,
				PreferredGroups:    rp.PreferredGroupsJSON,
				IgnoredGroups:      rp.IgnoredGroupsJSON,
				MustContain:        rp.MustContainJSON,
				MustNotContain:     rp.MustNotContainJSON,
				PreferProtocol:     string(rp.PreferProtocol),
				MinSizeMB:          rp.MinSizeMB,
				MaxSizeMB:          rp.MaxSizeMB,
			})
		}

		defaults := domain.DefaultQualityTierOrder()
		allTiers := make([]view.SelectOption, 0, len(defaults))
		for _, item := range defaults {
			allTiers = append(allTiers, view.SelectOption{ID: string(item.Tier), Label: item.Tier.Label()})
		}

		data := view.ProfilesPageView{
			QualityProfiles: qpViews,
			ReleaseProfiles: rpViews,
			AllTiers:        allTiers,
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Settings — Profiles", "settings", "profiles")
		return Render(c, http.StatusOK, pages.ProfilesPage(meta, data))
	}
}

func handleQualityProfileCreate(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		in, err := parseQualityProfileForm(c)
		if err != nil {
			return err
		}

		if _, err := libSvc.CreateQualityProfile(c.Request().Context(), in); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/profiles", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/profiles", "Quality profile created.")
	}
}

func handleQualityProfileUpdate(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		in, err := parseQualityProfileForm(c)
		if err != nil {
			return err
		}

		if _, err := libSvc.UpdateQualityProfile(c.Request().Context(), id, in); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/profiles", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/profiles", "Quality profile updated.")
	}
}

func parseQualityProfileForm(c echo.Context) (library.QualityProfileInput, error) {
	formParams, err := c.FormParams()
	if err != nil {
		return library.QualityProfileInput{}, domain.ErrInvalidInput
	}

	enabledList := formParams["enabled_tiers"]
	orderList := formParams["tier_order"]

	var tiers []domain.QualityTierItem
	if len(orderList) > 0 {
		for _, raw := range orderList {
			if tier, pErr := domain.ParseQualityTier(raw); pErr == nil {
				tiers = append(tiers, domain.QualityTierItem{
					Tier:    tier,
					Enabled: slices.Contains(enabledList, string(tier)),
				})
			}
		}
	} else {
		for _, def := range domain.DefaultQualityTierOrder() {
			tiers = append(tiers, domain.QualityTierItem{
				Tier:    def.Tier,
				Enabled: slices.Contains(enabledList, string(def.Tier)),
			})
		}
	}

	return library.QualityProfileInput{
		Name:                      c.FormValue("name"),
		UpgradeAllowed:            c.FormValue("upgrade_allowed") == boolTrue,
		UpgradeVolumeOverChapters: c.FormValue("upgrade_volume_over_chapters") == boolTrue,
		CutoffTier:                domain.QualityTier(strings.TrimSpace(c.FormValue("cutoff_tier"))),
		Tiers:                     tiers,
	}, nil
}

func handleQualityProfileMove(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		delta := 1
		if strings.EqualFold(strings.TrimSpace(c.FormValue("direction")), "up") {
			delta = -1
		}

		tier, err := domain.ParseQualityTier(c.FormValue("tier"))
		if err != nil {
			return redirectWithError(c, "/settings/profiles", err.Error())
		}

		if _, err := libSvc.MoveQualityTier(c.Request().Context(), id, tier, delta); err != nil {
			return err
		}

		return c.Redirect(http.StatusSeeOther, "/settings/profiles")
	}
}

func handleQualityProfileDelete(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if err := libSvc.DeleteQualityProfile(c.Request().Context(), id); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/profiles", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/profiles", "Quality profile deleted.")
	}
}

func handleReleaseProfileCreate(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, err := libSvc.CreateReleaseProfile(c.Request().Context(), parseReleaseProfileForm(c)); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/profiles", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/profiles", "Release profile created.")
	}
}

func handleReleaseProfileUpdate(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		if _, err := libSvc.UpdateReleaseProfile(c.Request().Context(), id, parseReleaseProfileForm(c)); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/profiles", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/profiles", "Release profile updated.")
	}
}

func parseReleaseProfileForm(c echo.Context) library.ReleaseProfileInput {
	minMB, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("min_size_mb")))
	maxMB, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("max_size_mb")))

	return library.ReleaseProfileInput{
		Name:               c.FormValue("name"),
		PreferredLanguages: splitCSV(c.FormValue("preferred_languages")),
		PreferredGroups:    splitCSV(c.FormValue("preferred_groups")),
		IgnoredGroups:      splitCSV(c.FormValue("ignored_groups")),
		MustContain:        splitCSV(c.FormValue("must_contain")),
		MustNotContain:     splitCSV(c.FormValue("must_not_contain")),
		PreferProtocol:     domain.Protocol(strings.TrimSpace(c.FormValue("prefer_protocol"))),
		MinSizeMB:          minMB,
		MaxSizeMB:          maxMB,
	}
}

func handleReleaseProfileDelete(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if err := libSvc.DeleteReleaseProfile(c.Request().Context(), id); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/profiles", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/profiles", "Release profile deleted.")
	}
}

func handleGeneralSettingsGet(_ *config.Config, authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		nsfwEnabled, err := libSvc.GetNSFWEnabled(ctx)
		if err != nil {
			return err
		}
		hasAdmin, err := authSvc.HasAdminUser(ctx)
		if err != nil {
			return err
		}
		backupIntervalDays, backupRetention, err := libSvc.GetBackupSettings(ctx)
		if err != nil {
			return err
		}
		snap := authSvc.BootstrapSnapshot()

		data := view.GeneralSettingsView{
			ListenAddr:           snap.ListenAddr,
			BaseURL:              snap.BaseURL,
			AuthMethod:           string(snap.AuthMethod),
			AdminUsername:        authSvc.AdminUsername(ctx),
			HasAdminUser:         hasAdmin,
			LogLevel:             snap.LogLevel,
			BackupIntervalDays:   backupIntervalDays,
			BackupRetentionCount: backupRetention,
			NSFWEnabled:          nsfwEnabled,
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Settings — General", "settings", "general")
		return Render(c, http.StatusOK, pages.GeneralSettingsPage(meta, data))
	}
}

type validatedGeneralSettings struct {
	authMethod      domain.AuthMethod
	updateAdmin     bool
	adminUsername   string
	adminPassword   string
	listenAddr      string
	baseURL         string
	logLevel        string
	updateBackups   bool
	backupInterval  int
	backupRetention int
	nsfwEnabled     bool
}

func validateGeneralSettingsForm(c echo.Context, authSvc AuthService, libSvc LibraryService) (validatedGeneralSettings, error) {
	ctx := c.Request().Context()
	params, _ := c.FormParams()
	snap := authSvc.BootstrapSnapshot()

	authMethod, err := domain.ParseAuthMethod(c.FormValue("auth_method"))
	if err != nil {
		return validatedGeneralSettings{}, err
	}

	adminUser := strings.TrimSpace(c.FormValue("admin_username"))
	adminPass := c.FormValue("admin_password")
	adminConfirm := c.FormValue("admin_password_confirm")
	updateAdmin, resolvedUser, err := validateGeneralAdminCredentials(ctx, authSvc, authMethod, adminUser, adminPass, adminConfirm)
	if err != nil {
		return validatedGeneralSettings{}, err
	}

	listenAddr := snap.ListenAddr
	if params.Has("listen_addr") {
		listenAddr = c.FormValue("listen_addr")
	}
	logLevel := strings.ToLower(strings.TrimSpace(c.FormValue("log_level")))
	if logLevel == "" {
		logLevel = snap.LogLevel
	}
	baseURL := c.FormValue("base_url")
	if err := authSvc.ValidateBootstrapSettings(listenAddr, baseURL, logLevel, authMethod); err != nil {
		return validatedGeneralSettings{}, err
	}

	updateBackups := params.Has("backup_interval_days") || params.Has("backup_retention_count")
	var backupInterval, backupRetention int
	if updateBackups {
		backupInterval, backupRetention, err = parseGeneralBackupFields(ctx, libSvc, c.FormValue("backup_interval_days"), c.FormValue("backup_retention_count"))
		if err != nil {
			return validatedGeneralSettings{}, err
		}
	}

	return validatedGeneralSettings{
		authMethod:      authMethod,
		updateAdmin:     updateAdmin,
		adminUsername:   resolvedUser,
		adminPassword:   adminPass,
		listenAddr:      listenAddr,
		baseURL:         baseURL,
		logLevel:        logLevel,
		updateBackups:   updateBackups,
		backupInterval:  backupInterval,
		backupRetention: backupRetention,
		nsfwEnabled:     c.FormValue("nsfw_enabled") == boolTrue,
	}, nil
}

func handleGeneralSettingsPost(cfg *config.Config, logLevelVar *slog.LevelVar, authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		v, err := validateGeneralSettingsForm(c, authSvc, libSvc)
		if err != nil {
			if errors.Is(err, domain.ErrInvalidInput) {
				return redirectWithError(c, "/settings/general", err.Error())
			}
			return err
		}

		restartRequired, err := applyValidatedGeneralSettings(c.Request().Context(), cfg, logLevelVar, authSvc, libSvc, v)
		if err != nil {
			if errors.Is(err, domain.ErrInvalidInput) {
				return redirectWithError(c, "/settings/general", err.Error())
			}
			return err
		}

		notice := "General settings saved."
		if restartRequired {
			notice = "General settings saved. Restart Chapter City for Host changes to take full effect."
		}
		return redirectWithNotice(c, "/settings/general", notice)
	}
}

func applyValidatedGeneralSettings(ctx context.Context, cfg *config.Config, logLevelVar *slog.LevelVar, authSvc AuthService, libSvc LibraryService, v validatedGeneralSettings) (bool, error) {
	if v.updateAdmin {
		if err := authSvc.UpdateAdminCredentials(ctx, v.adminUsername, v.adminPassword); err != nil {
			return false, err
		}
	}
	if v.updateBackups {
		if err := libSvc.UpdateBackupSettings(ctx, v.backupInterval, v.backupRetention); err != nil {
			return false, err
		}
	}
	if err := libSvc.SetNSFWEnabled(ctx, v.nsfwEnabled); err != nil {
		return false, err
	}

	restartRequired, err := authSvc.UpdateBootstrapSettings(v.listenAddr, v.baseURL, v.logLevel, v.authMethod)
	if err != nil {
		return false, err
	}
	if logLevelVar != nil {
		logLevelVar.Set(parseLogLevelValue(v.logLevel, cfg))
	}
	return restartRequired, nil
}

func parseLogLevelValue(level string, cfg *config.Config) slog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		if cfg != nil {
			return cfg.LogLevel()
		}
		return slog.LevelInfo
	}
}

func validateGeneralAdminCredentials(ctx context.Context, authSvc AuthService, method domain.AuthMethod, username, password, confirm string) (bool, string, error) {
	if password != "" && password != confirm {
		return false, "", fmt.Errorf("%w: password confirmation does not match", domain.ErrInvalidInput)
	}
	existingUser := authSvc.AdminUsername(ctx)
	if password == "" && (username == "" || username == existingUser) {
		return false, "", ensureFormsAdminExists(ctx, authSvc, method)
	}
	if username == "" {
		username = existingUser
	}
	if len(username) < 3 || len(username) > 64 {
		return false, "", fmt.Errorf("%w: username must be 3-64 characters", domain.ErrInvalidInput)
	}
	if password != "" && len(password) < 10 {
		return false, "", fmt.Errorf("%w: password must be at least 10 characters", domain.ErrInvalidInput)
	}
	return true, username, nil
}

func ensureFormsAdminExists(ctx context.Context, authSvc AuthService, method domain.AuthMethod) error {
	if method != domain.AuthForms {
		return nil
	}
	if hasAdmin, err := authSvc.HasAdminUser(ctx); err == nil && !hasAdmin {
		return fmt.Errorf("%w: enter an admin username and password before enabling Forms authentication", domain.ErrInvalidInput)
	}
	return nil
}

func parseGeneralBackupFields(ctx context.Context, libSvc LibraryService, rawInterval, rawRetention string) (int, int, error) {
	curInterval, curRetention, err := libSvc.GetBackupSettings(ctx)
	if err != nil {
		return 0, 0, err
	}
	intervalDays := curInterval
	if s := strings.TrimSpace(rawInterval); s != "" {
		n, convErr := strconv.Atoi(s)
		if convErr != nil {
			return 0, 0, fmt.Errorf("%w: backup interval must be a whole number of days", domain.ErrInvalidInput)
		}
		intervalDays = n
	}
	retention := curRetention
	if s := strings.TrimSpace(rawRetention); s != "" {
		n, convErr := strconv.Atoi(s)
		if convErr != nil {
			return 0, 0, fmt.Errorf("%w: backup retention must be a whole number", domain.ErrInvalidInput)
		}
		retention = n
	}
	if intervalDays < 1 || intervalDays > 365 {
		return 0, 0, fmt.Errorf("%w: backup interval must be between 1 and 365 days", domain.ErrInvalidInput)
	}
	if retention < 1 || retention > 365 {
		return 0, 0, fmt.Errorf("%w: backup retention must be between 1 and 365 backups", domain.ErrInvalidInput)
	}
	return intervalDays, retention, nil
}

func handleGeneralAPIKeyReveal(authSvc AuthService) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		SetVaryHTMX(c)
		if c.FormValue("hide") == boolTrue {
			return Render(c, http.StatusOK, pages.APIKeyFieldFragment("", false))
		}
		return Render(c, http.StatusOK, pages.APIKeyFieldFragment(authSvc.APIKey(), true))
	}
}

func handleGeneralAPIKeyRegenerate(authSvc AuthService) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		if _, err := authSvc.RegenerateAPIKey(); err != nil {
			return redirectWithError(c, "/settings/general", "Failed to regenerate API key.")
		}
		return redirectWithNotice(c, "/settings/general", "API key regenerated and saved to config.toml.")
	}
}

func handleGeneralNSFWPost(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		enabled := c.FormValue("nsfw_enabled") == boolTrue
		if err := libSvc.SetNSFWEnabled(c.Request().Context(), enabled); err != nil {
			return err
		}

		return redirectWithNotice(c, "/settings/general", "Content policy saved.")
	}
}

func handleMediaManagementGet(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()
		settings, err := libSvc.GetMediaManagementSettings(ctx)
		if err != nil {
			return err
		}
		libs, qps, rps, err := loadLibraryViews(ctx, libSvc)
		if err != nil {
			return err
		}

		data := view.MediaManagementView{
			UseHardlinks:          settings.UseHardlinks,
			RecycleBinPath:        settings.RecycleBinPath,
			RecycleBinCleanupDays: settings.RecycleBinCleanupDays,
			ChapterTemplate:       settings.DefaultChapterTemplate,
			VolumeTemplate:        settings.DefaultVolumeTemplate,
			CBZImageFormat:        string(settings.CBZImageFormat),
			CBZImageQuality:       settings.CBZImageQuality,
			Preview:               buildNamingPreview(settings.DefaultChapterTemplate, settings.DefaultVolumeTemplate),
			Libraries:             libs,
			QualityProfiles:       qps,
			ReleaseProfiles:       rps,
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Settings — Media Management", "settings", "media")
		return Render(c, http.StatusOK, pages.MediaManagementPage(meta, data))
	}
}

func handleMediaManagementPost(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		params, _ := c.FormParams()
		existing, err := libSvc.GetMediaManagementSettings(ctx)
		if err != nil {
			return err
		}

		recyclePath := existing.RecycleBinPath
		if params.Has("recycle_bin_path") {
			recyclePath = c.FormValue("recycle_bin_path")
		}
		days := existing.RecycleBinCleanupDays
		if params.Has("recycle_bin_cleanup_days") {
			if n, pErr := strconv.Atoi(strings.TrimSpace(c.FormValue("recycle_bin_cleanup_days"))); pErr == nil {
				days = n
			}
		}
		imgQual := existing.CBZImageQuality
		if params.Has("cbz_image_quality") {
			if n, pErr := strconv.Atoi(strings.TrimSpace(c.FormValue("cbz_image_quality"))); pErr == nil {
				imgQual = n
			}
		}

		err = libSvc.UpdateMediaManagementSettings(ctx, library.MediaManagementSettings{
			UseHardlinks:           c.FormValue("use_hardlinks") == boolTrue,
			RecycleBinPath:         recyclePath,
			RecycleBinCleanupDays:  days,
			DefaultChapterTemplate: c.FormValue("chapter_template"),
			DefaultVolumeTemplate:  c.FormValue("volume_template"),
			CBZImageFormat:         domain.ParseCBZImageFormat(c.FormValue("cbz_image_format")),
			CBZImageQuality:        imgQual,
		})
		if err != nil {
			if errors.Is(err, domain.ErrInvalidInput) {
				return redirectWithError(c, "/settings/media", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/media", "Media management settings saved.")
	}
}

func handleMediaNamingPreview() echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		preview := buildNamingPreview(c.QueryParam("chapter_template"), c.QueryParam("volume_template"))
		return Render(c, http.StatusOK, pages.NamingPreviewFragment(preview))
	}
}

func buildNamingPreview(chTmpl, volTmpl string) view.NamingPreviewView {
	vol := 4.0
	ch := 124.5

	return view.NamingPreviewView{
		ChapterExample: domain.RenderNamingTemplate(chTmpl, domain.NamingContext{
			SeriesTitle:   "Starlight Almanac: Paper Moon",
			VolumeNumber:  &vol,
			ChapterNumber: &ch,
			ChapterTitle:  "The Harbor Bell",
			Group:         "SampleGroup",
			Language:      "en",
			Extension:     "cbz",
		}),
		VolumeExample: domain.RenderNamingTemplate(volTmpl, domain.NamingContext{
			SeriesTitle:  "Starlight Almanac: Paper Moon",
			VolumeNumber: &vol,
			Group:        "DigitalGroup",
			Language:     "en",
			Extension:    "cbz",
		}),
	}
}
