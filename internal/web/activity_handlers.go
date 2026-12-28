package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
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

func handleActivityQueueRemoveDialogGet(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		row, err := loadQueueDialogRow(c, nil, acq)
		if err != nil {
			return err
		}
		return Render(c, http.StatusOK, pages.QueueRemoveDialogBody(row))
	}
}

func handleActivityQueueManualImportDialogGet(libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		row, err := loadQueueDialogRow(c, libSvc, acq)
		if err != nil {
			return err
		}
		return Render(c, http.StatusOK, pages.QueueManualImportDialogBody(row))
	}
}

func loadQueueDialogRow(c echo.Context, libSvc LibraryService, acq AcquisitionService) (view.QueueRowView, error) {
	SetVaryHTMX(c)
	if acq == nil {
		return view.QueueRowView{}, echo.NewHTTPError(http.StatusServiceUnavailable, "acquisition service unavailable")
	}
	id, err := uuid.Parse(strings.TrimSpace(c.Param("id")))
	if err != nil {
		return view.QueueRowView{}, echo.NewHTTPError(http.StatusBadRequest, "invalid queue item id")
	}
	item, err := acq.GetQueueItem(c.Request().Context(), id)
	if err != nil {
		return view.QueueRowView{}, err
	}
	return mapQueueRow(c.Request().Context(), *item, libSvc), nil
}

func handleActivityQueueSelection(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		params, err := c.FormParams()
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid selection form")
		}
		selectedCount := len(params["queue_ids"])
		hasActive := false
		if acq != nil {
			if n, nErr := acq.CountActiveQueue(c.Request().Context()); nErr == nil && n > 0 {
				hasActive = true
			}
		}
		page := 1
		if p, pErr := strconv.Atoi(strings.TrimSpace(c.FormValue("page"))); pErr == nil && p > 0 {
			page = p
		}
		data := view.QueuePageView{
			HasActive: hasActive,
			SortCol:   strings.TrimSpace(c.FormValue("sort")),
			SortDir:   strings.TrimSpace(c.FormValue("dir")),
			Page:      page,
		}
		return Render(c, http.StatusOK, pages.QueueSelectionSwapResponse(data, selectedCount))
	}
}

func handleActivityQueueBulkDelete(libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}
		params, err := c.FormParams()
		if err != nil {
			return redirectWithError(c, "/activity/queue", "Invalid selection form.")
		}
		blocklist := formCheckboxEnabled(c, "blocklist")
		reason := strings.TrimSpace(c.FormValue("reason"))
		removed := 0
		for _, rawID := range params["queue_ids"] {
			id, pErr := uuid.Parse(strings.TrimSpace(rawID))
			if pErr != nil {
				continue
			}
			if blocklist {
				if rErr := acq.RemoveAndBlocklist(c.Request().Context(), id, reason); rErr == nil {
					removed++
				}
			} else {
				if rErr := acq.CancelDownload(c.Request().Context(), id); rErr == nil {
					removed++
				}
			}
		}

		msg := fmt.Sprintf("Removed %d download(s) from queue.", removed)
		if blocklist {
			msg = fmt.Sprintf("Removed and blocklisted %d release(s).", removed)
		}
		if IsHTMXPartial(c.Request()) {
			data, bErr := buildQueuePageView(c, libSvc, acq)
			if bErr != nil {
				return bErr
			}
			queueCount, _ := acq.CountActiveQueue(c.Request().Context())
			return Render(c, http.StatusOK, pages.QueueMutationSwapResponse(data, queueCount, msg))
		}
		return redirectWithNotice(c, "/activity/queue", msg)
	}
}

func handleActivityQueueCancel(libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		blocklist := formCheckboxEnabled(c, "blocklist")
		msg := "Download canceled."
		if blocklist {
			if err := acq.RemoveAndBlocklist(c.Request().Context(), id, c.FormValue("reason")); err != nil {
				return redirectWithError(c, "/activity/queue", err.Error())
			}
			msg = "Download removed and release blocklisted."
		} else {
			if err := acq.CancelDownload(c.Request().Context(), id); err != nil {
				return redirectWithError(c, "/activity/queue", err.Error())
			}
		}

		if IsHTMXPartial(c.Request()) {
			data, bErr := buildQueuePageView(c, libSvc, acq)
			if bErr != nil {
				return bErr
			}
			queueCount, _ := acq.CountActiveQueue(c.Request().Context())
			return Render(c, http.StatusOK, pages.QueueMutationSwapResponse(data, queueCount, msg))
		}

		return redirectWithNotice(c, "/activity/queue", msg)
	}
}

func handleActivityQueueBlocklist(libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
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

		const msg = "Download removed and release blocklisted."
		if IsHTMXPartial(c.Request()) {
			data, bErr := buildQueuePageView(c, libSvc, acq)
			if bErr != nil {
				return bErr
			}
			queueCount, _ := acq.CountActiveQueue(c.Request().Context())
			return Render(c, http.StatusOK, pages.QueueMutationSwapResponse(data, queueCount, msg))
		}

		return redirectWithNotice(c, "/activity/queue", msg)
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
		data, err := buildHistoryPageView(c, acq)
		if err != nil {
			return err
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

func handleSeriesHistoryDialog(libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		id, err := uuid.Parse(strings.TrimSpace(c.Param("id")))
		if err != nil {
			return domain.ErrNotFound
		}

		scope := normalizeSearchScope(c.QueryParam("scope"))
		volID := parseOptionalUUID(c.QueryParam("volume_id"))
		v, err := buildSeriesHistoryDialogView(c.Request().Context(), libSvc, acq, id, scope, volID)
		if err != nil {
			return err
		}
		return Render(c, http.StatusOK, pages.SeriesHistoryDialogBody(v))
	}
}

func buildSeriesHistoryDialogView(
	ctx context.Context,
	libSvc LibraryService,
	acq AcquisitionService,
	seriesID uuid.UUID,
	scope string,
	volID *uuid.UUID,
) (view.SeriesHistoryDialogView, error) {
	heading, emptyMsg := seriesHistoryDialogCopy(ctx, libSvc, seriesID, scope, volID)

	now := time.Now()
	var items []view.HistoryRowView
	if acq != nil {
		rows, hErr := acq.ListSeriesHistory(ctx, seriesID, scope, volID, 100)
		if hErr != nil {
			return view.SeriesHistoryDialogView{}, hErr
		}
		items = make([]view.HistoryRowView, 0, len(rows))
		for _, r := range rows {
			items = append(items, mapHistoryRowView(now, r))
		}
	}

	volStr := ""
	if volID != nil {
		volStr = volID.String()
	}
	return view.SeriesHistoryDialogView{
		SeriesID:     seriesID.String(),
		Scope:        scope,
		VolumeID:     volStr,
		Heading:      heading,
		EmptyMessage: emptyMsg,
		Items:        items,
	}, nil
}

func seriesHistoryDialogCopy(ctx context.Context, libSvc LibraryService, seriesID uuid.UUID, scope string, volID *uuid.UUID) (heading, emptyMsg string) {
	switch {
	case volID != nil:
		heading = "History — Volume"
		if libSvc != nil {
			if detail, err := libSvc.GetSeriesDetail(ctx, seriesID); err == nil {
				for _, g := range detail.VolumeGroups {
					if g.Volume != nil && g.Volume.ID == *volID {
						heading = "History — Volume " + g.Volume.VolumeDisplay
						break
					}
				}
			}
		}
		return heading, "No history events recorded for this section yet."
	case scope == tableKeyChapters:
		return "History — Chapters", "No history events recorded for this section yet."
	case scope == tableKeyVolumes:
		return "History — Volumes", "No history events recorded for this section yet."
	default:
		heading = "History"
		if libSvc != nil {
			if detail, err := libSvc.GetSeriesDetail(ctx, seriesID); err == nil && detail.Series != nil && strings.TrimSpace(detail.Series.TitleCanonical) != "" {
				heading = "History — " + detail.Series.TitleCanonical
			}
		}
		return heading, "No history events recorded for this series yet."
	}
}

func handleActivityHistoryDetailsGet(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "acquisition service unavailable")
		}
		id, err := uuid.Parse(strings.TrimSpace(c.Param("id")))
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid history event id")
		}
		item, err := acq.GetHistoryEvent(c.Request().Context(), id)
		if err != nil {
			return err
		}
		row := mapHistoryRowView(time.Now(), *item)
		row.ReturnSeriesID = strings.TrimSpace(c.QueryParam("series_id"))
		row.ReturnScope = normalizeSearchScope(c.QueryParam("scope"))
		row.ReturnVolumeID = strings.TrimSpace(c.QueryParam("volume_id"))
		return Render(c, http.StatusOK, pages.HistoryDetailsFragment(row))
	}
}

func handleActivityHistoryMarkFailedPost(libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return redirectWithError(c, "/activity/history", "Acquisition service unavailable.")
		}
		id, err := uuid.Parse(strings.TrimSpace(c.Param("id")))
		if err != nil {
			return redirectWithError(c, "/activity/history", "Invalid history event ID.")
		}
		if err := acq.MarkHistoryFailed(c.Request().Context(), id); err != nil {
			return redirectWithError(c, "/activity/history", err.Error())
		}
		const msg = "Marked release as failed and added to Blocklist."
		if IsHTMXPartial(c.Request()) {
			return renderMarkFailedHTMX(c, libSvc, acq, msg)
		}
		return redirectWithNotice(c, "/activity/history", msg)
	}
}

func renderMarkFailedHTMX(c echo.Context, libSvc LibraryService, acq AcquisitionService, msg string) error {
	if seriesID := parseOptionalUUID(c.FormValue("series_id")); seriesID != nil {
		scope := normalizeSearchScope(c.FormValue("scope"))
		volID := parseOptionalUUID(c.FormValue("volume_id"))
		dlg, err := buildSeriesHistoryDialogView(c.Request().Context(), libSvc, acq, *seriesID, scope, volID)
		if err != nil {
			return err
		}
		return Render(c, http.StatusOK, pages.SeriesHistoryMutationResponse(dlg, msg))
	}
	data, err := buildHistoryPageView(c, acq)
	if err != nil {
		return err
	}
	return Render(c, http.StatusOK, pages.HistoryMutationResponse(data, msg))
}

func buildHistoryPageView(c echo.Context, acq AcquisitionService) (view.HistoryPageView, error) {
	ctx := c.Request().Context()
	returnTo := c.Request().URL.RequestURI()
	if !strings.HasPrefix(returnTo, "/activity/history") {
		returnTo = "/activity/history"
	}
	tablePrefs := ReadTablePrefs(c.Request(), tableKeyHistory, historyTableDialogID, returnTo)
	pageSize := tablePrefs.PageSize
	if pageSize <= 0 {
		pageSize = defaultQueuePageSize
	}

	page := 1
	if raw := strings.TrimSpace(c.QueryParam("page")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 {
			page = p
		}
	}

	filter := strings.ToLower(strings.TrimSpace(c.QueryParam("event")))
	sortCol, sortDir := parseTableSort(c, colKeyDate, sortDirDesc, colKeyDate, "event", colKeySeries, colKeyChapter, colKeyRelease, colKeyQuality, colKeyLanguage, colKeyIndexer)

	now := time.Now()
	var (
		items      []view.HistoryRowView
		totalCount int
		hasActive  bool
	)
	if acq != nil {
		rows, total, err := acq.ListHistoryPage(ctx, filter, page, pageSize, sortCol, sortDir)
		if err != nil {
			return view.HistoryPageView{}, err
		}
		totalCount = total
		items = make([]view.HistoryRowView, 0, len(rows))
		for _, r := range rows {
			items = append(items, mapHistoryRowView(now, r))
		}
		if qCount, qErr := acq.CountActiveQueue(ctx); qErr == nil && qCount > 0 {
			hasActive = true
		}
	}

	totalPages := max(1, (totalCount+pageSize-1)/pageSize)
	return view.HistoryPageView{
		ActiveFilter:       filter,
		SortCol:            sortCol,
		SortDir:            sortDir,
		Page:               min(page, totalPages),
		TotalPages:         totalPages,
		TotalCount:         totalCount,
		PageSize:           pageSize,
		HasActiveDownloads: hasActive,
		TablePrefs:         tablePrefs,
		Items:              items,
	}, nil
}

func mapHistoryRowView(now time.Time, r acquisition.HistoryItem) view.HistoryRowView {
	e := r.Entity
	qLabel := e.QualityTier
	if qt, qErr := domain.ParseQualityTier(e.QualityTier); qErr == nil {
		qLabel = qt.Label()
	}
	occ := e.OccurredAt

	return view.HistoryRowView{
		ID:            e.ID.String(),
		SeriesID:      e.SeriesID.String(),
		SeriesTitle:   r.SeriesName,
		EventType:     string(e.EventType),
		TargetLabel:   formatHistoryTargetLabel(r),
		ReleaseTitle:  e.ReleaseTitle,
		SourceName:    e.SourceName,
		QualityLabel:  qLabel,
		Language:      domain.LanguageLabel(e.LanguageCode),
		Protocol:      historyDetailString(e.DetailsJSON, colKeyProtocol),
		ReleaseGroup:  historyDetailString(e.DetailsJSON, "scanlator_group"),
		RelativePath:  historyDetailString(e.DetailsJSON, "relative_path"),
		Message:       historyDetailMessage(e.DetailsJSON),
		VerifiedLabel: formatHistoryVerifiedLabel(e.DetailsJSON),
		OccurredAt:    toTimestampView(now, &occ, "—"),
	}
}

func formatHistoryTargetLabel(r acquisition.HistoryItem) string {
	switch {
	case r.VolumeDisplay != "" && r.ChapterDisplay != "":
		return fmt.Sprintf("Vol. %s · Ch. %s", r.VolumeDisplay, r.ChapterDisplay)
	case r.ChapterDisplay != "":
		return "Ch. " + r.ChapterDisplay
	case r.VolumeDisplay != "":
		return "Vol. " + r.VolumeDisplay
	default:
		return r.Entity.ReleaseTitle
	}
}

func historyDetailString(details map[string]any, key string) string {
	if details == nil {
		return ""
	}
	if s, ok := details[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func historyDetailMessage(details map[string]any) string {
	for _, key := range []string{"message", "error", "reason"} {
		if msg := historyDetailString(details, key); msg != "" {
			return msg
		}
	}
	return ""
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

func handleActivityBlocklistDetailsGet(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "acquisition service unavailable")
		}
		id, err := uuid.Parse(strings.TrimSpace(c.Param("id")))
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid blocklist id")
		}
		row, err := acq.GetBlocklistItem(c.Request().Context(), id)
		if err != nil {
			return err
		}
		return Render(c, http.StatusOK, pages.BlocklistDetailsFragment(mapBlocklistItemView(time.Now(), *row)))
	}
}

func handleActivityBlocklistSelection() echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		params, err := c.FormParams()
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid selection form")
		}
		return Render(c, http.StatusOK, pages.BlocklistRemoveSelectedButton(len(params["blocklist_ids"]), true))
	}
}

func handleActivityBlocklistBulkDelete(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return redirectWithError(c, "/activity/blocklist", "Acquisition service unavailable.")
		}
		params, err := c.FormParams()
		if err != nil {
			return redirectWithError(c, "/activity/blocklist", "Invalid selection.")
		}
		ids := make([]uuid.UUID, 0, len(params["blocklist_ids"]))
		for _, raw := range params["blocklist_ids"] {
			if id, pErr := uuid.Parse(strings.TrimSpace(raw)); pErr == nil {
				ids = append(ids, id)
			}
		}
		removed, err := acq.RemoveBlocklistItems(c.Request().Context(), ids)
		if err != nil {
			return redirectWithError(c, "/activity/blocklist", err.Error())
		}
		msg := fmt.Sprintf("Removed %d release(s) from blocklist.", removed)
		if removed == 0 {
			msg = "Select at least one release to remove."
		}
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

func handleActivityBlocklistClear(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return redirectWithError(c, "/activity/blocklist", "Acquisition service unavailable.")
		}
		removed, err := acq.ClearBlocklist(c.Request().Context())
		if err != nil {
			return redirectWithError(c, "/activity/blocklist", err.Error())
		}
		msg := fmt.Sprintf("Cleared %d release(s) from blocklist.", removed)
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
	returnTo := c.Request().URL.RequestURI()
	if c.Request().Method != http.MethodGet || !strings.HasPrefix(returnTo, "/activity/blocklist") {
		returnTo = "/activity/blocklist"
	}
	tablePrefs := ReadTablePrefs(c.Request(), tableKeyBlocklist, blocklistTableDialogID, returnTo)
	pageSize := tablePrefs.PageSize
	if pageSize <= 0 {
		pageSize = defaultQueuePageSize
	}

	page := 1
	if raw := strings.TrimSpace(c.QueryParam("page")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 {
			page = p
		}
	}

	now := time.Now()
	var items []view.BlocklistItemView
	if acq != nil {
		rows, err := acq.ListBlocklist(c.Request().Context())
		if err != nil {
			return view.BlocklistPageView{}, err
		}
		items = make([]view.BlocklistItemView, 0, len(rows))
		for _, r := range rows {
			items = append(items, mapBlocklistItemView(now, r))
		}
	}

	sortCol, sortDir := parseTableSort(c, colKeyDate, sortDirDesc, colKeyDate, "blocked", colKeySeries, colKeyRelease, colKeyProtocol, colKeyIndexer, colKeyReason)
	sortBlocklistRows(items, sortCol, sortDir)

	totalCount := len(items)
	totalPages := max(1, (totalCount+pageSize-1)/pageSize)
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * pageSize
	end := min(start+pageSize, totalCount)
	paged := items
	if totalCount > 0 {
		paged = items[start:end]
	}

	return view.BlocklistPageView{
		SortCol:    sortCol,
		SortDir:    sortDir,
		Page:       page,
		TotalPages: totalPages,
		TotalCount: totalCount,
		PageSize:   pageSize,
		TablePrefs: tablePrefs,
		Items:      paged,
	}, nil
}

func mapBlocklistItemView(now time.Time, r acquisition.BlocklistRow) view.BlocklistItemView {
	e := r.Entity
	blk := e.BlockedAt
	return view.BlocklistItemView{
		ID:           e.ID.String(),
		SeriesID:     e.SeriesID.String(),
		SeriesTitle:  r.SeriesName,
		ReleaseTitle: e.ReleaseTitle,
		IndexerName:  e.IndexerName,
		Protocol:     string(e.Protocol),
		SourceURL:    e.SourceURL,
		Reason:       e.Reason,
		BlockedAt:    toTimestampView(now, &blk, "—"),
	}
}

func buildQueuePageView(c echo.Context, libSvc LibraryService, acq AcquisitionService) (view.QueuePageView, error) {
	returnTo := c.Request().URL.RequestURI()
	if !strings.HasPrefix(returnTo, "/activity/queue") {
		returnTo = "/activity/queue"
	}
	tablePrefs := ReadTablePrefs(c.Request(), tableKeyQueue, queueTableDialogID, returnTo)
	pageSize := tablePrefs.PageSize
	if pageSize <= 0 {
		pageSize = defaultQueuePageSize
	}

	if acq == nil {
		return view.QueuePageView{Page: 1, TotalPages: 1, PageSize: pageSize, TablePrefs: tablePrefs}, nil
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
		items = append(items, mapQueueRow(ctx, r, nil))
	}

	sortCol, sortDir := parseTableSort(c, "grabbed", sortDirDesc, "grabbed", colKeySeries, colKeyRelease, colKeyProtocol, colKeyIndexer, "client", colKeyQuality, colKeySize, "progress", "state")
	sortQueueRows(items, sortCol, sortDir)

	totalCount := len(items)
	totalPages := max(1, (totalCount+pageSize-1)/pageSize)
	page := 1
	if rawPage := strings.TrimSpace(c.QueryParam("page")); rawPage != "" {
		if parsed, pErr := strconv.Atoi(rawPage); pErr == nil && parsed > 0 {
			page = parsed
		}
	}
	if page > totalPages {
		page = totalPages
	}
	startIdx := (page - 1) * pageSize
	endIdx := min(startIdx+pageSize, totalCount)
	paged := items[startIdx:endIdx]

	return view.QueuePageView{
		HasActive:  hasActive,
		SortCol:    sortCol,
		SortDir:    sortDir,
		Page:       page,
		TotalPages: totalPages,
		TotalCount: totalCount,
		PageSize:   pageSize,
		TablePrefs: tablePrefs,
		Items:      paged,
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
		stateStr = queueStateVerifying
	case e.State == trackeddownload.StateFailed && isIntegrityFailure(e.StatusMessage):
		stateStr = "check_failed"
	}

	row := view.QueueRowView{
		ID:            e.ID.String(),
		SeriesID:      e.SeriesID.String(),
		SeriesTitle:   r.SeriesName,
		ClientName:    r.ClientName,
		IndexerName:   r.IndexerName,
		ReleaseTitle:  e.ReleaseTitle,
		Protocol:      string(e.Protocol),
		QualityLabel:  domain.QualityTier(e.QualityTier).Label(),
		State:         stateStr,
		ProgressPct:   pct,
		ProgressLabel: progLabel,
		SizeBytes:     e.SizeBytes,
		SizeLabel:     sizeLabel,
		StatusMessage: e.StatusMessage,
		GrabbedAt:     e.GrabbedAt.UTC().Format("2006-01-02 15:04 UTC"),
		GrabbedAtUnix: e.GrabbedAt.UnixNano(),
	}

	if (e.State == trackeddownload.StateImportPending || e.State == trackeddownload.StateFailed) && libSvc != nil {
		if detail, dErr := libSvc.GetSeriesDetail(ctx, e.SeriesID); dErr == nil {
			row.VolumeOptions = buildVolumeSelectOptions(detail.VolumeGroups)
			row.ChapterOptions = buildChapterSelectOptions(detail.VolumeGroups)
		}
	}

	return row
}
