package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/ent/command"
	"github.com/ddervisis/ChapterCity/internal/jobs"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	wantedPageSize   = 50
	wantedTabCutoff  = "cutoff"
	wantedTabMissing = "missing"
	wantedFilterAll  = "all"
	wantedFilterMon  = "monitored"
)

func handleWantedGet(authSvc AuthService, libSvc LibraryService, tab string) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		data, queueCount, err := buildWantedPageView(c, libSvc, tab)
		if err != nil {
			return err
		}

		if IsHTMXPartial(c.Request()) {
			wantedCount, _ := libSvc.CountMissingMonitored(ctx)
			if c.Request().Header.Get("HX-Target") == "wanted-shell" {
				return Render(c, http.StatusOK, pages.WantedShellSwapResponse(data, wantedCount, queueCount))
			}
			return Render(c, http.StatusOK, pages.WantedPollResponse(data, wantedCount, queueCount))
		}

		title := "Wanted — Missing"
		if tab == wantedTabCutoff {
			title = "Wanted — Cutoff Unmet"
		}
		meta := buildPageMeta(c, authSvc, libSvc, title, "wanted", tab)
		return Render(c, http.StatusOK, pages.WantedPage(meta, data))
	}
}

func buildWantedPageView(c echo.Context, libSvc LibraryService, tab string) (view.WantedPageView, int, error) {
	ctx := c.Request().Context()
	page := 1
	if raw := wantedParam(c, "page"); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 {
			page = p
		}
	}

	filter := normalizeWantedFilter(wantedParam(c, "filter"))
	includeUnmon := filter == wantedFilterAll

	libParam := wantedParam(c, "library_id")
	var libFilterID *uuid.UUID
	if libParam != "" {
		if parsed, err := uuid.Parse(libParam); err == nil {
			libFilterID = &parsed
		}
	}

	sortCol, sortDir := parseWantedSort(c)

	returnTo := c.Request().URL.RequestURI()
	if c.Request().Method != http.MethodGet || !strings.HasPrefix(returnTo, "/wanted/") {
		returnTo = wantedReturnPath(tab, filter, libParam)
	}
	tablePrefs := ReadTablePrefs(c.Request(), tableKeyWanted, wantedTableDialogID, returnTo)
	pageSize := tablePrefs.PageSize
	if pageSize <= 0 {
		pageSize = defaultQueuePageSize
	}

	items, total, err := listWantedItems(ctx, libSvc, tab, page, pageSize, includeUnmon, libFilterID, sortCol, sortDir)
	if err != nil {
		return view.WantedPageView{}, 0, err
	}
	totalPages := max(1, (total+pageSize-1)/pageSize)
	if page > totalPages {
		page = totalPages
		items, total, err = listWantedItems(ctx, libSvc, tab, page, pageSize, includeUnmon, libFilterID, sortCol, sortDir)
		if err != nil {
			return view.WantedPageView{}, 0, err
		}
		totalPages = max(1, (total+pageSize-1)/pageSize)
	}
	libs, err := libSvc.ListLibraries(ctx)
	if err != nil {
		return view.WantedPageView{}, 0, err
	}

	rows := mapWantedRows(items)
	queueCount, _ := libSvc.CountActiveDownloads(ctx)

	return view.WantedPageView{
		Tab:                tab,
		Filter:             filter,
		LibraryID:          libParam,
		Libraries:          toLibraryOptions(libs),
		SortCol:            sortCol,
		SortDir:            sortDir,
		Page:               min(page, totalPages),
		TotalPages:         totalPages,
		TotalCount:         total,
		PageSize:           pageSize,
		HasActiveDownloads: wantedHasActive(rows, queueCount),
		TablePrefs:         tablePrefs,
		Items:              rows,
	}, queueCount, nil
}

func listWantedItems(ctx context.Context, libSvc LibraryService, tab string, page, pageSize int, includeUnmon bool, libID *uuid.UUID, sortCol, sortDir string) ([]library.WantedChapterItem, int, error) {
	if tab == wantedTabCutoff {
		return libSvc.ListWantedCutoffUnmet(ctx, page, pageSize, includeUnmon, libID, sortCol, sortDir)
	}
	return libSvc.ListWantedMissing(ctx, page, pageSize, includeUnmon, libID, sortCol, sortDir)
}

func mapWantedRows(items []library.WantedChapterItem) []view.WantedRowView {
	rows := make([]view.WantedRowView, 0, len(items))
	for _, it := range items {
		rel := ""
		if it.ReleasedAt != nil {
			rel = it.ReleasedAt.UTC().Format("2006-01-02")
		}
		rows = append(rows, view.WantedRowView{
			ChapterID:       it.ChapterID.String(),
			SeriesID:        it.SeriesID.String(),
			SeriesTitle:     it.SeriesTitle,
			SeriesMonitored: it.SeriesMonitored,
			LibraryName:     it.LibraryName,
			VolumeDisplay:   it.VolumeDisplay,
			NumberNumeric:   it.NumberNumeric,
			NumberDisplay:   it.NumberDisplay,
			ChapterTitle:    it.ChapterTitle,
			ReleasedAt:      rel,
			CurrentQuality:  it.CurrentQuality,
			CutoffQuality:   it.CutoffQuality,
			DownloadState:   it.DownloadState,
			DownloadLabel:   it.DownloadLabel,
		})
	}
	return rows
}

func wantedHasActive(rows []view.WantedRowView, queueCount int) bool {
	if queueCount > 0 {
		return true
	}
	for _, r := range rows {
		if r.DownloadState != "" {
			return true
		}
	}
	return false
}

func handleWantedSelection(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		params, err := c.FormParams()
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid selection form")
		}
		selectedCount := len(params["chapter_targets"])
		tab := normalizeWantedTab(c.FormValue("tab"))
		filter := normalizeWantedFilter(c.FormValue("filter"))
		page := 1
		if p, pErr := strconv.Atoi(strings.TrimSpace(c.FormValue("page"))); pErr == nil && p > 0 {
			page = p
		}
		hasActive := false
		if libSvc != nil {
			if n, nErr := libSvc.CountActiveDownloads(c.Request().Context()); nErr == nil && n > 0 {
				hasActive = true
			}
		}
		data := view.WantedPageView{
			Tab:                tab,
			Filter:             filter,
			LibraryID:          strings.TrimSpace(c.FormValue("library_id")),
			SortCol:            strings.TrimSpace(c.FormValue("sort")),
			SortDir:            strings.TrimSpace(c.FormValue("dir")),
			Page:               page,
			HasActiveDownloads: hasActive,
		}
		return Render(c, http.StatusOK, pages.WantedSelectionSwapResponse(data, selectedCount))
	}
}

func handleWantedUnmonitorPost(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		tab := normalizeWantedTab(c.FormValue("tab"))
		filter := normalizeWantedFilter(c.FormValue("filter"))
		returnPath := wantedReturnPath(tab, filter, c.FormValue("library_id"))

		form, err := c.FormParams()
		if err != nil {
			return redirectWithError(c, returnPath, "Invalid selection.")
		}
		chapterIDs := extractWantedChapterIDs(form["chapter_targets"])
		updated, err := libSvc.UnmonitorChapters(c.Request().Context(), chapterIDs)
		if err != nil {
			return redirectWithError(c, returnPath, err.Error())
		}

		msg := fmt.Sprintf("Unmonitored %d chapter(s).", updated)
		if updated == 0 {
			msg = "Select at least one chapter to unmonitor."
		}
		if IsHTMXPartial(c.Request()) {
			data, queueCount, bErr := buildWantedPageView(c, libSvc, tab)
			if bErr != nil {
				return bErr
			}
			wantedCount, _ := libSvc.CountMissingMonitored(c.Request().Context())
			return Render(c, http.StatusOK, pages.WantedMutationSwapResponse(data, wantedCount, queueCount, msg))
		}
		return redirectWithNotice(c, returnPath, msg)
	}
}

func handleWantedSearchPost(libSvc LibraryService, tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		tab := normalizeWantedTab(c.FormValue("tab"))
		filter := normalizeWantedFilter(c.FormValue("filter"))
		libParam := strings.TrimSpace(c.FormValue("library_id"))
		returnPath := wantedReturnPath(tab, filter, libParam)
		if tasks == nil {
			return redirectWithError(c, returnPath, "Task queue unavailable.")
		}

		var libFilterID *uuid.UUID
		if libParam != "" {
			if parsed, err := uuid.Parse(libParam); err == nil {
				libFilterID = &parsed
			}
		}

		ctx := c.Request().Context()
		msg, err := runWantedSearchAction(c, libSvc, tasks, tab, filter == wantedFilterAll, libFilterID)
		if err != nil {
			return redirectWithError(c, returnPath, err.Error())
		}

		if IsHTMXPartial(c.Request()) {
			data, queueCount, bErr := buildWantedPageView(c, libSvc, tab)
			if bErr != nil {
				return bErr
			}
			wantedCount, _ := libSvc.CountMissingMonitored(ctx)
			return Render(c, http.StatusOK, pages.WantedMutationSwapResponse(data, wantedCount, queueCount, msg))
		}
		return redirectWithNotice(c, returnPath, msg)
	}
}

func runWantedSearchAction(c echo.Context, libSvc LibraryService, tasks TaskQueueService, tab string, includeUnmon bool, libFilterID *uuid.UUID) (string, error) {
	ctx := c.Request().Context()
	if strings.EqualFold(strings.TrimSpace(c.FormValue("action")), wantedFilterAll) {
		queued, err := enqueueAllWanted(ctx, libSvc, tasks, tab, includeUnmon, libFilterID)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Queued %d automatic chapter search(es).", queued), nil
	}
	form, err := c.FormParams()
	if err != nil {
		return "", errors.New("invalid selection")
	}
	queued := enqueueSelectedWanted(ctx, tasks, form["chapter_targets"])
	if queued == 0 {
		return "No new searches queued (select chapters or searches are already running).", nil
	}
	return fmt.Sprintf("Queued %d automatic chapter search(es).", queued), nil
}

func wantedParam(c echo.Context, name string) string {
	if v := strings.TrimSpace(c.QueryParam(name)); v != "" {
		return v
	}
	return strings.TrimSpace(c.FormValue(name))
}

func parseWantedSort(c echo.Context) (string, string) {
	col := strings.ToLower(wantedParam(c, "sort"))
	switch col {
	case colKeyReleased, colKeySeries, colKeyLibrary, colKeyChapter, sortColTitle, colKeyQuality:
	default:
		col = colKeyReleased
	}
	dir := strings.ToLower(wantedParam(c, "dir"))
	if dir != sortDirAsc && dir != sortDirDesc {
		dir = sortDirDesc
	}
	return col, dir
}

func normalizeWantedTab(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), wantedTabCutoff) {
		return wantedTabCutoff
	}
	return wantedTabMissing
}

func normalizeWantedFilter(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), wantedFilterAll) {
		return wantedFilterAll
	}
	return wantedFilterMon
}

func wantedReturnPath(tab, filter, libID string) string {
	path := "/wanted/" + tab + "?filter=" + filter
	if trimmed := strings.TrimSpace(libID); trimmed != "" {
		path += "&library_id=" + trimmed
	}
	return path
}

func extractWantedChapterIDs(targets []string) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(targets))
	for _, pair := range targets {
		parts := strings.SplitN(strings.TrimSpace(pair), ":", 2)
		if len(parts) != 2 {
			continue
		}
		if chID, err := uuid.Parse(parts[1]); err == nil {
			out = append(out, chID)
		}
	}
	return out
}

func enqueueAllWanted(ctx context.Context, libSvc LibraryService, tasks TaskQueueService, tab string, includeUnmon bool, libID *uuid.UUID) (int, error) {
	const batchSize = 200
	queued := 0

	for page := 1; ; page++ {
		items, total, err := listWantedItems(ctx, libSvc, tab, page, batchSize, includeUnmon, libID, colKeyReleased, sortDirDesc)
		if err != nil {
			return queued, err
		}
		for _, it := range items {
			if enqueueChapterSearchCmd(ctx, tasks, it.SeriesID, it.ChapterID) {
				queued++
			}
		}
		if len(items) == 0 || page*batchSize >= total {
			break
		}
	}
	return queued, nil
}

func enqueueSelectedWanted(ctx context.Context, tasks TaskQueueService, targets []string) int {
	queued := 0
	for _, pair := range targets {
		parts := strings.SplitN(strings.TrimSpace(pair), ":", 2)
		if len(parts) != 2 {
			continue
		}
		serID, sErr := uuid.Parse(parts[0])
		chID, cErr := uuid.Parse(parts[1])
		if sErr != nil || cErr != nil {
			continue
		}
		if enqueueChapterSearchCmd(ctx, tasks, serID, chID) {
			queued++
		}
	}
	return queued
}

func enqueueChapterSearchCmd(ctx context.Context, tasks TaskQueueService, seriesID, chapterID uuid.UUID) bool {
	_, created, err := tasks.Enqueue(ctx, jobs.EnqueueInput{
		Name:     command.NameChapterSearch,
		DedupKey: "search:chapter:" + chapterID.String(),
		Body: map[string]any{
			jsonKeySeriesID: seriesID.String(),
			"chapter_id":    chapterID.String(),
		},
	})
	return err == nil && created
}
