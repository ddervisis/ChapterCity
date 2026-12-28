package web

import (
	"context"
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

		page := 1
		if raw := strings.TrimSpace(c.QueryParam("page")); raw != "" {
			if p, err := strconv.Atoi(raw); err == nil && p > 0 {
				page = p
			}
		}

		filter := strings.ToLower(strings.TrimSpace(c.QueryParam("filter")))
		if filter != wantedFilterAll {
			filter = wantedFilterMon
		}
		includeUnmon := filter == wantedFilterAll

		sortCol, sortDir := parseTableSort(c, "released", sortDirDesc, "released", colKeySeries, colKeyChapter, colKeyQuality)

		var (
			items []library.WantedChapterItem
			total int
			err   error
		)
		if tab == wantedTabCutoff {
			items, total, err = libSvc.ListWantedCutoffUnmet(ctx, page, wantedPageSize, includeUnmon, sortCol, sortDir)
		} else {
			items, total, err = libSvc.ListWantedMissing(ctx, page, wantedPageSize, includeUnmon, sortCol, sortDir)
		}
		if err != nil {
			return err
		}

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

		totalPages := max(1, (total+wantedPageSize-1)/wantedPageSize)
		queueCount, _ := libSvc.CountActiveDownloads(ctx)
		data := view.WantedPageView{
			Tab:                tab,
			Filter:             filter,
			SortCol:            sortCol,
			SortDir:            sortDir,
			Page:               page,
			TotalPages:         totalPages,
			TotalCount:         total,
			HasActiveDownloads: wantedHasActive(rows, queueCount),
			Items:              rows,
		}
		if IsHTMXPartial(c.Request()) {
			wantedCount, _ := libSvc.CountMissingMonitored(ctx)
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

func handleWantedSearchPost(libSvc LibraryService, tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		tab := strings.ToLower(strings.TrimSpace(c.FormValue("tab")))
		if tab != wantedTabCutoff {
			tab = wantedTabMissing
		}
		filter := strings.ToLower(strings.TrimSpace(c.FormValue("filter")))
		if filter != wantedFilterAll {
			filter = wantedFilterMon
		}
		returnPath := "/wanted/" + tab + "?filter=" + filter
		if tasks == nil {
			return redirectWithError(c, returnPath, "Task queue unavailable.")
		}

		ctx := c.Request().Context()
		if strings.EqualFold(strings.TrimSpace(c.FormValue("action")), wantedFilterAll) {
			queued, err := enqueueAllWanted(ctx, libSvc, tasks, tab, filter == wantedFilterAll)
			if err != nil {
				return redirectWithError(c, returnPath, err.Error())
			}
			return redirectWithNotice(c, returnPath, fmt.Sprintf("Queued %d automatic chapter search(es).", queued))
		}

		form, err := c.FormParams()
		if err != nil {
			return redirectWithError(c, returnPath, "Invalid selection.")
		}
		queued := enqueueSelectedWanted(ctx, tasks, form["chapter_targets"])
		if queued == 0 {
			return redirectWithNotice(c, returnPath, "No new searches queued (select chapters or searches are already running).")
		}
		return redirectWithNotice(c, returnPath, fmt.Sprintf("Queued %d automatic chapter search(es).", queued))
	}
}

func enqueueAllWanted(ctx context.Context, libSvc LibraryService, tasks TaskQueueService, tab string, includeUnmon bool) (int, error) {
	const batchSize = 200
	queued := 0

	for page := 1; ; page++ {
		var (
			items []library.WantedChapterItem
			total int
			err   error
		)
		if tab == wantedTabCutoff {
			items, total, err = libSvc.ListWantedCutoffUnmet(ctx, page, batchSize, includeUnmon, "released", sortDirDesc)
		} else {
			items, total, err = libSvc.ListWantedMissing(ctx, page, batchSize, includeUnmon, "released", sortDirDesc)
		}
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
