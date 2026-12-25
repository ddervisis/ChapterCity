package web

import (
	"cmp"
	"net/url"
	"slices"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	sortDirAsc     = "asc"
	sortDirDesc    = "desc"
	colKeyChapter  = "chapter"
	colKeyLanguage = "language"
	colKeyQuality  = "quality"
	colKeyGroup    = "group"
	colKeySeries   = "series"
	colKeyScore    = "score"
)

// parseChapterTableSort parses the Chapter table's allowed sort columns with default chapter asc.
func parseChapterTableSort(c echo.Context) (col, dir string) {
	return parseTableSort(c, colKeyChapter, sortDirAsc, colKeyChapter, "source", "released", "pages", "size", colKeyLanguage, colKeyGroup, colKeyScore, jsonKeyStatus)
}

// parseTableSort extracts and validates ?sort=<col>&dir=<asc|desc> against an allowlist,
// falling back to HTMX's HX-Current-URL query parameters for POST/OOB swaps.
func parseTableSort(c echo.Context, defaultCol, defaultDir string, allowed ...string) (col, dir string) {
	rawCol := strings.ToLower(strings.TrimSpace(c.QueryParam("sort")))
	rawDir := strings.ToLower(strings.TrimSpace(c.QueryParam("dir")))

	if rawCol == "" && rawDir == "" {
		if curURL := strings.TrimSpace(c.Request().Header.Get("HX-Current-URL")); curURL != "" {
			if parsed, err := url.Parse(curURL); err == nil {
				q := parsed.Query()
				rawCol = strings.ToLower(strings.TrimSpace(q.Get("sort")))
				rawDir = strings.ToLower(strings.TrimSpace(q.Get("dir")))
			}
		}
	}

	col = rawCol
	if !slices.Contains(allowed, col) {
		col = defaultCol
	}

	dir = rawDir
	if dir != sortDirAsc && dir != sortDirDesc {
		dir = defaultDir
	}

	return col, dir
}

func applySortDir(order int, dir string) int {
	if dir == sortDirDesc {
		return -order
	}
	return order
}

func cmpFold(a, b string) int {
	return cmp.Compare(strings.ToLower(a), strings.ToLower(b))
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// sortSeriesCards orders Series Index cards/rows for table header sorting.
func sortSeriesCards(items []view.SeriesCardView, col, dir string) {
	slices.SortStableFunc(items, func(a, b view.SeriesCardView) int {
		var order int
		switch col {
		case "library":
			order = cmpFold(a.LibraryName, b.LibraryName)
		case "format":
			order = cmpFold(a.MediaType, b.MediaType)
		case jsonKeyStatus:
			order = cmpFold(a.PublicationStatus, b.PublicationStatus)
		case "monitored":
			order = cmpBool(a.Monitored, b.Monitored)
		case "chapters":
			order = cmp.Compare(a.OwnedChapters, b.OwnedChapters)
			if order == 0 {
				order = cmp.Compare(a.TotalChapters, b.TotalChapters)
			}
		case "title":
			order = cmpFold(a.TitleCanonical, b.TitleCanonical)
		default:
			return 0
		}
		if order == 0 {
			return cmpFold(a.TitleCanonical, b.TitleCanonical)
		}
		return applySortDir(order, dir)
	})
}

// sortVolumeGroupChapters sorts chapters inside each VolumeGroupCard by the active column.
func sortVolumeGroupChapters(groups []view.VolumeGroupView, col, dir string) {
	for i := range groups {
		slices.SortStableFunc(groups[i].Chapters, func(a, b view.ChapterRowView) int {
			var order int
			switch col {
			case "source":
				order = cmpFold(a.Source, b.Source)
			case "released":
				order = cmp.Compare(a.ReleasedAt, b.ReleasedAt)
			case "pages":
				order = cmp.Compare(a.PageCount, b.PageCount)
			case "size":
				order = cmp.Compare(a.SizeBytes, b.SizeBytes)
			case colKeyLanguage:
				order = cmpFold(a.Language, b.Language)
			case colKeyGroup:
				order = cmpFold(a.Group, b.Group)
			case colKeyScore:
				if a.HasScore != b.HasScore {
					if a.HasScore {
						return -1
					}
					return 1
				}
				order = cmp.Compare(a.Score, b.Score)
			case jsonKeyStatus:
				order = cmp.Compare(chapterStatusRank(a), chapterStatusRank(b))
			default: // "chapter"
				order = cmp.Compare(a.NumberNumeric, b.NumberNumeric)
			}
			if order == 0 {
				return cmp.Compare(a.NumberNumeric, b.NumberNumeric)
			}
			return applySortDir(order, dir)
		})
	}
}

func chapterStatusRank(ch view.ChapterRowView) int {
	switch {
	case ch.DownloadState != "":
		return 3
	case ch.Owned:
		return 2
	case ch.Monitored:
		return 1
	default:
		return 0
	}
}

// sortMediaFileRows sorts MediaFile rows in the Series Detail Files tab.
func sortMediaFileRows(rows []view.MediaFileRowView, col, dir string) {
	slices.SortStableFunc(rows, func(a, b view.MediaFileRowView) int {
		var order int
		switch col {
		case "target":
			order = cmpFold(a.CurrentLabel, b.CurrentLabel)
		case colKeyGroup:
			order = cmpFold(a.ScanlatorGroup, b.ScanlatorGroup)
		case colKeyQuality:
			order = cmpFold(a.QualityLabel, b.QualityLabel)
		case colKeyLanguage:
			order = cmpFold(a.LanguageLabel, b.LanguageLabel)
		case "size":
			order = cmp.Compare(a.SizeBytes, b.SizeBytes)
		case "confidence":
			order = cmp.Compare(a.Confidence, b.Confidence)
		default: // "path"
			order = cmpFold(a.RelativePath, b.RelativePath)
		}
		if order == 0 {
			return cmpFold(a.RelativePath, b.RelativePath)
		}
		return applySortDir(order, dir)
	})
}

// sortQueueRows sorts active queue items in Activity -> Queue.
func sortQueueRows(rows []view.QueueRowView, col, dir string) {
	slices.SortStableFunc(rows, func(a, b view.QueueRowView) int {
		var order int
		switch col {
		case colKeySeries:
			order = cmpFold(a.SeriesTitle, b.SeriesTitle)
			if order == 0 {
				order = cmpFold(a.ReleaseTitle, b.ReleaseTitle)
			}
		case "client":
			order = cmpFold(a.ClientName, b.ClientName)
			if order == 0 {
				order = cmpFold(a.Protocol, b.Protocol)
			}
		case colKeyQuality:
			order = cmpFold(a.QualityLabel, b.QualityLabel)
		case "progress":
			order = cmp.Compare(a.ProgressPct, b.ProgressPct)
		case "state":
			order = cmpFold(a.State, b.State)
		default: // "grabbed"
			order = cmp.Compare(a.GrabbedAt, b.GrabbedAt)
		}
		return applySortDir(order, dir)
	})
}

// sortHistoryRows sorts audit entries in Activity -> History.
func sortHistoryRows(rows []view.HistoryRowView, col, dir string) {
	slices.SortStableFunc(rows, func(a, b view.HistoryRowView) int {
		var order int
		switch col {
		case "event":
			order = cmpFold(a.EventType, b.EventType)
		case colKeySeries:
			order = cmpFold(a.SeriesTitle, b.SeriesTitle)
		case "release":
			order = cmpFold(a.ReleaseTitle, b.ReleaseTitle)
		case colKeyQuality:
			order = cmpFold(a.QualityLabel, b.QualityLabel)
		case colKeyLanguage:
			order = cmpFold(a.Language, b.Language)
		default: // "date"
			order = cmp.Compare(a.OccurredAt.Unix, b.OccurredAt.Unix)
		}
		return applySortDir(order, dir)
	})
}

// sortBlocklistRows sorts blocked releases in Activity -> Blocklist.
func sortBlocklistRows(rows []view.BlocklistItemView, col, dir string) {
	slices.SortStableFunc(rows, func(a, b view.BlocklistItemView) int {
		var order int
		switch col {
		case colKeySeries:
			order = cmpFold(a.SeriesTitle, b.SeriesTitle)
		case "release":
			order = cmpFold(a.ReleaseTitle, b.ReleaseTitle)
		case "protocol":
			order = cmpFold(a.Protocol, b.Protocol)
			if order == 0 {
				order = cmpFold(a.IndexerName, b.IndexerName)
			}
		case "reason":
			order = cmpFold(a.Reason, b.Reason)
		default: // "blocked"
			order = cmp.Compare(a.BlockedAt.Unix, b.BlockedAt.Unix)
		}
		return applySortDir(order, dir)
	})
}

// sortCommandRows sorts recent command history in System -> Tasks.
func sortCommandRows(rows []view.CommandRowView, col, dir string) {
	slices.SortStableFunc(rows, func(a, b view.CommandRowView) int {
		var order int
		switch col {
		case "command":
			order = cmpFold(a.Name, b.Name)
		case "lane":
			order = cmpFold(a.Lane, b.Lane)
		case jsonKeyStatus:
			order = cmpFold(a.Status, b.Status)
		case "message":
			order = cmpFold(a.Message, b.Message)
		case "ended":
			order = cmp.Compare(a.EndedAt.Unix, b.EndedAt.Unix)
		default: // "queued"
			order = cmp.Compare(a.CreatedAt.Unix, b.CreatedAt.Unix)
		}
		return applySortDir(order, dir)
	})
}
