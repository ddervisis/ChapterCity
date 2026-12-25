package web

import (
	"errors"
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

func handleLibrariesGet(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		libs, err := libSvc.ListLibraries(ctx)
		if err != nil {
			return err
		}
		qps, err := libSvc.ListQualityProfiles(ctx)
		if err != nil {
			return err
		}
		rps, err := libSvc.ListReleaseProfiles(ctx)
		if err != nil {
			return err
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

		defaultNaming := domain.DefaultChapterNamingTemplate
		defaultVolName := domain.DefaultVolumeNamingTemplate
		if mediaCfg, mErr := libSvc.GetMediaManagementSettings(ctx); mErr == nil {
			defaultNaming = mediaCfg.DefaultChapterTemplate
			defaultVolName = mediaCfg.DefaultVolumeTemplate
		}

		data := view.LibrariesPageView{
			Libraries:       items,
			QualityProfiles: toQPOptions(qps),
			ReleaseProfiles: toRPOptions(rps),
			DefaultNaming:   defaultNaming,
			DefaultVolName:  defaultVolName,
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Settings — Libraries", "settings", "libraries")
		return Render(c, http.StatusOK, pages.LibrariesPage(meta, data))
	}
}

func handleLibrariesCreate(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		in, errMsg := parseLibraryForm(c)
		if errMsg != "" {
			return redirectWithError(c, "/settings/libraries", errMsg)
		}

		if _, err := libSvc.CreateLibrary(c.Request().Context(), in); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/libraries", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/libraries", "Library created.")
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
			return redirectWithError(c, "/settings/libraries", errMsg)
		}

		if _, err := libSvc.UpdateLibrary(c.Request().Context(), id, in); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/libraries", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/libraries", "Library updated.")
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
				return redirectWithError(c, "/settings/libraries", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/settings/libraries", "Library deleted.")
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

func handleGeneralSettingsGet(cfg *config.Config, authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		nsfwEnabled, err := libSvc.GetNSFWEnabled(c.Request().Context())
		if err != nil {
			return err
		}

		data := view.GeneralSettingsView{
			NSFWEnabled: nsfwEnabled,
			Checks: []view.StatusCheck{
				{Label: "Auth Mode", Value: string(cfg.Auth.Method), Status: "info"},
				{Label: "Listen Address", Value: cfg.Server.Addr, Status: "ok"},
				{Label: "Log Level", Value: cfg.Logging.Level, Status: "info"},
				{Label: "Config File", Value: cfg.ConfigPath(), Status: "ok"},
				{Label: "SQLite Database", Value: cfg.DBPath(), Status: "ok"},
				{Label: "API Key", Value: "Configured (redacted)", Status: "ok"},
			},
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Settings — General", "settings", "general")
		return Render(c, http.StatusOK, pages.GeneralSettingsPage(meta, data))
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
		settings, err := libSvc.GetMediaManagementSettings(c.Request().Context())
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
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Settings — Media Management", "settings", "media")
		return Render(c, http.StatusOK, pages.MediaManagementPage(meta, data))
	}
}

func handleMediaManagementPost(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		days, err := strconv.Atoi(strings.TrimSpace(c.FormValue("recycle_bin_cleanup_days")))
		if err != nil {
			days = 7
		}
		imgQual, err := strconv.Atoi(strings.TrimSpace(c.FormValue("cbz_image_quality")))
		if err != nil {
			imgQual = 85
		}

		err = libSvc.UpdateMediaManagementSettings(c.Request().Context(), library.MediaManagementSettings{
			UseHardlinks:           c.FormValue("use_hardlinks") == boolTrue,
			RecycleBinPath:         c.FormValue("recycle_bin_path"),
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
