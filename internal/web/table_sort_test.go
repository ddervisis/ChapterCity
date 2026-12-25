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
