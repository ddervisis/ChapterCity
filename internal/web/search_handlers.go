package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent/command"
	"github.com/ddervisis/ChapterCity/internal/jobs"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleSeriesInteractiveSearch(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}

		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		req := acquisition.SearchRequest{
			SeriesID:  seriesID,
			VolumeID:  parseOptionalUUID(c.QueryParam("volume_id")),
			ChapterID: parseOptionalUUID(c.QueryParam("chapter_id")),
		}

		resp, err := acq.InteractiveSearch(c.Request().Context(), req)
		if err != nil {
			return err
		}

		chIDStr := ""
		if req.ChapterID != nil {
			chIDStr = req.ChapterID.String()
		}
		volIDStr := ""
		if req.VolumeID != nil {
			volIDStr = req.VolumeID.String()
		}

		v := view.InteractiveSearchView{
			SeriesID:        seriesID.String(),
			ChapterID:       chIDStr,
			VolumeID:        volIDStr,
			SeriesTitle:     resp.SeriesTitle,
			TargetLabel:     resp.TargetLabel,
			EnabledIndexers: resp.EnabledIndexers,
			Warnings:        resp.Warnings,
		}
		for _, cand := range resp.Candidates {
			sizeLbl := "—"
			if cand.Release.SizeBytes > 0 {
				sizeLbl = formatByteSize(cand.Release.SizeBytes)
			}
			v.Candidates = append(v.Candidates, view.SearchCandidateView{
				GUID:           cand.Release.GUID,
				Title:          cand.Release.Title,
				IndexerID:      cand.Release.IndexerID,
				IndexerName:    cand.Release.IndexerName,
				Protocol:       string(cand.Release.Protocol),
				DownloadURL:    cand.Release.DownloadURL,
				InfoURL:        cand.Release.InfoURL,
				Coverage:       cand.Coverage,
				QualityTier:    string(cand.Parsed.QualityTier),
				QualityLabel:   cand.QualityStr,
				LanguageCode:   cand.Parsed.LanguageCode,
				LanguageLabel:  domain.LanguageLabel(cand.Parsed.LanguageCode),
				ScanlatorGroup: cand.Parsed.ScanlatorGroup,
				SizeLabel:      sizeLbl,
				Seeders:        cand.Release.Seeders,
				PageCount:      cand.Release.PageCount,
				Score:          cand.Score.Score,
				ScoreBreakdown: mapScoreBreakdown(cand.Score.Breakdown),
				Accepted:       cand.Score.Accepted,
				Rejections:     cand.Score.Rejections,
			})
		}

		return Render(c, http.StatusOK, pages.InteractiveSearchResults(v))
	}
}

func handleSeriesAutoSearch(libSvc LibraryService, tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if tasks == nil {
			return domain.ErrNotFound
		}

		ctx := c.Request().Context()
		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		cmdName := command.NameSeriesSearch
		body := map[string]any{jsonKeySeriesID: seriesID.String()}
		dedup := "search:series:" + seriesID.String()
		label := colKeySeries

		if chID := parseOptionalUUID(c.FormValue("chapter_id")); chID != nil {
			cmdName = command.NameChapterSearch
			body["chapter_id"] = chID.String()
			dedup = "search:chapter:" + chID.String()
			label = colKeyChapter
		} else if volID := parseOptionalUUID(c.FormValue("volume_id")); volID != nil {
			cmdName = command.NameVolumeSearch
			body["volume_id"] = volID.String()
			dedup = "search:volume:" + volID.String()
			label = "volume"
		}

		_, created, err := tasks.Enqueue(ctx, jobs.EnqueueInput{
			Name:     cmdName,
			DedupKey: dedup,
			Body:     body,
		})
		if err != nil {
			return err
		}

		msg := fmt.Sprintf("Queued automatic %s search.", label)
		if !created {
			msg = fmt.Sprintf("Automatic %s search is already running.", label)
		}

		if IsHTMXPartial(c.Request()) {
			return renderSeriesActivityOOB(c, libSvc, seriesID, msg)
		}

		return redirectWithNotice(c, "/series/"+seriesID.String(), msg)
	}
}

func renderSeriesActivityOOB(c echo.Context, libSvc LibraryService, seriesID uuid.UUID, msg string) error {
	ctx := c.Request().Context()
	c.Response().Header().Set("HX-Reswap", "none")

	queueCount := 0
	var viewData *view.SeriesDetailView
	if libSvc != nil {
		queueCount, _ = libSvc.CountActiveDownloads(ctx)
		if detail, dErr := libSvc.GetSeriesDetail(ctx, seriesID); dErr == nil {
			tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, "/series/"+seriesID.String())
			vd := mapSeriesDetailToView(detail, "chapters", tablePrefs)
			applySeriesDetailSort(c, &vd)
			viewData = &vd
		}
	}

	return Render(c, http.StatusOK, pages.SeriesGrabSwapResponse(viewData, queueCount, msg))
}

func handleSeriesChaptersPoll(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		detail, err := libSvc.GetSeriesDetail(ctx, id)
		if err != nil {
			return err
		}

		tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, "/series/"+id.String())
		viewData := mapSeriesDetailToView(detail, "chapters", tablePrefs)
		applySeriesDetailSort(c, &viewData)
		wanted, _ := libSvc.CountMissingMonitored(ctx)
		queueCount, _ := libSvc.CountActiveDownloads(ctx)

		return Render(c, http.StatusOK, pages.SeriesChaptersPollResponse(viewData, wanted, queueCount))
	}
}

func handleSeriesGrab(libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}

		ctx := c.Request().Context()
		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		title := strings.TrimSpace(c.FormValue("release_title"))
		err = acq.GrabRelease(ctx, acquisition.GrabInput{
			SeriesID:       seriesID,
			ChapterID:      parseOptionalUUID(c.FormValue("chapter_id")),
			VolumeID:       parseOptionalUUID(c.FormValue("volume_id")),
			IndexerID:      parseOptionalUUID(c.FormValue("indexer_id")),
			ReleaseTitle:   title,
			IndexerName:    c.FormValue("indexer_name"),
			Protocol:       domain.Protocol(strings.TrimSpace(c.FormValue("protocol"))),
			DownloadURL:    c.FormValue("download_url"),
			QualityTier:    c.FormValue("quality_tier"),
			LanguageCode:   c.FormValue("language_code"),
			ScanlatorGroup: c.FormValue("scanlator_group"),
		})
		if err != nil {
			if IsHTMXPartial(c.Request()) {
				c.Response().Header().Set("HX-Reswap", "none")
				return Render(c, http.StatusBadRequest, components.ToastErrorOOB("Grab failed: "+err.Error()))
			}
			return redirectWithError(c, "/series/"+seriesID.String(), "Grab failed: "+err.Error())
		}

		msg := fmt.Sprintf("Grabbed %q — downloading in Activity Queue.", title)
		if IsHTMXPartial(c.Request()) {
			return renderSeriesActivityOOB(c, libSvc, seriesID, msg)
		}

		return redirectWithNotice(c, "/series/"+seriesID.String(), msg)
	}
}
