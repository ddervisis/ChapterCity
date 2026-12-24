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

		v := view.InteractiveSearchView{
			SeriesID:        seriesID.String(),
			ChapterID:       chIDStr,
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
				Accepted:       cand.Score.Accepted,
				Rejections:     cand.Score.Rejections,
			})
		}

		return Render(c, http.StatusOK, pages.InteractiveSearchResults(v))
	}
}

func handleSeriesAutoSearch(tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if tasks == nil {
			return domain.ErrNotFound
		}

		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		cmdName := command.NameSeriesSearch
		body := map[string]any{"series_id": seriesID.String()}
		dedup := "search:series:" + seriesID.String()
		label := "series"

		if chID := parseOptionalUUID(c.FormValue("chapter_id")); chID != nil {
			cmdName = command.NameChapterSearch
			body["chapter_id"] = chID.String()
			dedup = "search:chapter:" + chID.String()
			label = "chapter"
		} else if volID := parseOptionalUUID(c.FormValue("volume_id")); volID != nil {
			cmdName = command.NameVolumeSearch
			body["volume_id"] = volID.String()
			dedup = "search:volume:" + volID.String()
			label = "volume"
		}

		_, created, err := tasks.Enqueue(c.Request().Context(), jobs.EnqueueInput{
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
			c.Response().Header().Set("HX-Reswap", "none")
			return Render(c, http.StatusOK, components.ToastOOB(msg))
		}

		return redirectWithNotice(c, "/series/"+seriesID.String(), msg)
	}
}

func handleSeriesGrab(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}

		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		title := strings.TrimSpace(c.FormValue("release_title"))
		err = acq.GrabRelease(c.Request().Context(), acquisition.GrabInput{
			SeriesID:       seriesID,
			ChapterID:      parseOptionalUUID(c.FormValue("chapter_id")),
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

		msg := fmt.Sprintf("Grabbed %q.", title)
		if IsHTMXPartial(c.Request()) {
			c.Response().Header().Set("HX-Reswap", "none")
			return Render(c, http.StatusOK, components.ToastOOB(msg))
		}

		return redirectWithNotice(c, "/series/"+seriesID.String(), msg)
	}
}
