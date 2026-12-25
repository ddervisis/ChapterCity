package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const calendarViewWeek = "week"

func handleCalendarGet(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		viewMode := strings.ToLower(strings.TrimSpace(c.QueryParam("view")))
		if viewMode != calendarViewWeek {
			viewMode = "month"
		}

		nowUTC := time.Now().UTC()
		today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
		focus := today
		if rawDate := strings.TrimSpace(c.QueryParam("date")); rawDate != "" {
			if parsed, err := time.Parse("2006-01-02", rawDate); err == nil {
				focus = parsed.UTC()
			}
		}

		gridStart, gridEnd, heading, prevDate, nextDate := computeCalendarWindow(focus, viewMode)
		entries, err := libSvc.ListCalendarEntries(ctx, gridStart, gridEnd.Add(24*time.Hour-time.Second))
		if err != nil {
			return err
		}

		byDay := make(map[string][]view.CalendarItemView)
		for _, e := range entries {
			key := e.Date.UTC().Format("2006-01-02")
			byDay[key] = append(byDay[key], view.CalendarItemView{
				SeriesID:      e.SeriesID.String(),
				SeriesTitle:   e.SeriesTitle,
				NumberDisplay: e.NumberDisplay,
				ChapterTitle:  e.ChapterTitle,
				Status:        e.Status,
				Estimated:     e.Estimated,
			})
		}

		var days []view.CalendarDayView
		for d := gridStart; !d.After(gridEnd); d = d.AddDate(0, 0, 1) {
			iso := d.Format("2006-01-02")
			days = append(days, view.CalendarDayView{
				DateISO:      iso,
				DayLabel:     d.Format("Mon"),
				DayNumber:    d.Format("2"),
				MonthShort:   d.Format("Jan"),
				IsToday:      d.Equal(today),
				InFocusMonth: viewMode == calendarViewWeek || d.Month() == focus.Month(),
				Items:        byDay[iso],
			})
		}

		otherMode := calendarViewWeek
		if viewMode == calendarViewWeek {
			otherMode = "month"
		}

		data := view.CalendarPageView{
			ViewMode:  viewMode,
			Heading:   heading,
			PrevURL:   fmt.Sprintf("/calendar?view=%s&date=%s", viewMode, prevDate.Format("2006-01-02")),
			TodayURL:  "/calendar?view=" + viewMode,
			NextURL:   fmt.Sprintf("/calendar?view=%s&date=%s", viewMode, nextDate.Format("2006-01-02")),
			SwitchURL: fmt.Sprintf("/calendar?view=%s&date=%s", otherMode, focus.Format("2006-01-02")),
			Days:      days,
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Calendar", "calendar", "")
		return Render(c, http.StatusOK, pages.CalendarPage(meta, data))
	}
}

func computeCalendarWindow(focus time.Time, mode string) (start, end time.Time, heading string, prevDate, nextDate time.Time) {
	if mode == calendarViewWeek {
		// Monday-based 7-day week.
		offset := (int(focus.Weekday()) + 6) % 7
		start = focus.AddDate(0, 0, -offset)
		end = start.AddDate(0, 0, 6)
		heading = fmt.Sprintf("%s – %s", start.Format("Jan 2"), end.Format("Jan 2, 2006"))
		return start, end, heading, start.AddDate(0, 0, -7), start.AddDate(0, 0, 7)
	}

	firstOfMonth := time.Date(focus.Year(), focus.Month(), 1, 0, 0, 0, 0, time.UTC)
	lastOfMonth := firstOfMonth.AddDate(0, 1, -1)
	leadDays := (int(firstOfMonth.Weekday()) + 6) % 7
	trailDays := (7 - ((int(lastOfMonth.Weekday()) + 6) % 7) - 1)
	start = firstOfMonth.AddDate(0, 0, -leadDays)
	end = lastOfMonth.AddDate(0, 0, trailDays)
	heading = firstOfMonth.Format("January 2006")
	return start, end, heading, firstOfMonth.AddDate(0, -1, 0), firstOfMonth.AddDate(0, 1, 0)
}
