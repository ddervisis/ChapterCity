package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleSystemTasksGet(authSvc AuthService, libSvc LibraryService, tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		data, err := buildTasksPageView(c, tasks)
		if err != nil {
			return err
		}

		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, pages.TasksContentFragment(data))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "System — Tasks", "system", "tasks")
		return Render(c, http.StatusOK, pages.TasksPage(meta, data))
	}
}

func handleSystemTaskRunNow(tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if tasks == nil {
			return domain.ErrNotFound
		}

		name := strings.TrimSpace(c.FormValue("task"))
		returnTo := "/system/tasks"
		if rawRet := strings.TrimSpace(c.FormValue("return_to")); rawRet != "" {
			returnTo = sanitizeReturnPath(rawRet)
		}

		_, created, err := tasks.RunTaskNow(c.Request().Context(), name)
		if err != nil {
			if errors.Is(err, domain.ErrInvalidInput) {
				if IsHTMXPartial(c.Request()) {
					c.Response().Header().Set("HX-Reswap", "none")
					return Render(c, http.StatusBadRequest, components.ToastErrorOOB(err.Error()))
				}
				return redirectWithError(c, returnTo, err.Error())
			}
			return err
		}

		label := taskDisplayLabel(name)
		msg := label + " queued."
		if !created {
			msg = label + " is already queued or running."
		}

		if IsHTMXPartial(c.Request()) {
			if c.FormValue("toast_only") == boolTrue {
				c.Response().Header().Set("HX-Reswap", "none")
				return Render(c, http.StatusOK, components.ToastOOB(msg))
			}
			data, vErr := buildTasksPageView(c, tasks)
			if vErr != nil {
				return vErr
			}
			return Render(c, http.StatusOK, pages.TasksSwapResponse(data, msg))
		}

		return redirectWithNotice(c, returnTo, msg)
	}
}

func taskDisplayLabel(name string) string {
	switch name {
	case "RssSync":
		return "RSS Sync"
	case "RefreshSeries":
		return "Update All"
	default:
		return "Task " + name
	}
}

func buildTasksPageView(c echo.Context, tasks TaskQueueService) (view.TasksPageView, error) {
	if tasks == nil {
		return view.TasksPageView{}, nil
	}

	ctx := c.Request().Context()
	schedRows, err := tasks.ListScheduledTasks(ctx)
	if err != nil {
		return view.TasksPageView{}, err
	}
	cmdRows, err := tasks.ListRecentCommands(ctx, 40)
	if err != nil {
		return view.TasksPageView{}, err
	}

	now := time.Now()
	sched := make([]view.ScheduledTaskView, 0, len(schedRows))
	for _, r := range schedRows {
		dur := "—"
		if r.LastDurationMs > 0 {
			dur = (time.Duration(r.LastDurationMs) * time.Millisecond).Round(time.Millisecond).String()
		}
		sched = append(sched, view.ScheduledTaskView{
			Name:            r.Name,
			IntervalLabel:   formatTaskInterval(r.IntervalMinutes),
			LastExecutionAt: toTimestampView(now, r.LastExecutionAt, "Never"),
			LastDuration:    dur,
			NextExecutionAt: toTimestampView(now, r.NextExecutionAt, "Scheduled"),
		})
	}

	cmds := make([]view.CommandRowView, 0, len(cmdRows))
	for _, r := range cmdRows {
		created := r.CreatedAt
		cmds = append(cmds, view.CommandRowView{
			ID:        r.ID.String(),
			Name:      string(r.Name),
			Lane:      string(r.Lane),
			Status:    string(r.Status),
			Message:   r.Message,
			CreatedAt: toTimestampView(now, &created, "—"),
			EndedAt:   toTimestampView(now, r.EndedAt, "—"),
		})
	}

	sortCol, sortDir := parseTableSort(c, "queued", sortDirDesc, "queued", "command", "lane", "status", "message", "ended")
	sortCommandRows(cmds, sortCol, sortDir)

	return view.TasksPageView{
		HasActive:      tasks.HasActiveCommands(ctx),
		SortCol:        sortCol,
		SortDir:        sortDir,
		ScheduledTasks: sched,
		RecentCommands: cmds,
	}, nil
}

func formatTaskInterval(minutes int) string {
	switch {
	case minutes >= 1440 && minutes%1440 == 0:
		d := minutes / 1440
		if d == 1 {
			return "Every 24 hours"
		}
		return fmt.Sprintf("Every %d days", d)
	case minutes >= 60 && minutes%60 == 0:
		return fmt.Sprintf("Every %d hours", minutes/60)
	default:
		return fmt.Sprintf("Every %d min", minutes)
	}
}
