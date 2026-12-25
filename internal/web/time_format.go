package web

import (
	"fmt"
	"math"
	"time"

	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const exactLocalTimeLayout = "Monday, January 2, 2006 15:04:05 MST"

// toTimestampView builds a relative display label + human-readable local-TZ tooltip + sortable Unix timestamp.
func toTimestampView(now time.Time, target *time.Time, emptyLabel string) view.TimestampView {
	if target == nil || target.IsZero() {
		return view.TimestampView{Relative: emptyLabel}
	}
	t := *target
	return view.TimestampView{
		Relative: formatRelativeTime(now, t),
		Exact:    t.In(time.Local).Format(exactLocalTimeLayout),
		ISO:      t.UTC().Format(time.RFC3339),
		Unix:     t.Unix(),
	}
}

// formatRelativeTime renders Sonarr/moment-style relative strings ("a few seconds ago", "in 3 hours", "now").
func formatRelativeTime(now, target time.Time) string {
	delta := target.Sub(now)
	absSec := math.Abs(delta.Seconds())
	if absSec < 5 {
		return "now"
	}

	future := delta > 0
	phrase := relativeDurationPhrase(absSec)
	if future {
		return "in " + phrase
	}
	return phrase + " ago"
}

func relativeDurationPhrase(absSec float64) string {
	const (
		minute = 60.0
		hour   = 3600.0
		day    = 86400.0
		month  = 30.0 * day
		year   = 365.0 * day
	)

	switch {
	case absSec < 45:
		return "a few seconds"
	case absSec < 90:
		return "a minute"
	case absSec < 45*minute:
		return fmt.Sprintf("%d minutes", int(math.Round(absSec/minute)))
	case absSec < 90*minute:
		return "an hour"
	case absSec < 22*hour:
		return fmt.Sprintf("%d hours", int(math.Round(absSec/hour)))
	case absSec < 36*hour:
		return "a day"
	case absSec < 26*day:
		return fmt.Sprintf("%d days", int(math.Round(absSec/day)))
	case absSec < 45*day:
		return "a month"
	case absSec < 345*day:
		return fmt.Sprintf("%d months", int(math.Round(absSec/month)))
	case absSec < 545*day:
		return "a year"
	default:
		return fmt.Sprintf("%d years", int(math.Round(absSec/year)))
	}
}
