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
	sortDirAsc          = "asc"
	sortDirDesc         = "desc"
	sortColTitle        = "title"
	sortColAdded        = "added"
	colKeyChapter       = "chapter"
	colKeySource        = "source"
	colKeySize          = "size"
	colKeyCoverage      = "coverage"
	colKeyAge           = "age"
	colKeyLanguage      = "language"
	colKeyQuality       = "quality"
	colKeyGroup         = "group"
	colKeySeries        = "series"
	colKeyRelease       = "release"
	colKeyReleased      = "released"
	colKeyLibrary       = "library"
	colKeyProtocol      = "protocol"
	colKeyIndexer       = "indexer"
	colKeyDate          = "date"
	colKeyReason        = "reason"
	colKeyScore         = "score"
	queueStateVerifying = "verifying"
)

// parseChapterTableSort parses the Chapter table's allowed sort columns with default chapter asc.
func parseChapterTableSort(c echo.Context) (col, dir string) {
	return parseTableSort(c, colKeyChapter, sortDirAsc, colKeyChapter, colKeySource, colKeyReleased, "pages", colKeySize, colKeyLanguage, colKeyGroup, colKeyScore, jsonKeyStatus)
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
		case colKeyLibrary:
			order = cmpFold(a.LibraryName, b.LibraryName)
		case "format":
			order = cmpFold(a.MediaType, b.MediaType)
		case "status":
			order = cmpFold(a.PublicationStatus, b.PublicationStatus)
		case "monitored":
			order = cmpBool(a.Monitored, b.Monitored)
			if order == 0 {
				order = cmpFold(a.PublicationStatus, b.PublicationStatus)
			}
		case wantedTabMissing:
			order = cmp.Compare(a.MissingMonitored, b.MissingMonitored)
		case sortColAdded:
			order = strings.Compare(a.ID, b.ID)
		case tableKeyChapters:
			order = cmp.Compare(a.OwnedChapters, b.OwnedChapters)
			if order == 0 {
				order = cmp.Compare(a.TotalChapters, b.TotalChapters)
			}
		case sortColTitle:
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
			case colKeySource:
				order = cmpFold(a.Source, b.Source)
			case colKeyReleased:
				order = cmp.Compare(a.ReleasedAt, b.ReleasedAt)
			case "pages":
				order = cmp.Compare(a.PageCount, b.PageCount)
			case colKeySize:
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
// Default ("grabbed") floats actively downloading/verifying/importing items to the top of page 1,
// followed by attention/ready states (completed/import_pending/failed), then queued items in FIFO order.
func sortQueueRows(rows []view.QueueRowView, col, dir string) {
	slices.SortStableFunc(rows, func(a, b view.QueueRowView) int {
		if col == "" || col == "grabbed" {
			return compareQueueDefault(a, b)
		}
		order, ok := compareQueueColumn(a, b, col)
		if !ok {
			return compareQueueDefault(a, b)
		}
		return applySortDir(order, dir)
	})
}

func compareQueueColumn(a, b view.QueueRowView, col string) (int, bool) {
	switch col {
	case colKeySeries:
		if order := cmpFold(a.SeriesTitle, b.SeriesTitle); order != 0 {
			return order, true
		}
		return cmpFold(a.ReleaseTitle, b.ReleaseTitle), true
	case colKeyRelease:
		return cmpFold(a.ReleaseTitle, b.ReleaseTitle), true
	case colKeyProtocol:
		return cmpFold(a.Protocol, b.Protocol), true
	case colKeyIndexer:
		return cmpFold(a.IndexerName, b.IndexerName), true
	case colKeySize:
		return cmp.Compare(a.SizeBytes, b.SizeBytes), true
	case "client":
		if order := cmpFold(a.ClientName, b.ClientName); order != 0 {
			return order, true
		}
		return cmpFold(a.Protocol, b.Protocol), true
	case colKeyQuality:
		return cmpFold(a.QualityLabel, b.QualityLabel), true
	case "progress":
		return cmp.Compare(a.ProgressPct, b.ProgressPct), true
	case "state":
		return cmpFold(a.State, b.State), true
	default:
		return 0, false
	}
}

func compareQueueDefault(a, b view.QueueRowView) int {
	ra, rb := queueStateSortRank(a.State), queueStateSortRank(b.State)
	if c := cmp.Compare(ra, rb); c != 0 {
		return c
	}
	if ra == 0 {
		if c := cmp.Compare(b.ProgressPct, a.ProgressPct); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(a.GrabbedAtUnix, b.GrabbedAtUnix); c != 0 {
		return c
	}
	return cmp.Compare(a.ID, b.ID)
}

func queueStateSortRank(state string) int {
	switch state {
	case "importing", queueStateVerifying, "downloading":
		return 0
	case "completed", "import_pending", "failed", "check_failed":
		return 1
	default: // queued, paused
		return 2
	}
}

// sortBlocklistRows sorts blocked releases in Activity -> Blocklist.
func sortBlocklistRows(rows []view.BlocklistItemView, col, dir string) {
	slices.SortStableFunc(rows, func(a, b view.BlocklistItemView) int {
		var order int
		switch col {
		case colKeySeries:
			order = cmpFold(a.SeriesTitle, b.SeriesTitle)
		case colKeyRelease:
			order = cmpFold(a.ReleaseTitle, b.ReleaseTitle)
		case colKeyProtocol:
			order = cmpFold(a.Protocol, b.Protocol)
		case colKeyIndexer:
			order = cmpFold(a.IndexerName, b.IndexerName)
		case colKeyReason:
			order = cmpFold(a.Reason, b.Reason)
		default: // "date" / "blocked"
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

// parseInteractiveSearchSort validates ?sort=&dir= strictly from the request's own query params
// (never inheriting HX-Current-URL sort state from the Chapters/Files tabs on the parent Series page).
func parseInteractiveSearchSort(rawCol, rawDir string) (col, dir string) {
	col = strings.ToLower(strings.TrimSpace(rawCol))
	dir = strings.ToLower(strings.TrimSpace(rawDir))

	allowed := []string{colKeySource, "title", colKeyCoverage, colKeyQuality, colKeyLanguage, colKeyAge, colKeySize, colKeyScore}
	if !slices.Contains(allowed, col) {
		col = colKeyScore
	}
	if dir != sortDirAsc && dir != sortDirDesc {
		dir = interactiveSearchDefaultDir(col)
	}

	return col, dir
}

func interactiveSearchDefaultDir(col string) string {
	switch col {
	case colKeyQuality, colKeyAge, colKeySize, colKeyScore:
		return sortDirDesc
	default:
		return sortDirAsc
	}
}

// sortSearchCandidates orders Interactive Search candidates by one of the 8 sortable columns,
// pinning missing ("—") values last regardless of direction and falling back to Decision Engine rank.
func sortSearchCandidates(items []view.SearchCandidateView, col, dir string) {
	slices.SortStableFunc(items, func(a, b view.SearchCandidateView) int {
		if c := compareSearchCandidateColumn(a, b, col, dir); c != 0 {
			return c
		}
		return compareSearchCandidateTieBreak(a, b)
	})
}

func compareSearchCandidateColumn(a, b view.SearchCandidateView, col, dir string) int {
	switch col {
	case colKeySource:
		return compareSearchSource(a, b, dir)
	case "title":
		return compareSearchStringOpt(a.Title, b.Title, dir)
	case colKeyCoverage:
		return compareSearchCoverage(a, b, dir)
	case colKeyQuality:
		return compareSearchQuality(a, b, dir)
	case colKeyLanguage:
		return compareSearchLanguage(a, b, dir)
	case colKeyAge:
		return compareSearchAge(a, b, dir)
	case colKeySize:
		return compareSearchSizePeers(a, b, dir)
	default: // colKeyScore
		return compareSearchScore(a, b, dir)
	}
}

func cmpMissingLast(aMissing, bMissing bool) (order int, decided bool) {
	switch {
	case aMissing && bMissing:
		return 0, true
	case aMissing:
		return 1, true
	case bMissing:
		return -1, true
	default:
		return 0, false
	}
}

func compareSearchStringOpt(a, b, dir string) int {
	ta, tb := strings.TrimSpace(a), strings.TrimSpace(b)
	if order, done := cmpMissingLast(ta == "", tb == ""); done {
		return order
	}
	return applySortDir(cmpFold(ta, tb), dir)
}

func compareSearchSource(a, b view.SearchCandidateView, dir string) int {
	aMissing := strings.TrimSpace(a.IndexerName) == "" && strings.TrimSpace(a.Protocol) == ""
	bMissing := strings.TrimSpace(b.IndexerName) == "" && strings.TrimSpace(b.Protocol) == ""
	if order, done := cmpMissingLast(aMissing, bMissing); done {
		return order
	}
	order := cmpFold(a.IndexerName, b.IndexerName)
	if order == 0 {
		order = cmpFold(a.Protocol, b.Protocol)
	}
	if order == 0 {
		order = cmpFold(a.ScanlatorGroup, b.ScanlatorGroup)
	}
	return applySortDir(order, dir)
}

func compareSearchCoverage(a, b view.SearchCandidateView, dir string) int {
	ka, aMissing := searchCoverageKey(a)
	kb, bMissing := searchCoverageKey(b)
	if order, done := cmpMissingLast(aMissing, bMissing); done {
		return order
	}
	order := cmp.Compare(ka.kind, kb.kind)
	if order == 0 {
		order = cmp.Compare(ka.start, kb.start)
	}
	if order == 0 {
		order = cmp.Compare(ka.end, kb.end)
	}
	if order == 0 {
		order = cmpFold(ka.label, kb.label)
	}
	return applySortDir(order, dir)
}

type coverageSortKey struct {
	kind  int // 0 = chapter, 1 = volume, 2 = complete, 3 = fallback text
	start float64
	end   float64
	label string
}

func searchCoverageKey(c view.SearchCandidateView) (coverageSortKey, bool) {
	lbl := strings.TrimSpace(c.Coverage)
	if c.IsComplete {
		return coverageSortKey{kind: 2, label: lbl}, false
	}
	if c.IsVolumePack || c.HasVolumeStart {
		return coverageSortKey{kind: 1, start: c.VolumeStart, end: c.VolumeEnd, label: lbl}, false
	}
	if c.HasChapterStart {
		return coverageSortKey{kind: 0, start: c.ChapterStart, end: c.ChapterEnd, label: lbl}, false
	}
	if lbl == "" || lbl == "—" {
		return coverageSortKey{}, true
	}
	return coverageSortKey{kind: 3, label: lbl}, false
}

func compareSearchQuality(a, b view.SearchCandidateView, dir string) int {
	aMissing := a.QualityRank <= 0 && strings.TrimSpace(a.QualityLabel) == ""
	bMissing := b.QualityRank <= 0 && strings.TrimSpace(b.QualityLabel) == ""
	if order, done := cmpMissingLast(aMissing, bMissing); done {
		return order
	}
	order := cmp.Compare(a.QualityRank, b.QualityRank)
	if order == 0 {
		order = cmpFold(a.QualityLabel, b.QualityLabel)
	}
	return applySortDir(order, dir)
}

func compareSearchLanguage(a, b view.SearchCandidateView, dir string) int {
	aMissing := strings.TrimSpace(a.LanguageCode) == "" || strings.EqualFold(strings.TrimSpace(a.LanguageLabel), "unknown")
	bMissing := strings.TrimSpace(b.LanguageCode) == "" || strings.EqualFold(strings.TrimSpace(b.LanguageLabel), "unknown")
	if order, done := cmpMissingLast(aMissing, bMissing); done {
		return order
	}
	return applySortDir(cmpFold(a.LanguageLabel, b.LanguageLabel), dir)
}

func compareSearchAge(a, b view.SearchCandidateView, dir string) int {
	if order, done := cmpMissingLast(a.PublishedAtUnix <= 0, b.PublishedAtUnix <= 0); done {
		return order
	}
	return applySortDir(cmp.Compare(a.PublishedAtUnix, b.PublishedAtUnix), dir)
}

func compareSearchSizePeers(a, b view.SearchCandidateView, dir string) int {
	aMissing := a.SizeBytes <= 0 && a.Seeders <= 0 && a.PageCount <= 0
	bMissing := b.SizeBytes <= 0 && b.Seeders <= 0 && b.PageCount <= 0
	if order, done := cmpMissingLast(aMissing, bMissing); done {
		return order
	}
	order := cmp.Compare(a.SizeBytes, b.SizeBytes)
	if order == 0 {
		order = cmp.Compare(a.Seeders, b.Seeders)
	}
	if order == 0 {
		order = cmp.Compare(a.PageCount, b.PageCount)
	}
	return applySortDir(order, dir)
}

func compareSearchScore(a, b view.SearchCandidateView, dir string) int {
	order := cmpBool(a.Accepted, b.Accepted)
	if order == 0 {
		order = cmp.Compare(a.Score, b.Score)
	}
	return applySortDir(order, dir)
}

func compareSearchCandidateTieBreak(a, b view.SearchCandidateView) int {
	if a.Accepted != b.Accepted {
		if a.Accepted {
			return -1
		}
		return 1
	}
	if a.Score != b.Score {
		return cmp.Compare(b.Score, a.Score)
	}
	if a.IndexerPriority != b.IndexerPriority {
		return cmp.Compare(a.IndexerPriority, b.IndexerPriority)
	}
	return cmpFold(a.Title, b.Title)
}
