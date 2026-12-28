package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleActivityQueueGet(authSvc AuthService, libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		data, err := buildQueuePageView(c, libSvc, acq)
		if err != nil {
			return err
		}

		if IsHTMXPartial(c.Request()) {
			queueCount := 0
			if acq != nil {
				queueCount, _ = acq.CountActiveQueue(c.Request().Context())
			}
			return Render(c, http.StatusOK, pages.QueuePollResponse(data, queueCount))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Activity — Queue", "activity", "queue")
		return Render(c, http.StatusOK, pages.QueuePage(meta, data))
	}
}

func handleActivityQueueCancel(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if err := acq.CancelDownload(c.Request().Context(), id); err != nil {
			return redirectWithError(c, "/activity/queue", err.Error())
		}

		return redirectWithNotice(c, "/activity/queue", "Download canceled.")
	}
}

func handleActivityQueueBlocklist(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if err := acq.RemoveAndBlocklist(c.Request().Context(), id, c.FormValue("reason")); err != nil {
			return redirectWithError(c, "/activity/queue", err.Error())
		}

		return redirectWithNotice(c, "/activity/queue", "Download removed and release blocklisted.")
	}
}

func handleActivityQueueManualImport(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		target := parseFileMappingTarget(c.FormValue("target"))
		var chID, volID *uuid.UUID
		switch target.kind {
		case mappingTargetChapter:
			u := target.id
			chID = &u
		case mappingTargetVolume:
			u := target.id
			volID = &u
		case mappingTargetUnmatched:
		}

		res, err := acq.ManualImport(c.Request().Context(), id, chID, volID)
		if err != nil {
			return redirectWithError(c, "/activity/queue", "Manual import failed: "+err.Error())
		}
		if res.PendingManual {
			return redirectWithError(c, "/activity/queue", res.Message)
		}

		return redirectWithNotice(c, "/activity/queue", res.Message)
	}
}

func handleActivityHistoryGet(authSvc AuthService, libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		filter := strings.ToLower(strings.TrimSpace(c.QueryParam("event")))

		now := time.Now()
		var (
			items     []view.HistoryRowView
			hasActive bool
		)
		if acq != nil {
			rows, err := acq.ListHistory(c.Request().Context(), filter, 100)
			if err != nil {
				return err
			}
			for _, r := range rows {
				e := r.Entity
				qLabel := e.QualityTier
				if qt, qErr := domain.ParseQualityTier(e.QualityTier); qErr == nil {
					qLabel = qt.Label()
				}
				occ := e.OccurredAt
				items = append(items, view.HistoryRowView{
					ID:            e.ID.String(),
					SeriesID:      e.SeriesID.String(),
					SeriesTitle:   r.SeriesName,
					EventType:     string(e.EventType),
					ReleaseTitle:  e.ReleaseTitle,
					SourceName:    e.SourceName,
					QualityLabel:  qLabel,
					Language:      domain.LanguageLabel(e.LanguageCode),
					VerifiedLabel: formatHistoryVerifiedLabel(e.DetailsJSON),
					OccurredAt:    toTimestampView(now, &occ, "—"),
				})
			}
			if qCount, qErr := acq.CountActiveQueue(c.Request().Context()); qErr == nil && qCount > 0 {
				hasActive = true
			}
		}

		sortCol, sortDir := parseTableSort(c, "date", sortDirDesc, "date", "event", "series", "release", "quality", "language")
		sortHistoryRows(items, sortCol, sortDir)

		data := view.HistoryPageView{
			ActiveFilter:       filter,
			SortCol:            sortCol,
			SortDir:            sortDir,
			HasActiveDownloads: hasActive,
			Items:              items,
		}
		if IsHTMXPartial(c.Request()) {
			if c.Request().Header.Get("HX-Target") == "activity-history-shell" {
				return Render(c, http.StatusOK, pages.HistoryShellFragment(data))
			}
			return Render(c, http.StatusOK, pages.HistoryContentFragment(data))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Activity — History", "activity", "history")
		return Render(c, http.StatusOK, pages.HistoryPage(meta, data))
	}
}

func handleActivityBlocklistGet(authSvc AuthService, libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		data, err := buildBlocklistPageView(c, acq)
		if err != nil {
			return err
		}

		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, pages.BlocklistContentFragment(data))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Activity — Blocklist", "activity", "blocklist")
		return Render(c, http.StatusOK, pages.BlocklistPage(meta, data))
	}
}

func handleActivityBlocklistDelete(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if err := acq.RemoveBlocklistItem(c.Request().Context(), id); err != nil {
			return redirectWithError(c, "/activity/blocklist", err.Error())
		}

		const msg = "Removed release from blocklist."
		if IsHTMXPartial(c.Request()) {
			data, bErr := buildBlocklistPageView(c, acq)
			if bErr != nil {
				return bErr
			}
			return Render(c, http.StatusOK, pages.BlocklistSwapResponse(data, msg))
		}

		return redirectWithNotice(c, "/activity/blocklist", msg)
	}
}

func buildBlocklistPageView(c echo.Context, acq AcquisitionService) (view.BlocklistPageView, error) {
	now := time.Now()
	var items []view.BlocklistItemView
	if acq != nil {
		rows, err := acq.ListBlocklist(c.Request().Context())
		if err != nil {
			return view.BlocklistPageView{}, err
		}
		for _, r := range rows {
			e := r.Entity
			blk := e.BlockedAt
			items = append(items, view.BlocklistItemView{
				ID:           e.ID.String(),
				SeriesID:     e.SeriesID.String(),
				SeriesTitle:  r.SeriesName,
				ReleaseTitle: e.ReleaseTitle,
				IndexerName:  e.IndexerName,
				Protocol:     string(e.Protocol),
				Reason:       e.Reason,
				BlockedAt:    toTimestampView(now, &blk, "—"),
			})
		}
	}

	sortCol, sortDir := parseTableSort(c, "blocked", sortDirDesc, "blocked", "series", "release", "protocol", "reason")
	sortBlocklistRows(items, sortCol, sortDir)

	return view.BlocklistPageView{
		SortCol: sortCol,
		SortDir: sortDir,
		Items:   items,
	}, nil
}

func buildQueuePageView(c echo.Context, libSvc LibraryService, acq AcquisitionService) (view.QueuePageView, error) {
	if acq == nil {
		return view.QueuePageView{}, nil
	}

	ctx := c.Request().Context()
	rows, err := acq.ListQueue(ctx)
	if err != nil {
		return view.QueuePageView{}, err
	}

	hasActive := false
	items := make([]view.QueueRowView, 0, len(rows))

	for _, r := range rows {
		e := r.Entity
		if isQueueStateActive(e.State) {
			hasActive = true
		}
		items = append(items, mapQueueRow(ctx, r, libSvc))
	}

	sortCol, sortDir := parseTableSort(c, "grabbed", sortDirDesc, "grabbed", "series", "client", "quality", "progress", "state")
	sortQueueRows(items, sortCol, sortDir)

	return view.QueuePageView{
		HasActive: hasActive,
		SortCol:   sortCol,
		SortDir:   sortDir,
		Items:     items,
	}, nil
}

func formatHistoryVerifiedLabel(details map[string]any) string {
	if details == nil {
		return ""
	}
	v, ok := details["verified"].(bool)
	if !ok || !v {
		return ""
	}
	switch n := details["page_count"].(type) {
	case float64:
		if int(n) > 0 {
			return fmt.Sprintf("Verified · %d pages", int(n))
		}
	case int:
		if n > 0 {
			return fmt.Sprintf("Verified · %d pages", n)
		}
	}
	return "Verified"
}

func isQueueStateActive(st trackeddownload.State) bool {
	return st == trackeddownload.StateQueued || st == trackeddownload.StateDownloading || st == trackeddownload.StateCompleted || st == trackeddownload.StateImporting
}

func mapQueueRow(ctx context.Context, r acquisition.QueueItem, libSvc LibraryService) view.QueueRowView {
	e := r.Entity
	pct := max(0, min(100, int(math.Round(e.ProgressPct))))
	progLabel := fmt.Sprintf("%d%%", pct)
	if e.PagesTotal > 0 {
		progLabel = fmt.Sprintf("%d/%d pages (%d%%)", e.PagesDone, e.PagesTotal, pct)
	}

	sizeLabel := "—"
	if e.SizeBytes > 0 {
		sizeLabel = formatByteSize(e.SizeBytes)
	}

	stateStr := string(e.State)
	switch {
	case (e.State == trackeddownload.StateDownloading || e.State == trackeddownload.StateImporting) && isVerifyingStatus(e.StatusMessage):
		stateStr = "verifying"
	case e.State == trackeddownload.StateFailed && isIntegrityFailure(e.StatusMessage):
		stateStr = "check_failed"
	}

	row := view.QueueRowView{
		ID:            e.ID.String(),
		SeriesID:      e.SeriesID.String(),
		SeriesTitle:   r.SeriesName,
		ClientName:    r.ClientName,
		ReleaseTitle:  e.ReleaseTitle,
		Protocol:      string(e.Protocol),
		QualityLabel:  domain.QualityTier(e.QualityTier).Label(),
		State:         stateStr,
		ProgressPct:   pct,
		ProgressLabel: progLabel,
		SizeLabel:     sizeLabel,
		StatusMessage: e.StatusMessage,
		GrabbedAt:     e.GrabbedAt.UTC().Format("2006-01-02 15:04 UTC"),
	}

	if (e.State == trackeddownload.StateImportPending || e.State == trackeddownload.StateFailed) && libSvc != nil {
		if detail, dErr := libSvc.GetSeriesDetail(ctx, e.SeriesID); dErr == nil {
			row.VolumeOptions = buildVolumeSelectOptions(detail.VolumeGroups)
			row.ChapterOptions = buildChapterSelectOptions(detail.VolumeGroups)
		}
	}

	return row
}
