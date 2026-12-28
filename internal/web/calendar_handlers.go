package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	calendarViewMonth     = "month"
	calendarViewWeek      = "week"
	calendarViewForecast  = "forecast"
	calendarViewDay       = "day"
	calendarViewAgenda    = "agenda"
	calendarFilterMon     = "monitored"
	calendarFilterAll     = "all"
	calendarFirstMonday   = "monday"
	calendarFirstSunday   = "sunday"
	calendarPrefsCookie   = "chaptercity_calendar_prefs"
	calendarCookieMaxAge  = 365 * 24 * 60 * 60
	calendarAgendaHorizon = 90
)

func handleCalendarGet(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		data, err := buildCalendarPageView(c, libSvc)
		if err != nil {
			return err
		}

		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, pages.CalendarShell(data))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Calendar", "calendar", "")
		return Render(c, http.StatusOK, pages.CalendarPage(meta, data))
	}
}

func handleCalendarPrefsPost(cfg *config.Config) echo.HandlerFunc {
	return func(c echo.Context) error {
		collapse := formCheckboxEnabled(c, "collapse_multiple")
		firstDay := normalizeCalendarFirstDay(c.FormValue("first_day_of_week"))
		returnTo := sanitizeReturnPath(c.FormValue("return_to"))
		if !strings.HasPrefix(returnTo, "/calendar") {
			returnTo = "/calendar"
		}

		val := "collapse=0&first=" + firstDay
		if collapse {
			val = "collapse=1&first=" + firstDay
		}
		http.SetCookie(c.Response(), &http.Cookie{ //nolint:gosec // local dev runs over plain HTTP; Secure is enforced when not dev or over HTTPS.
			Name:     calendarPrefsCookie,
			Value:    url.QueryEscape(val),
			Path:     "/",
			MaxAge:   calendarCookieMaxAge,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   !cfg.IsDev() && isHTTPSRequest(c.Request()),
		})
		return c.Redirect(http.StatusSeeOther, returnTo)
	}
}

func handleCalendarSearchMissingPost(libSvc LibraryService, tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		returnTo := sanitizeReturnPath(c.FormValue("return_to"))
		if !strings.HasPrefix(returnTo, "/calendar") {
			returnTo = "/calendar"
		}
		if tasks == nil {
			return redirectWithError(c, returnTo, "Task queue unavailable.")
		}

		nowUTC := time.Now().UTC()
		today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
		from := today.AddDate(0, 0, -30)
		to := today
		if parsed, err := time.Parse("2006-01-02", strings.TrimSpace(c.FormValue("from"))); err == nil {
			from = parsed.UTC()
		}
		if parsed, err := time.Parse("2006-01-02", strings.TrimSpace(c.FormValue("to"))); err == nil {
			to = parsed.UTC()
		}

		entries, err := libSvc.ListCalendarEntries(c.Request().Context(), from, to.Add(24*time.Hour-time.Second))
		if err != nil {
			return redirectWithError(c, returnTo, err.Error())
		}

		queued := 0
		for _, e := range entries {
			if e.Status != wantedTabMissing || !e.Monitored || e.ChapterID == uuid.Nil {
				continue
			}
			if enqueueChapterSearchCmd(c.Request().Context(), tasks, e.SeriesID, e.ChapterID) {
				queued++
			}
		}

		msg := fmt.Sprintf("Queued %d automatic chapter search(es) for missing releases.", queued)
		if queued == 0 {
			msg = "No missing monitored chapters in this calendar range."
		}
		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, components.ToastOOB(msg))
		}
		return redirectWithNotice(c, returnTo, msg)
	}
}

func handleCalendarICalGet(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		includeUnmon := strings.EqualFold(strings.TrimSpace(c.QueryParam("unmonitored")), "true") ||
			strings.EqualFold(strings.TrimSpace(c.QueryParam("filter")), calendarFilterAll)
		pastDays := parseClampedInt(c.QueryParam("pastDays"), 7, 0, 365)
		futureDays := parseClampedInt(c.QueryParam("futureDays"), 28, 1, 365)

		nowUTC := time.Now().UTC()
		today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
		from := today.AddDate(0, 0, -pastDays)
		to := today.AddDate(0, 0, futureDays)

		entries, err := libSvc.ListCalendarEntries(c.Request().Context(), from, to.Add(24*time.Hour-time.Second))
		if err != nil {
			return err
		}
		if !includeUnmon {
			entries = filterCalendarEntries(entries, calendarFilterMon)
		}

		var sb strings.Builder
		sb.WriteString("BEGIN:VCALENDAR\r\n")
		sb.WriteString("VERSION:2.0\r\n")
		sb.WriteString("PRODID:-//Chapter City//Release Calendar//EN\r\n")
		sb.WriteString("CALSCALE:GREGORIAN\r\n")
		sb.WriteString("X-WR-CALNAME:Chapter City Releases\r\n")

		stamp := nowUTC.Format("20060102T150405Z")
		for _, e := range entries {
			day := e.Date.UTC()
			startDay := day.Format("20060102")
			endDay := day.AddDate(0, 0, 1).Format("20060102")
			uid := fmt.Sprintf("%s-%s-%s@chaptercity", e.SeriesID.String(), strings.ReplaceAll(e.NumberDisplay, " ", ""), startDay)
			summary := e.SeriesTitle + " — " + e.NumberDisplay
			if e.Estimated {
				summary += " (Est.)"
			}
			desc := "Status: " + e.Status
			if e.ChapterTitle != "" {
				desc = e.ChapterTitle + " (" + desc + ")"
			}

			sb.WriteString("BEGIN:VEVENT\r\n")
			sb.WriteString("UID:" + escapeICalText(uid) + "\r\n")
			sb.WriteString("DTSTAMP:" + stamp + "\r\n")
			sb.WriteString("DTSTART;VALUE=DATE:" + startDay + "\r\n")
			sb.WriteString("DTEND;VALUE=DATE:" + endDay + "\r\n")
			sb.WriteString("SUMMARY:" + escapeICalText(summary) + "\r\n")
			sb.WriteString("DESCRIPTION:" + escapeICalText(desc) + "\r\n")
			sb.WriteString("END:VEVENT\r\n")
		}
		sb.WriteString("END:VCALENDAR\r\n")

		c.Response().Header().Set("Content-Disposition", `inline; filename="chaptercity-calendar.ics"`)
		return c.Blob(http.StatusOK, "text/calendar; charset=utf-8", []byte(sb.String()))
	}
}

func handleCalendarICalURLGet() echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		includeUnmon := strings.EqualFold(strings.TrimSpace(c.QueryParam("unmonitored")), "true")
		pastDays := parseClampedInt(c.QueryParam("pastDays"), 7, 0, 365)
		futureDays := parseClampedInt(c.QueryParam("futureDays"), 28, 1, 365)
		feedURL, webcalURL := buildCalendarICalURLs(c, pastDays, futureDays, includeUnmon)
		return Render(c, http.StatusOK, pages.CalendarICalURLBox(feedURL, webcalURL))
	}
}

func buildCalendarICalURLs(c echo.Context, pastDays, futureDays int, includeUnmon bool) (feedURL, webcalURL string) {
	params := [][2]string{
		{"pastDays", strconv.Itoa(pastDays)},
		{"futureDays", strconv.Itoa(futureDays)},
	}
	if includeUnmon {
		params = append(params, [2]string{"unmonitored", "true"})
	}
	relPath := view.QueryURL("/calendar.ics", params)
	host := strings.TrimSpace(c.Request().Host)
	if host == "" {
		return relPath, relPath
	}
	scheme := "http"
	if isHTTPSRequest(c.Request()) {
		scheme = "https"
	}
	return scheme + "://" + host + relPath, "webcal://" + host + relPath
}

func parseClampedInt(raw string, fallback, minVal, maxVal int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return max(minVal, min(maxVal, n))
}

func buildCalendarPageView(c echo.Context, libSvc LibraryService) (view.CalendarPageView, error) {
	ctx := c.Request().Context()
	viewMode := normalizeCalendarView(c.QueryParam("view"))
	filter := normalizeCalendarFilter(c.QueryParam("filter"))

	returnTo := c.Request().URL.RequestURI()
	if !strings.HasPrefix(returnTo, "/calendar") {
		returnTo = "/calendar"
	}
	prefs := readCalendarPrefs(c.Request(), returnTo)

	nowUTC := time.Now().UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	focus := today
	if rawDate := strings.TrimSpace(c.QueryParam("date")); rawDate != "" {
		if parsed, err := time.Parse("2006-01-02", rawDate); err == nil {
			focus = parsed.UTC()
		}
	}

	gridStart, gridEnd, heading, prevDate, nextDate := computeCalendarWindow(focus, viewMode, prefs.FirstDayOfWeek)
	entries, err := libSvc.ListCalendarEntries(ctx, gridStart, gridEnd.Add(24*time.Hour-time.Second))
	if err != nil {
		return view.CalendarPageView{}, err
	}
	entries = filterCalendarEntries(entries, filter)

	missingCount := 0
	for _, e := range entries {
		if e.Status == wantedTabMissing && e.Monitored && e.ChapterID != uuid.Nil {
			missingCount++
		}
	}

	byDay := groupCalendarEntriesByDay(entries, prefs.CollapseMultiple)

	var (
		days       []view.CalendarDayView
		agendaRows []view.CalendarAgendaRowView
	)
	if viewMode == calendarViewAgenda {
		agendaRows = buildCalendarAgendaRows(entries, prefs.CollapseMultiple)
	} else {
		for d := gridStart; !d.After(gridEnd); d = d.AddDate(0, 0, 1) {
			iso := d.Format("2006-01-02")
			days = append(days, view.CalendarDayView{
				DateISO:      iso,
				ColumnHeader: formatCalendarColumnHeader(d, today, viewMode),
				DayLabel:     d.Format("Mon"),
				DayNumber:    d.Format("2"),
				MonthShort:   d.Format("Jan"),
				IsToday:      d.Equal(today),
				InFocusMonth: viewMode != calendarViewMonth || d.Month() == focus.Month(),
				Items:        byDay[iso],
			})
		}
	}

	focusISO := focus.Format("2006-01-02")
	icalURL, _ := buildCalendarICalURLs(c, 7, 28, filter == calendarFilterAll)

	return view.CalendarPageView{
		ViewMode:       viewMode,
		Filter:         filter,
		Heading:        heading,
		FocusDateISO:   focusISO,
		WindowFromISO:  gridStart.Format("2006-01-02"),
		WindowToISO:    gridEnd.Format("2006-01-02"),
		PrevURL:        calendarURL(viewMode, filter, prevDate.Format("2006-01-02")),
		TodayURL:       calendarURL(viewMode, filter, ""),
		NextURL:        calendarURL(viewMode, filter, nextDate.Format("2006-01-02")),
		MonthURL:       calendarURL(calendarViewMonth, filter, focusISO),
		WeekURL:        calendarURL(calendarViewWeek, filter, focusISO),
		ForecastURL:    calendarURL(calendarViewForecast, filter, focusISO),
		DayURL:         calendarURL(calendarViewDay, filter, focusISO),
		AgendaURL:      calendarURL(calendarViewAgenda, filter, focusISO),
		ICalURL:        icalURL,
		WeekdayHeaders: calendarWeekdayHeaders(prefs.FirstDayOfWeek),
		MissingCount:   missingCount,
		Prefs:          prefs,
		Days:           days,
		AgendaRows:     agendaRows,
	}, nil
}

func computeCalendarWindow(focus time.Time, mode, firstDay string) (start, end time.Time, heading string, prevDate, nextDate time.Time) {
	switch mode {
	case calendarViewWeek:
		offset := weekdayOffset(focus.Weekday(), firstDay)
		start = focus.AddDate(0, 0, -offset)
		end = start.AddDate(0, 0, 6)
		heading = fmt.Sprintf("%s — %s", start.Format("Jan 2 2006"), end.Format("Jan 2 2006"))
		return start, end, heading, start.AddDate(0, 0, -7), start.AddDate(0, 0, 7)
	case calendarViewForecast:
		start = focus.AddDate(0, 0, -1)
		end = start.AddDate(0, 0, 6)
		heading = fmt.Sprintf("%s — %s", start.Format("Jan 2 2006"), end.Format("Jan 2 2006"))
		return start, end, heading, focus.AddDate(0, 0, -7), focus.AddDate(0, 0, 7)
	case calendarViewDay:
		start = focus
		end = focus
		heading = focus.Format("Monday, January 2 2006")
		return start, end, heading, focus.AddDate(0, 0, -1), focus.AddDate(0, 0, 1)
	case calendarViewAgenda:
		start = focus
		end = focus.AddDate(0, 0, calendarAgendaHorizon)
		return start, end, "Agenda", focus.AddDate(0, -1, 0), focus.AddDate(0, 1, 0)
	default: // month
		firstOfMonth := time.Date(focus.Year(), focus.Month(), 1, 0, 0, 0, 0, time.UTC)
		lastOfMonth := firstOfMonth.AddDate(0, 1, -1)
		leadDays := weekdayOffset(firstOfMonth.Weekday(), firstDay)
		trailDays := 6 - weekdayOffset(lastOfMonth.Weekday(), firstDay)
		start = firstOfMonth.AddDate(0, 0, -leadDays)
		end = lastOfMonth.AddDate(0, 0, trailDays)
		heading = firstOfMonth.Format("January 2006")
		return start, end, heading, firstOfMonth.AddDate(0, -1, 0), firstOfMonth.AddDate(0, 1, 0)
	}
}

func weekdayOffset(wd time.Weekday, firstDay string) int {
	if firstDay == calendarFirstSunday {
		return int(wd)
	}
	return (int(wd) + 6) % 7
}

func calendarWeekdayHeaders(firstDay string) []string {
	if firstDay == calendarFirstSunday {
		return []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	}
	return []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}
}

func formatCalendarColumnHeader(d, today time.Time, mode string) string {
	switch mode {
	case calendarViewWeek:
		return d.Format("Mon 02/01")
	case calendarViewForecast:
		switch {
		case d.Equal(today.AddDate(0, 0, -1)):
			return "Yesterday"
		case d.Equal(today):
			return "Today"
		case d.Equal(today.AddDate(0, 0, 1)):
			return "Tomorrow"
		default:
			return d.Format("Monday")
		}
	case calendarViewDay:
		return d.Format("Monday")
	default:
		return d.Format("Mon")
	}
}

func filterCalendarEntries(entries []library.CalendarEntry, filter string) []library.CalendarEntry {
	if filter == calendarFilterAll {
		return entries
	}
	out := make([]library.CalendarEntry, 0, len(entries))
	for _, e := range entries {
		if e.Monitored {
			out = append(out, e)
		}
	}
	return out
}

func groupCalendarEntriesByDay(entries []library.CalendarEntry, collapse bool) map[string][]view.CalendarItemView {
	byDay := make(map[string][]view.CalendarItemView)
	if !collapse {
		for _, e := range entries {
			key := e.Date.UTC().Format("2006-01-02")
			byDay[key] = append(byDay[key], toCalendarItemView(e))
		}
		return byDay
	}

	type daySeriesKey struct {
		day      string
		seriesID string
	}
	grouped := make(map[daySeriesKey][]library.CalendarEntry)
	var order []daySeriesKey
	for _, e := range entries {
		k := daySeriesKey{day: e.Date.UTC().Format("2006-01-02"), seriesID: e.SeriesID.String()}
		if _, exists := grouped[k]; !exists {
			order = append(order, k)
		}
		grouped[k] = append(grouped[k], e)
	}

	for _, k := range order {
		group := grouped[k]
		if len(group) == 1 {
			byDay[k.day] = append(byDay[k.day], toCalendarItemView(group[0]))
			continue
		}
		byDay[k.day] = append(byDay[k.day], collapseCalendarGroup(group))
	}
	return byDay
}

func buildCalendarAgendaRows(entries []library.CalendarEntry, collapse bool) []view.CalendarAgendaRowView {
	if len(entries) == 0 {
		return nil
	}
	byDay := groupCalendarEntriesByDay(entries, collapse)
	seen := make(map[string]bool)
	var rows []view.CalendarAgendaRowView
	for _, e := range entries {
		iso := e.Date.UTC().Format("2006-01-02")
		if seen[iso] {
			continue
		}
		seen[iso] = true
		label := e.Date.UTC().Format("Monday, January 2 2006")
		for _, it := range byDay[iso] {
			rows = append(rows, view.CalendarAgendaRowView{
				DateISO:       iso,
				DateLabel:     label,
				SeriesID:      it.SeriesID,
				SeriesTitle:   it.SeriesTitle,
				NumberDisplay: it.NumberDisplay,
				ChapterTitle:  it.ChapterTitle,
				Status:        it.Status,
				Estimated:     it.Estimated,
			})
		}
	}
	return rows
}

func toCalendarItemView(e library.CalendarEntry) view.CalendarItemView {
	return view.CalendarItemView{
		SeriesID:      e.SeriesID.String(),
		SeriesTitle:   e.SeriesTitle,
		NumberDisplay: e.NumberDisplay,
		ChapterTitle:  e.ChapterTitle,
		Status:        e.Status,
		Estimated:     e.Estimated,
		Count:         1,
	}
}

func collapseCalendarGroup(group []library.CalendarEntry) view.CalendarItemView {
	first := group[0]
	last := group[len(group)-1]
	bestStatus := first.Status
	allEstimated := first.Estimated
	for _, e := range group[1:] {
		if calendarStatusPriority(e.Status) > calendarStatusPriority(bestStatus) {
			bestStatus = e.Status
		}
		if !e.Estimated {
			allEstimated = false
		}
	}

	label := fmt.Sprintf("%s – %s (%d releases)", first.NumberDisplay, last.NumberDisplay, len(group))
	if first.NumberDisplay == last.NumberDisplay {
		label = fmt.Sprintf("%s (%d releases)", first.NumberDisplay, len(group))
	}
	return view.CalendarItemView{
		SeriesID:      first.SeriesID.String(),
		SeriesTitle:   first.SeriesTitle,
		NumberDisplay: label,
		Status:        bestStatus,
		Estimated:     allEstimated,
		Count:         len(group),
	}
}

func calendarStatusPriority(st string) int {
	switch st {
	case wantedTabMissing:
		return 4
	case "upcoming":
		return 3
	case "owned":
		return 2
	default:
		return 1
	}
}

func readCalendarPrefs(r *http.Request, returnTo string) view.CalendarPrefsView {
	prefs := view.CalendarPrefsView{
		CollapseMultiple: true,
		FirstDayOfWeek:   calendarFirstMonday,
		ReturnTo:         returnTo,
	}
	ck, err := r.Cookie(calendarPrefsCookie)
	if err != nil || ck.Value == "" {
		return prefs
	}
	decoded, err := url.QueryUnescape(ck.Value)
	if err != nil {
		return prefs
	}
	vals, err := url.ParseQuery(decoded)
	if err != nil {
		return prefs
	}
	if v := vals.Get("collapse"); v == "0" {
		prefs.CollapseMultiple = false
	} else if v == "1" {
		prefs.CollapseMultiple = true
	}
	prefs.FirstDayOfWeek = normalizeCalendarFirstDay(vals.Get("first"))
	return prefs
}

func normalizeCalendarView(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case calendarViewWeek:
		return calendarViewWeek
	case calendarViewForecast:
		return calendarViewForecast
	case calendarViewDay:
		return calendarViewDay
	case calendarViewAgenda:
		return calendarViewAgenda
	default:
		return calendarViewMonth
	}
}

func normalizeCalendarFilter(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), calendarFilterAll) {
		return calendarFilterAll
	}
	return calendarFilterMon
}

func normalizeCalendarFirstDay(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), calendarFirstSunday) {
		return calendarFirstSunday
	}
	return calendarFirstMonday
}

func calendarURL(viewMode, filter, dateISO string) string {
	params := [][2]string{{"view", viewMode}}
	if filter == calendarFilterAll {
		params = append(params, [2]string{"filter", calendarFilterAll})
	}
	if dateISO != "" {
		params = append(params, [2]string{colKeyDate, dateISO})
	}
	return view.QueryURL("/calendar", params)
}

func escapeICalText(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, ";", `\;`)
	s = strings.ReplaceAll(s, ",", `\,`)
	s = strings.ReplaceAll(s, "\r\n", `\n`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}
