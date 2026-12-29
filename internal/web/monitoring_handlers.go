package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleSeriesToggleMonitor(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		monitored, err := libSvc.ToggleSeriesMonitored(c.Request().Context(), id)
		if err != nil {
			return err
		}

		if IsHTMXPartial(c.Request()) {
			ctx := c.Request().Context()
			wanted, _ := libSvc.CountMissingMonitored(ctx)
			var vd *view.SeriesDetailView
			if detail, dErr := libSvc.GetSeriesDetail(ctx, id); dErr == nil {
				tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, "/series/"+id.String())
				volTablePrefs := ReadTablePrefs(c.Request(), tableKeyVolumes, volumesTableDialogID, "/series/"+id.String())
				mapped := mapSeriesDetailToView(detail, "chapters", tablePrefs)
				mapped.VolumeTablePrefs = volTablePrefs
				applySeriesDetailSort(c, &mapped)
				populateSeriesEditOptions(ctx, libSvc, &mapped)
				vd = &mapped
			}
			return Render(c, http.StatusOK, pages.SeriesMonitorSwapResponse(vd, id.String(), monitored, wanted))
		}

		return c.Redirect(http.StatusSeeOther, "/series/"+id.String())
	}
}

func handleSeriesBulkMonitor(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		preset, err := domain.ParseBulkMonitorPreset(c.FormValue("preset"))
		if err != nil {
			if IsHTMXPartial(c.Request()) {
				c.Response().Header().Set("HX-Reswap", "none")
				return Render(c, http.StatusBadRequest, components.ToastErrorOOB(err.Error()))
			}
			return redirectWithError(c, "/series/"+id.String(), err.Error())
		}

		monitoredCount, err := libSvc.ApplySeriesMonitoring(ctx, id, preset)
		if err != nil {
			return err
		}

		msg := fmt.Sprintf("Monitoring updated (%d chapter(s) monitored).", monitoredCount)
		if preset == domain.BulkMonitorNoChange {
			msg = "Monitoring unchanged."
		}

		if IsHTMXPartial(c.Request()) {
			return renderSeriesHTMXRefresh(c, libSvc, id, msg)
		}

		return redirectWithNotice(c, "/series/"+id.String(), msg)
	}
}

func handleVolumeToggleMonitor(libSvc LibraryService) echo.HandlerFunc {
	return handleChildMonitorToggle(libSvc, libSvc.ToggleVolumeMonitored, func(c echo.Context, detail *library.SeriesDetail, id string, wanted int) (bool, error) {
		chCol, chDir := parseChapterTableSort(c)
		groups := mapVolumeGroupsWithActivity(detail)
		sortVolumeGroupChapters(groups, chCol, chDir)
		prepareVolumeGroupsForInitialRender(groups, 1, "", false)
		grp, found := findVolumeGroupView(groups, id)
		if !found {
			return false, nil
		}

		tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, seriesReturnPath(c.FormValue("series_id")))
		tablePrefs.SortCol = chCol
		tablePrefs.SortDir = chDir
		oob := view.ChapterSwapOOB{
			WantedCount:         wanted,
			OwnedVolumes:        detail.OwnedVolumes,
			TotalVolumes:        detail.TotalVolumes,
			Owned:               detail.OwnedChapters,
			Total:               detail.TotalChapters,
			UpdateSearchState:   true,
			HasMonitoredTargets: hasAnyMonitoredTargets(groups),
		}
		if c.FormValue("row_mode") == "1" {
			oob.SectionSearch = buildVolumesSectionSearchOOB(groups)
			oob.SectionStats = buildVolumesSectionStatsOOB(groups)
			volPrefs := ReadTablePrefs(c.Request(), tableKeyVolumes, volumesTableDialogID, seriesReturnPath(c.FormValue("series_id")))
			c.Response().Header().Set("HX-Reswap", "none")
			return true, Render(c, http.StatusOK, pages.VolumeRowSwapResponse(detail.Series.ID.String(), grp, volPrefs.Columns, oob))
		}
		return true, Render(c, http.StatusOK, pages.VolumeGroupSwapResponse(detail.Series.ID.String(), grp, tablePrefs, oob))
	})
}

func handleChapterToggleMonitor(libSvc LibraryService) echo.HandlerFunc {
	return handleChildMonitorToggle(libSvc, libSvc.ToggleChapterMonitored, func(c echo.Context, detail *library.SeriesDetail, id string, wanted int) (bool, error) {
		groups := mapVolumeGroupsWithActivity(detail)
		row, parentGrp, found := findChapterRowWithGroup(groups, id)
		if !found {
			return false, nil
		}

		tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, seriesReturnPath(c.FormValue("series_id")))
		oob := view.ChapterSwapOOB{
			WantedCount:         wanted,
			OwnedVolumes:        detail.OwnedVolumes,
			TotalVolumes:        detail.TotalVolumes,
			Owned:               detail.OwnedChapters,
			Total:               detail.TotalChapters,
			UpdateSearchState:   true,
			HasMonitoredTargets: hasAnyMonitoredTargets(groups),
			SectionSearch:       buildGroupSectionSearchOOB(parentGrp),
			SectionStats:        buildGroupSectionStatsOOB(parentGrp),
		}
		c.Response().Header().Set("HX-Reswap", "none")
		return true, Render(c, http.StatusOK, pages.ChapterRowSwapResponse(detail.Series.ID.String(), row, tablePrefs.Columns, oob))
	})
}

func buildVolumesSectionStatsOOB(groups []view.VolumeGroupView) *view.SectionStatsOOB {
	total, monitored, owned := 0, 0, 0
	var sizeBytes int64
	for _, g := range groups {
		if g.VolumeID != "" && g.TotalCount == 0 && len(g.Chapters) == 0 {
			total++
			if g.Monitored {
				monitored++
			}
			if len(g.VolumeFiles) > 0 {
				owned++
			}
			sizeBytes += g.SizeBytes
		}
	}
	sizeLabel := ""
	if sizeBytes > 0 {
		sizeLabel = formatByteSize(sizeBytes)
	}
	return &view.SectionStatsOOB{
		ID:        "section-stats-volumes",
		InfoTitle: "Volume Information",
		Total:     total,
		Monitored: monitored,
		WithFiles: owned,
		SizeLabel: sizeLabel,
	}
}

func buildGroupSectionStatsOOB(grp view.VolumeGroupView) *view.SectionStatsOOB {
	if grp.TotalCount == 0 {
		return nil
	}
	id := "section-stats-chapters"
	infoTitle := "Chapter Information"
	if grp.VolumeID != "" {
		id = "section-stats-vol-" + grp.VolumeID
		infoTitle = grp.Heading + " Information"
	}
	return &view.SectionStatsOOB{
		ID:        id,
		InfoTitle: infoTitle,
		Total:     grp.TotalCount,
		Monitored: grp.MonitoredCount,
		WithFiles: grp.OwnedCount,
		SizeLabel: grp.SizeLabel,
	}
}

func buildVolumesSectionSearchOOB(groups []view.VolumeGroupView) *view.SectionSearchOOB {
	monitoredVols := 0
	for _, g := range groups {
		if g.VolumeID != "" && g.TotalCount == 0 && len(g.Chapters) == 0 && g.Monitored {
			monitoredVols++
		}
	}
	disabled := monitoredVols == 0
	title := "Automatic Search — Volumes"
	if disabled {
		title = "No monitored volumes in this section"
	}
	return &view.SectionSearchOOB{
		ID:       "section-auto-search-volumes",
		Heading:  "Volumes",
		Scope:    tableKeyVolumes,
		Disabled: disabled,
		Title:    title,
	}
}

func buildGroupSectionSearchOOB(grp view.VolumeGroupView) *view.SectionSearchOOB {
	scope := tableKeyChapters
	controlID := "section-auto-search-chapters"
	hasMon := grp.MonitoredCount > 0
	emptyReason := "No monitored chapters in this section"
	if grp.VolumeID != "" {
		scope = ""
		controlID = "section-auto-search-vol-" + grp.VolumeID
		hasMon = grp.Monitored || grp.MonitoredCount > 0
		emptyReason = "No monitored chapters or volume in this section"
	}
	title := "Automatic Search — " + grp.Heading
	if !hasMon {
		title = emptyReason
	}
	return &view.SectionSearchOOB{
		ID:       controlID,
		Heading:  grp.Heading,
		Scope:    scope,
		VolumeID: grp.VolumeID,
		Disabled: !hasMon,
		Title:    title,
	}
}

func handleChildMonitorToggle(
	libSvc LibraryService,
	toggleFn func(ctx context.Context, id uuid.UUID) (bool, error),
	renderHTMX func(c echo.Context, detail *library.SeriesDetail, id string, wanted int) (bool, error),
) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if _, err := toggleFn(c.Request().Context(), id); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) {
				if IsHTMXPartial(c.Request()) {
					c.Response().Header().Set("HX-Reswap", "none")
					return Render(c, http.StatusBadRequest, components.ToastErrorOOB(err.Error()))
				}
				return redirectWithError(c, seriesReturnPath(c.FormValue("series_id")), err.Error())
			}
			return err
		}

		if detail, wanted, ok := loadDetailForHTMX(c, libSvc); ok {
			if rendered, rErr := renderHTMX(c, detail, id.String(), wanted); rendered || rErr != nil {
				return rErr
			}
		}

		return c.Redirect(http.StatusSeeOther, seriesReturnPath(c.FormValue("series_id")))
	}
}

func loadDetailForHTMX(c echo.Context, libSvc LibraryService) (*library.SeriesDetail, int, bool) {
	if !IsHTMXPartial(c.Request()) {
		return nil, 0, false
	}

	seriesID, err := uuid.Parse(strings.TrimSpace(c.FormValue("series_id")))
	if err != nil {
		return nil, 0, false
	}

	ctx := c.Request().Context()
	detail, err := libSvc.GetSeriesDetail(ctx, seriesID)
	if err != nil {
		return nil, 0, false
	}

	wanted, _ := libSvc.CountMissingMonitored(ctx)
	return detail, wanted, true
}
