package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func TestParseTableSortAndHTMXFallback(t *testing.T) {
	t.Parallel()
	e := echo.New()

	// Explicit query params override defaults.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/1?sort=pages&dir=asc", http.NoBody)
	c := e.NewContext(req, httptest.NewRecorder())
	col, dir := parseTableSort(c, "chapter", sortDirDesc, "chapter", "pages")
	if col != "pages" || dir != sortDirAsc {
		t.Fatalf("parseTableSort explicit = (%q, %q), want (pages, asc)", col, dir)
	}

	// Unknown column falls back to default.
	reqBad := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/1?sort=drop_table&dir=sideways", http.NoBody)
	cBad := e.NewContext(reqBad, httptest.NewRecorder())
	col, dir = parseTableSort(cBad, "chapter", sortDirDesc, "chapter", "pages")
	if col != "chapter" || dir != sortDirDesc {
		t.Fatalf("parseTableSort invalid = (%q, %q), want (chapter, desc)", col, dir)
	}

	// POST/OOB requests without query params fall back to HX-Current-URL.
	reqHTMX := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/series/1/search/auto", http.NoBody)
	reqHTMX.Header.Set("HX-Current-URL", "http://localhost:8989/series/1?tab=chapters&sort=released&dir=asc")
	cHTMX := e.NewContext(reqHTMX, httptest.NewRecorder())
	col, dir = parseTableSort(cHTMX, "chapter", sortDirDesc, "chapter", "released")
	if col != "released" || dir != sortDirAsc {
		t.Fatalf("parseTableSort HX-Current-URL = (%q, %q), want (released, asc)", col, dir)
	}
}

func TestSortTableHelpers(t *testing.T) {
	t.Parallel()
	groups := []view.VolumeGroupView{
		{
			Chapters: []view.ChapterRowView{
				{NumberNumeric: 1, SizeBytes: 200, Monitored: false},
				{NumberNumeric: 3, SizeBytes: 100, Owned: true},
				{NumberNumeric: 2, SizeBytes: 300, Monitored: true, DownloadState: "downloading"},
			},
		},
	}

	sortVolumeGroupChapters(groups, "chapter", sortDirAsc)
	if groups[0].Chapters[0].NumberNumeric != 1 || groups[0].Chapters[2].NumberNumeric != 3 {
		t.Fatalf("chapter asc order = %v", groups[0].Chapters)
	}

	sortVolumeGroupChapters(groups, "size", sortDirDesc)
	if groups[0].Chapters[0].SizeBytes != 300 || groups[0].Chapters[2].SizeBytes != 100 {
		t.Fatalf("size desc order = %v", groups[0].Chapters)
	}

	sortVolumeGroupChapters(groups, "status", sortDirDesc)
	if groups[0].Chapters[0].DownloadState != "downloading" || !groups[0].Chapters[1].Owned {
		t.Fatalf("status desc order = %v", groups[0].Chapters)
	}

	tieGroups := []view.VolumeGroupView{
		{
			Chapters: []view.ChapterRowView{
				{NumberNumeric: 3, Source: "mangadex"},
				{NumberNumeric: 1, Source: "mangadex"},
				{NumberNumeric: 2, Source: "mangadex"},
			},
		},
	}
	sortVolumeGroupChapters(tieGroups, "source", sortDirAsc)
	if tieGroups[0].Chapters[0].NumberNumeric != 1 || tieGroups[0].Chapters[2].NumberNumeric != 3 {
		t.Fatalf("source tie-breaker = %v, want ascending chapters", tieGroups[0].Chapters)
	}
}

func TestSortSeriesFilesAndQueueHelpers(t *testing.T) {
	t.Parallel()

	cards := []view.SeriesCardView{
		{TitleCanonical: "Starlight Almanac", OwnedChapters: 2, TotalChapters: 10, Monitored: false},
		{TitleCanonical: "Amber Lantern", OwnedChapters: 8, TotalChapters: 10, Monitored: true},
	}
	sortSeriesCards(cards, "title", sortDirAsc)
	if cards[0].TitleCanonical != "Amber Lantern" {
		t.Fatalf("series title asc = %q", cards[0].TitleCanonical)
	}
	sortSeriesCards(cards, "chapters", sortDirAsc)
	if cards[0].OwnedChapters != 2 {
		t.Fatalf("series chapters asc = %d", cards[0].OwnedChapters)
	}

	files := []view.MediaFileRowView{
		{RelativePath: "Ch.002.cbz", SizeBytes: 500, Confidence: 60},
		{RelativePath: "Ch.001.cbz", SizeBytes: 900, Confidence: 100},
	}
	sortMediaFileRows(files, "size", sortDirDesc)
	if files[0].RelativePath != "Ch.001.cbz" {
		t.Fatalf("files size desc = %q", files[0].RelativePath)
	}

	queue := []view.QueueRowView{
		{SeriesTitle: "Starlight Almanac", ProgressPct: 20, State: "queued"},
		{SeriesTitle: "Amber Lantern", ProgressPct: 90, State: "downloading"},
	}
	sortQueueRows(queue, "progress", sortDirDesc)
	if queue[0].ProgressPct != 90 {
		t.Fatalf("queue progress desc = %d", queue[0].ProgressPct)
	}

	urlNext := view.SortURL("/series/abc", [][2]string{{"tab", "chapters"}}, "chapter", "chapter", "desc", "desc")
	if urlNext != "/series/abc?dir=asc&sort=chapter&tab=chapters" {
		t.Fatalf("SortURL toggle = %q", urlNext)
	}
}

func TestChapterScoreSortingAndCalculation(t *testing.T) {
	t.Parallel()

	groups := []view.VolumeGroupView{
		{
			Chapters: []view.ChapterRowView{
				{NumberNumeric: 1, HasScore: false},
				{NumberNumeric: 2, HasScore: true, Score: 2100},
				{NumberNumeric: 3, HasScore: true, Score: 4200},
			},
		},
	}

	sortVolumeGroupChapters(groups, colKeyScore, sortDirDesc)
	if groups[0].Chapters[0].NumberNumeric != 3 || groups[0].Chapters[2].HasScore {
		t.Fatalf("score desc should put highest first and unowned last: %+v", groups[0].Chapters)
	}

	sortVolumeGroupChapters(groups, colKeyScore, sortDirAsc)
	if groups[0].Chapters[0].NumberNumeric != 2 || groups[0].Chapters[2].HasScore {
		t.Fatalf("score asc should put lowest scored first and keep unowned last: %+v", groups[0].Chapters)
	}
}

func TestChapterScoreCalculationFairness(t *testing.T) {
	t.Parallel()

	qp := library.QualityProfileToSpec(nil)
	rp := &domain.ReleaseProfileSpec{
		PreferredLanguages: []string{"en"},
		PreferredGroups:    []string{"SampleGroup"},
	}
	mf := &ent.MediaFile{
		RelativePath:   "Starlight Almanac - Ch. 001.cbz",
		QualityTier:    mediafile.QualityTierDirectWebChapter,
		LanguageCode:   "en",
		ScanlatorGroup: "SampleGroup",
	}
	res := scoreOwnedChapterFile(mf, qp, rp, 1)
	if res.Score <= 0 || len(res.Breakdown) != 3 {
		t.Fatalf("scoreOwnedChapterFile = (%d, %+v), want 3 breakdown components", res.Score, res.Breakdown)
	}
	sum := 0
	for _, p := range res.Breakdown {
		sum += p.Points
	}
	if sum != res.Score {
		t.Fatalf("breakdown sum %d != total score %d (%+v)", sum, res.Score, res.Breakdown)
	}
	mapped := mapScoreBreakdown(res.Breakdown)
	if len(mapped) != 3 || mapped[2].Label != "Group: SampleGroup" {
		t.Fatalf("mapScoreBreakdown = %+v", mapped)
	}

	// Series without a Release Profile still awards identical +150 for explicit EN language.
	noRPRes := scoreOwnedChapterFile(mf, qp, nil, 1)
	if noRPRes.Score != res.Score-100 {
		t.Fatalf("score without RP = %d, want %d (only missing preferred group bonus)", noRPRes.Score, res.Score-100)
	}

	// Empty language on disk MUST NOT fabricate "en" or award language points even with RP attached.
	emptyLangMF := &ent.MediaFile{
		RelativePath: "Starlight Almanac - Ch. 002.cbz",
		QualityTier:  mediafile.QualityTierDirectWebChapter,
		LanguageCode: "",
	}
	emptyRes := scoreOwnedChapterFile(emptyLangMF, qp, rp, 1)
	if emptyRes.Score != 3000 || len(emptyRes.Breakdown) != 1 {
		t.Fatalf("empty language score = (%d, %+v), want 3000 with 1 breakdown factor", emptyRes.Score, emptyRes.Breakdown)
	}
}

func TestFormatRelativeTimeAndTimestampView(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)
	cases := []struct {
		offset time.Duration
		want   string
	}{
		{0, "now"},
		{-20 * time.Second, "a few seconds ago"},
		{-60 * time.Second, "a minute ago"},
		{-15 * time.Minute, "15 minutes ago"},
		{-3 * time.Hour, "3 hours ago"},
		{-3 * 24 * time.Hour, "3 days ago"},
		{20 * time.Second, "in a few seconds"},
		{60 * time.Second, "in a minute"},
		{33 * time.Minute, "in 33 minutes"},
		{4 * time.Hour, "in 4 hours"},
		{4 * 24 * time.Hour, "in 4 days"},
	}
	for _, tc := range cases {
		if got := formatRelativeTime(base, base.Add(tc.offset)); got != tc.want {
			t.Fatalf("formatRelativeTime(%v) = %q, want %q", tc.offset, got, tc.want)
		}
	}

	past := base.Add(-2 * time.Hour)
	tv := toTimestampView(base, &past, "Never")
	if tv.Relative != "2 hours ago" || tv.Exact == "" || tv.Unix != past.Unix() {
		t.Fatalf("toTimestampView = %+v", tv)
	}
	if empty := toTimestampView(base, nil, "Never"); empty.Relative != "Never" || empty.Exact != "" {
		t.Fatalf("toTimestampView(nil) = %+v", empty)
	}
}

func TestIntegrityStatusMappingAndHistoryLabel(t *testing.T) {
	t.Parallel()

	var verifyingRow view.ChapterRowView
	applyDownloadToChapterRow(&verifyingRow, &ent.TrackedDownload{
		State:         trackeddownload.StateDownloading,
		StatusMessage: "Verifying CBZ integrity…",
		PagesDone:     14,
		PagesTotal:    14,
	})
	if verifyingRow.DownloadState != "verifying" || verifyingRow.DownloadLabel != "Verifying…" {
		t.Fatalf("verifying row = (%q, %q), want (verifying, Verifying…)", verifyingRow.DownloadState, verifyingRow.DownloadLabel)
	}

	var failedRow view.ChapterRowView
	applyDownloadToChapterRow(&failedRow, &ent.TrackedDownload{
		State:         trackeddownload.StateFailed,
		StatusMessage: "download page 1/14: invalid image payload: not a supported image (detected text/html)",
	})
	if failedRow.DownloadState != "failed" || failedRow.DownloadLabel != "Check Failed" || failedRow.DownloadError == "" {
		t.Fatalf("failed integrity row = %+v", failedRow)
	}

	if lbl := formatHistoryVerifiedLabel(map[string]any{"verified": true, "page_count": float64(14)}); lbl != "Verified · 14 pages" {
		t.Fatalf("formatHistoryVerifiedLabel = %q, want Verified · 14 pages", lbl)
	}
}

func TestParseInteractiveSearchSort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		rawCol  string
		rawDir  string
		wantCol string
		wantDir string
	}{
		{name: "default empty", rawCol: "", rawDir: "", wantCol: colKeyScore, wantDir: sortDirDesc},
		{name: "invalid column falls back to score", rawCol: "cmp", rawDir: "asc", wantCol: colKeyScore, wantDir: sortDirAsc},
		{name: "actions disallowed", rawCol: "actions", rawDir: "", wantCol: colKeyScore, wantDir: sortDirDesc},
		{name: "title defaults asc", rawCol: "TITLE", rawDir: "", wantCol: "title", wantDir: sortDirAsc},
		{name: "coverage defaults asc", rawCol: colKeyCoverage, rawDir: "invalid", wantCol: colKeyCoverage, wantDir: sortDirAsc},
		{name: "age defaults desc", rawCol: colKeyAge, rawDir: "", wantCol: colKeyAge, wantDir: sortDirDesc},
		{name: "size defaults desc", rawCol: colKeySize, rawDir: "", wantCol: colKeySize, wantDir: sortDirDesc},
		{name: "quality explicit asc", rawCol: colKeyQuality, rawDir: sortDirAsc, wantCol: colKeyQuality, wantDir: sortDirAsc},
		{name: "language explicit desc", rawCol: colKeyLanguage, rawDir: "DESC", wantCol: colKeyLanguage, wantDir: sortDirDesc},
		{name: "source explicit asc", rawCol: colKeySource, rawDir: sortDirAsc, wantCol: colKeySource, wantDir: sortDirAsc},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotCol, gotDir := parseInteractiveSearchSort(tc.rawCol, tc.rawDir)
			if gotCol != tc.wantCol || gotDir != tc.wantDir {
				t.Fatalf("parseInteractiveSearchSort(%q, %q) = (%q, %q), want (%q, %q)",
					tc.rawCol, tc.rawDir, gotCol, gotDir, tc.wantCol, tc.wantDir)
			}
		})
	}
}

const (
	testGUIDCh10  = "cand-ch10"
	testGUIDCh2   = "cand-ch2"
	testGUIDVol1  = "cand-vol1"
	testGUIDBlank = "cand-blank"
)

func sampleSearchSortCandidates() []view.SearchCandidateView {
	return []view.SearchCandidateView{
		{
			GUID:            testGUIDCh10,
			Title:           "Starlight Almanac Ch. 10",
			IndexerName:     "BetaScans",
			Protocol:        "direct",
			Coverage:        "Ch. 10",
			HasChapterStart: true,
			ChapterStart:    10,
			ChapterEnd:      10,
			QualityLabel:    "Direct Web Chapter",
			QualityRank:     3,
			LanguageCode:    "en",
			LanguageLabel:   "English",
			PublishedAtUnix: 1700000100,
			Score:           3150,
			Accepted:        true,
			IndexerPriority: 20,
		},
		{
			GUID:            testGUIDCh2,
			Title:           "Amber Lantern Ch. 2",
			IndexerName:     "AlphaTracker",
			Protocol:        "torrent",
			Coverage:        "Ch. 2",
			HasChapterStart: true,
			ChapterStart:    2,
			ChapterEnd:      2,
			QualityLabel:    "Official Digital Chapter",
			QualityRank:     4,
			LanguageCode:    "ja",
			LanguageLabel:   "Japanese",
			PublishedAtUnix: 1700000500,
			SizeBytes:       45_000_000,
			Seeders:         12,
			Score:           4150,
			Accepted:        true,
			IndexerPriority: 10,
		},
		{
			GUID:            testGUIDVol1,
			Title:           "Iron Lantern Vol. 1",
			IndexerName:     "GammaUsenet",
			Protocol:        "usenet",
			Coverage:        "Vol. 1",
			IsVolumePack:    true,
			HasVolumeStart:  true,
			VolumeStart:     1,
			VolumeEnd:       1,
			QualityLabel:    "Official Digital Volume",
			QualityRank:     6,
			LanguageCode:    "fr",
			LanguageLabel:   "French",
			SizeBytes:       250_000_000,
			Score:           6150,
			Accepted:        true,
			IndexerPriority: 15,
		},
		{
			GUID:            testGUIDBlank,
			Title:           "Zeta Release",
			IndexerName:     "DeltaScans",
			Protocol:        "direct",
			Coverage:        "—",
			QualityLabel:    "Raw Chapter",
			QualityRank:     1,
			LanguageLabel:   "Unknown",
			PageCount:       18,
			Score:           1000,
			Accepted:        false,
			IndexerPriority: 30,
		},
	}
}

func TestInteractiveSearchSorting(t *testing.T) {
	t.Parallel()

	base := sampleSearchSortCandidates()
	tests := []struct {
		name     string
		col      string
		dir      string
		wantGUID []string
	}{
		{name: "source asc", col: colKeySource, dir: sortDirAsc, wantGUID: []string{testGUIDCh2, testGUIDCh10, testGUIDBlank, testGUIDVol1}},
		{name: "source desc", col: colKeySource, dir: sortDirDesc, wantGUID: []string{testGUIDVol1, testGUIDBlank, testGUIDCh10, testGUIDCh2}},
		{name: "title asc", col: "title", dir: sortDirAsc, wantGUID: []string{testGUIDCh2, testGUIDVol1, testGUIDCh10, testGUIDBlank}},
		{name: "title desc", col: "title", dir: sortDirDesc, wantGUID: []string{testGUIDBlank, testGUIDCh10, testGUIDVol1, testGUIDCh2}},
		{name: "coverage asc numeric ch2 before ch10 and missing last", col: colKeyCoverage, dir: sortDirAsc, wantGUID: []string{testGUIDCh2, testGUIDCh10, testGUIDVol1, testGUIDBlank}},
		{name: "coverage desc vol before ch10 before ch2 and missing still last", col: colKeyCoverage, dir: sortDirDesc, wantGUID: []string{testGUIDVol1, testGUIDCh10, testGUIDCh2, testGUIDBlank}},
		{name: "quality desc by profile rank", col: colKeyQuality, dir: sortDirDesc, wantGUID: []string{testGUIDVol1, testGUIDCh2, testGUIDCh10, testGUIDBlank}},
		{name: "quality asc by profile rank", col: colKeyQuality, dir: sortDirAsc, wantGUID: []string{testGUIDBlank, testGUIDCh10, testGUIDCh2, testGUIDVol1}},
		{name: "language asc with unknown pinned last", col: colKeyLanguage, dir: sortDirAsc, wantGUID: []string{testGUIDCh10, testGUIDVol1, testGUIDCh2, testGUIDBlank}},
		{name: "language desc with unknown still pinned last", col: colKeyLanguage, dir: sortDirDesc, wantGUID: []string{testGUIDCh2, testGUIDVol1, testGUIDCh10, testGUIDBlank}},
		{name: "age desc newest first and missing last", col: colKeyAge, dir: sortDirDesc, wantGUID: []string{testGUIDCh2, testGUIDCh10, testGUIDVol1, testGUIDBlank}},
		{name: "age asc oldest first and missing still last", col: colKeyAge, dir: sortDirAsc, wantGUID: []string{testGUIDCh10, testGUIDCh2, testGUIDVol1, testGUIDBlank}},
		{name: "size desc largest first and missing last", col: colKeySize, dir: sortDirDesc, wantGUID: []string{testGUIDVol1, testGUIDCh2, testGUIDBlank, testGUIDCh10}},
		{name: "size asc smallest non-zero first and missing still last", col: colKeySize, dir: sortDirAsc, wantGUID: []string{testGUIDBlank, testGUIDCh2, testGUIDVol1, testGUIDCh10}},
		{name: "score desc accepted highest first", col: colKeyScore, dir: sortDirDesc, wantGUID: []string{testGUIDVol1, testGUIDCh2, testGUIDCh10, testGUIDBlank}},
		{name: "score asc rejected lowest first", col: colKeyScore, dir: sortDirAsc, wantGUID: []string{testGUIDBlank, testGUIDCh10, testGUIDCh2, testGUIDVol1}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := make([]view.SearchCandidateView, len(base))
			copy(got, base)
			sortSearchCandidates(got, tc.col, tc.dir)

			gotGUIDs := make([]string, len(got))
			for i, c := range got {
				gotGUIDs[i] = c.GUID
			}
			for i := range tc.wantGUID {
				if gotGUIDs[i] != tc.wantGUID[i] {
					t.Fatalf("sort(%s, %s) = %v, want %v", tc.col, tc.dir, gotGUIDs, tc.wantGUID)
				}
			}
		})
	}
}

func TestSortQueueRowsDefaultFloatsActiveAndFIFO(t *testing.T) {
	t.Parallel()

	const (
		stDownloading = "downloading"
		stFailed      = "failed"
	)

	rows := []view.QueueRowView{
		{ID: "q-new", SeriesTitle: "Zeta", State: "queued", GrabbedAtUnix: 500},
		{ID: "q-old", SeriesTitle: "Alpha", State: "queued", GrabbedAtUnix: 200},
		{ID: "imp-pend", SeriesTitle: "Beta", State: "import_pending", GrabbedAtUnix: 300},
		{ID: "dl-low", SeriesTitle: "Gamma", State: stDownloading, ProgressPct: 25, GrabbedAtUnix: 100},
		{ID: "dl-high", SeriesTitle: "Delta", State: stDownloading, ProgressPct: 80, GrabbedAtUnix: 150},
		{ID: "fail-1", SeriesTitle: "Epsilon", State: stFailed, GrabbedAtUnix: 250},
	}

	sortQueueRows(rows, "grabbed", sortDirDesc)

	want := []string{"dl-high", "dl-low", "fail-1", "imp-pend", "q-old", "q-new"}
	for i, w := range want {
		if rows[i].ID != w {
			t.Fatalf("default queue sort[%d] = %q, want %q (full order: %v)", i, rows[i].ID, w, rows)
		}
	}

	sortQueueRows(rows, colKeySeries, sortDirAsc)
	if rows[0].SeriesTitle != "Alpha" || rows[len(rows)-1].SeriesTitle != "Zeta" {
		t.Fatalf("explicit series asc sort failed: first=%q last=%q", rows[0].SeriesTitle, rows[len(rows)-1].SeriesTitle)
	}
}

func TestInteractiveSearchCacheSortImmutability(t *testing.T) {
	t.Parallel()

	cache := newInteractiveSearchCache()
	searchID := cache.put(view.InteractiveSearchView{
		SeriesID: "series-1",
		Candidates: []view.SearchCandidateView{
			{GUID: "a", Title: "B Title", IndexerName: "IdxA", Score: 4000, Accepted: true},
			{GUID: "b", Title: "A Title", IndexerName: "IdxB", Score: 3000, Accepted: true},
		},
	})

	ascView, ok := cache.getFilteredSorted("series-1", searchID, "", "title", sortDirAsc)
	if !ok || len(ascView.Candidates) != 2 || ascView.Candidates[0].GUID != "b" {
		t.Fatalf("title asc = %+v (ok=%v)", ascView.Candidates, ok)
	}

	// Re-fetching default score desc must still return original order (cached slice not mutated)
	// and refresh the sliding TTL timestamp.
	cache.mu.Lock()
	staleAt := time.Now().Add(-10 * time.Minute)
	e := cache.entries[searchID]
	e.createdAt = staleAt
	cache.entries[searchID] = e
	cache.mu.Unlock()

	defView, ok := cache.getFilteredSorted("series-1", searchID, "", colKeyScore, sortDirDesc)
	if !ok || len(defView.Candidates) != 2 || defView.Candidates[0].GUID != "a" {
		t.Fatalf("default score desc after title sort = %+v (ok=%v)", defView.Candidates, ok)
	}
	cache.mu.Lock()
	refreshedAt := cache.entries[searchID].createdAt
	cache.mu.Unlock()
	if !refreshedAt.After(staleAt) {
		t.Fatalf("expected sliding TTL to refresh createdAt (%v <= %v)", refreshedAt, staleAt)
	}
}

func TestFilterNoisyAccessLogs(t *testing.T) {
	t.Parallel()

	e := echo.New()
	cases := []struct {
		name   string
		method string
		path   string
		htmx   bool
		status int
		want   bool
	}{
		{name: "nav badges suppressed on 200", method: http.MethodGet, path: "/partials/nav-badges", htmx: true, status: http.StatusOK, want: false},
		{name: "nav badges logged on 500", method: http.MethodGet, path: "/partials/nav-badges", htmx: true, status: http.StatusInternalServerError, want: true},
		{name: "htmx history poll suppressed", method: http.MethodGet, path: "/activity/history", htmx: true, status: http.StatusOK, want: false},
		{name: "full history page logged", method: http.MethodGet, path: "/activity/history", htmx: false, status: http.StatusOK, want: true},
		{name: "htmx wanted poll suppressed", method: http.MethodGet, path: "/wanted/missing", htmx: true, status: http.StatusOK, want: false},
		{name: "htmx status poll suppressed", method: http.MethodGet, path: "/system/status", htmx: true, status: http.StatusOK, want: false},
		{name: "htmx search poll suppressed", method: http.MethodGet, path: "/series/1/search/poll/abc", htmx: true, status: http.StatusOK, want: false},
		{name: "post always logged", method: http.MethodPost, path: "/activity/queue/selection", htmx: true, status: http.StatusOK, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			if tc.htmx {
				req.Header.Set("HX-Request", "true")
			}
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.Response().Status = tc.status
			if got := filterNoisyAccessLogs(c); got != tc.want {
				t.Fatalf("filterNoisyAccessLogs(%s %s htmx=%v status=%d) = %v, want %v", tc.method, tc.path, tc.htmx, tc.status, got, tc.want)
			}
		})
	}
}
