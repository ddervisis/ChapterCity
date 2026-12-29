package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/metadata"
	"github.com/ddervisis/ChapterCity/internal/web"
)

func TestSeriesAutoSearchPreservesOpenDetailsAndLivePollingEndpoints(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, newSampleStubMeta())

	seriesID, chID := seedLivePollingSeries(t, libSvc)

	// Per-chapter Automatic Search updates only #series-chapters-poll + #chapter-row-<id> via OOB,
	// never replacing #series-chapters (which would collapse open <details> groups).
	autoRec := postHTMXForm(t, srv, "/series/"+seriesID+"/search/auto", url.Values{"chapter_id": {chID}})
	if autoRec.Code != http.StatusOK {
		t.Fatalf("HTMX per-chapter auto search = %d, want 200", autoRec.Code)
	}
	assertTargetedChapterOOB(t, autoRec.Body.String(), chID, true)

	// Polling /chapters-poll?watch=<chID> returns targeted OOB row + sentinel without replacing #series-chapters.
	pollRec := httptest.NewRecorder()
	pollReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/series/"+seriesID+"/chapters-poll?watch="+chID, nil)
	pollReq.Header.Set("HX-Request", "true")
	srv.Handler().ServeHTTP(pollRec, pollReq)
	if pollRec.Code != http.StatusOK {
		t.Fatalf("GET /chapters-poll = %d, want 200", pollRec.Code)
	}
	assertTargetedChapterOOB(t, pollRec.Body.String(), chID, false)

	assertLivePollingEndpoints(t, srv, seriesID, chID)
}

func seedLivePollingSeries(t *testing.T, libSvc *library.Service) (seriesID, chapterID string) {
	t.Helper()
	ctx := t.Context()

	qps, err := libSvc.ListQualityProfiles(ctx)
	if err != nil || len(qps) == 0 {
		t.Fatalf("ListQualityProfiles = %d, err=%v", len(qps), err)
	}
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Live Poll Library",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	alID := 100001
	ser, err := libSvc.AddSeries(ctx, library.AddSeriesInput{
		AniListID:        &alID,
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		MonitoringMode:   domain.MonitoringAll,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}
	detail, err := libSvc.GetSeriesDetail(ctx, ser.ID)
	if err != nil || len(detail.VolumeGroups) == 0 || len(detail.VolumeGroups[0].Chapters) == 0 {
		t.Fatalf("GetSeriesDetail: err=%v groups=%d", err, len(detail.VolumeGroups))
	}
	return ser.ID.String(), detail.VolumeGroups[0].Chapters[0].ID.String()
}

func assertTargetedChapterOOB(t *testing.T, body, chID string, expectToast bool) {
	t.Helper()

	needles := []string{
		`id="series-chapters-poll"`,
		`id="chapter-row-` + chID + `"`,
		`hx-swap-oob="outerHTML"`,
	}
	if expectToast {
		needles = append(needles, `hx-trigger="every 2s"`, `Queued automatic chapter search.`)
	}
	for _, want := range needles {
		if !strings.Contains(body, want) {
			t.Fatalf("targeted chapter OOB response missing %q", want)
		}
	}
	if strings.Contains(body, `id="series-chapters"`) {
		t.Fatal("targeted chapter OOB response must not replace #series-chapters and collapse open <details>")
	}
}

func assertLivePollingEndpoints(t *testing.T, srv *web.Server, seriesID, chID string) {
	t.Helper()

	assertGETContains(t, srv, "/", `id="nav-badges-poller"`, `hx-get="/partials/nav-badges"`, `hx-trigger="every 10s"`)
	assertGETContains(t, srv, "/activity/queue", `id="activity-queue-panel"`, `id="queue-poll-sentinel"`, `hx-trigger="every 5s"`, `id="table-options-queue"`)
	assertGETContains(t, srv, "/activity/history",
		`id="activity-history-shell"`,
		`id="activity-history-panel"`,
		`id="table-options-history"`,
		`id="history-details-dialog"`,
		`name="history-toolbar-menu"`,
		`hx-trigger="every 10s"`,
	)
	assertGETContains(t, srv, "/system/tasks", `id="tasks-panel"`, `hx-trigger="every 10s"`)
	assertGETContains(t, srv, "/system/status", `id="system-status-panel"`, `hx-trigger="every 15s"`)
	assertGETContains(t, srv, "/partials/nav-badges", `id="nav-badge-wanted"`, `id="nav-badge-queue"`, `id="nav-badge-health"`)

	// Queue selection pauses polling while rows are checked and resumes immediately once cleared.
	pauseRec := postHTMXForm(t, srv, "/activity/queue/selection", url.Values{"queue_ids": {"id-1", "id-2"}, "page": {"1"}})
	pauseBody := pauseRec.Body.String()
	if pauseRec.Code != http.StatusOK || strings.Contains(pauseBody, "hx-trigger=") || !strings.Contains(pauseBody, "Paused · 2 selected") || !strings.Contains(pauseBody, "Remove (2)") {
		t.Fatalf("POST /activity/queue/selection (paused) = %d, unexpected body", pauseRec.Code)
	}
	resumeRec := postHTMXForm(t, srv, "/activity/queue/selection", url.Values{"page": {"1"}})
	resumeBody := resumeRec.Body.String()
	if resumeRec.Code != http.StatusOK || !strings.Contains(resumeBody, `hx-trigger="every 5s"`) || !strings.Contains(resumeBody, "disabled") {
		t.Fatalf("POST /activity/queue/selection (resumed) = %d, unexpected body", resumeRec.Code)
	}

	assertWantedServarrToolbarAndUnmonitor(t, srv, seriesID, chID)
}

func assertWantedServarrToolbarAndUnmonitor(t *testing.T, srv *web.Server, seriesID, chID string) {
	t.Helper()

	assertGETContains(t, srv, "/wanted/missing",
		`id="wanted-shell"`,
		`id="wanted-panel"`,
		`id="table-options-wanted"`,
		`name="wanted-toolbar-menu"`,
		`Unmonitor Selected`,
		`Total records:`,
	)

	selRec := postHTMXForm(t, srv, "/wanted/selection", url.Values{testFormTab: {testValMissing}, "chapter_targets": {seriesID + ":" + chID}})
	selBody := selRec.Body.String()
	if selRec.Code != http.StatusOK || !strings.Contains(selBody, "Search (1)") || !strings.Contains(selBody, "Unmonitor (1)") || strings.Contains(selBody, "hx-trigger=") {
		t.Fatalf("POST /wanted/selection = %d, unexpected body", selRec.Code)
	}

	unmonRec := postHTMXForm(t, srv, "/wanted/unmonitor", url.Values{testFormTab: {testValMissing}, "chapter_targets": {seriesID + ":" + chID}})
	if unmonRec.Code != http.StatusOK || !strings.Contains(unmonRec.Body.String(), "Unmonitored 1 chapter(s).") {
		t.Fatalf("POST /wanted/unmonitor = %d, unexpected body", unmonRec.Code)
	}
}

// TestSeriesLargeChapterListOOBUpdatesRowBeyondPage50 guards against a regression where
// prepareVolumeGroupsForInitialRender cleared VolumeGroup.Chapters for series with >50 chapters,
// causing Grab / Auto-Search / 2s /chapters-poll to emit zero #chapter-row-<id> OOB swaps.
func TestSeriesLargeChapterListOOBUpdatesRowBeyondPage50(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	metaStub := newSampleStubMeta()
	chapters := make([]metadata.CanonicalChapter, 0, 60)
	for i := 1; i <= 60; i++ {
		chapters = append(chapters, metadata.CanonicalChapter{
			Kind:          domain.ChapterKindMain,
			NumberNumeric: float64(i),
			NumberDisplay: strconv.Itoa(i),
			Title:         fmt.Sprintf("Large Ch %d", i),
			Source:        domain.MetadataSourceMangaUpdates,
		})
	}
	metaStub.resolved.Chapters = chapters

	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, metaStub)
	seriesID, _ := seedLivePollingSeries(t, libSvc)

	detail, err := libSvc.GetSeriesDetail(ctx, uuid.MustParse(seriesID))
	if err != nil || len(detail.VolumeGroups) == 0 || len(detail.VolumeGroups[0].Chapters) != 60 {
		t.Fatalf("expected 60 chapters, err=%v", err)
	}
	ch60ID := detail.VolumeGroups[0].Chapters[59].ID.String()

	// Series-level Interactive Search grab (empty chapter_id) auto-resolves Ch. 60 and emits its OOB row.
	grabRec := postHTMXForm(t, srv, "/series/"+seriesID+"/grab", url.Values{
		"release_title": {"Starlight Almanac Ch.60 [SampleGroup]"},
		"indexer_name":  {"Sample Direct"},
		"protocol":      {"direct"},
		"download_url":  {"https://example.invalid/ch60"},
		"quality_tier":  {"direct_web_chapter"},
		"language_code": {"en"},
	})
	if grabRec.Code != http.StatusOK {
		t.Fatalf("POST /series/%s/grab = %d (%q)", seriesID, grabRec.Code, grabRec.Body.String())
	}
	assertTargetedChapterOOB(t, grabRec.Body.String(), ch60ID, false)

	// 2s /chapters-poll also emits the OOB update for Ch. 60 even though the series has >50 chapters.
	pollRec := httptest.NewRecorder()
	pollReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/series/"+seriesID+"/chapters-poll?watch="+ch60ID, nil)
	pollReq.Header.Set("HX-Request", "true")
	srv.Handler().ServeHTTP(pollRec, pollReq)
	if pollRec.Code != http.StatusOK {
		t.Fatalf("GET /chapters-poll = %d, want 200", pollRec.Code)
	}
	assertTargetedChapterOOB(t, pollRec.Body.String(), ch60ID, false)

	// Chapterless volumes render in a single consolidated #volumes-table-card with per-row HTMX monitor toggle.
	assertGETContains(t, srv, "/series/"+seriesID, `id="volumes-table-card"`, `Volumes`, `Volume 1`)
	var volID string
	for _, g := range detail.VolumeGroups {
		if g.Volume != nil {
			volID = g.Volume.ID.String()
			break
		}
	}
	if volID != "" {
		assertVolumeRowMonitorOOB(t, srv, seriesID, volID)
	}

	assertSeriesPollAndMonitorOOB(t, srv, seriesID, ch60ID, volID)
	assertSeriesHistoryModalMarkFailed(t, srv, seriesID)
}

const testFormSeriesID = "series_id"

func assertVolumeRowMonitorOOB(t *testing.T, srv *web.Server, seriesID, volID string) {
	t.Helper()

	togRec := postHTMXForm(t, srv, "/volumes/"+volID+"/monitor", url.Values{testFormSeriesID: {seriesID}, "row_mode": {"1"}})
	if togRec.Header().Get("HX-Reswap") != "none" {
		t.Fatalf("POST /volumes/%s/monitor row_mode=1 HX-Reswap = %q, want none", volID, togRec.Header().Get("HX-Reswap"))
	}
	togBody := togRec.Body.String()
	for _, needle := range []string{
		`id="volume-row-` + volID + `"`,
		`id="section-stats-volumes" hx-swap-oob="outerHTML"`,
		`id="series-search-monitored" hx-swap-oob="outerHTML"`,
	} {
		if togRec.Code != http.StatusOK || !strings.Contains(togBody, needle) {
			t.Fatalf("POST /volumes/%s/monitor row_mode=1 = %d, missing %q", volID, togRec.Code, needle)
		}
	}
	assertHTML5TemplateOOBIntact(t, "volume monitor toggle", togBody, "volume-row-"+volID)
}

func assertSeriesPollAndMonitorOOB(t *testing.T, srv *web.Server, seriesID, chID, volID string) {
	t.Helper()

	// 2s chapters-poll OOB-syncs section header stats, hero disk size, Manage Files button, and watched volume rows.
	pollRec := httptest.NewRecorder()
	pollReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/"+seriesID+"/chapters-poll?watch="+chID+"&watch_vol="+volID, nil)
	pollReq.Header.Set("HX-Request", "true")
	srv.Handler().ServeHTTP(pollRec, pollReq)
	pollBody := pollRec.Body.String()
	for _, needle := range []string{
		`id="section-stats-chapters" hx-swap-oob="outerHTML"`,
		`id="section-stats-volumes" hx-swap-oob="outerHTML"`,
		`id="series-disk-size" hx-swap-oob="outerHTML"`,
		`id="series-manage-files-btn"`,
		`hx-swap-oob="outerHTML"`,
		`id="volume-row-` + volID + `" hx-swap-oob="outerHTML"`,
	} {
		if pollRec.Code != http.StatusOK || !strings.Contains(pollBody, needle) {
			t.Fatalf("chapters-poll missing OOB target %q (code=%d)", needle, pollRec.Code)
		}
	}

	// Chapter monitor toggle OOB-syncs parent section hover stats + top-bar Search Monitored.
	chMonRec := postHTMXForm(t, srv, "/chapters/"+chID+"/monitor", url.Values{testFormSeriesID: {seriesID}})
	if chMonRec.Header().Get("HX-Reswap") != "none" {
		t.Fatalf("POST /chapters/%s/monitor HX-Reswap = %q, want none", chID, chMonRec.Header().Get("HX-Reswap"))
	}
	if chMonRec.Code != http.StatusOK || !strings.Contains(chMonRec.Body.String(), `id="section-stats-chapters" hx-swap-oob="outerHTML"`) {
		t.Fatalf("chapter monitor toggle missing OOB section stats (code=%d)", chMonRec.Code)
	}
	assertHTML5TemplateOOBIntact(t, "chapter monitor toggle", chMonRec.Body.String(), "chapter-row-"+chID)

	// Series hero bookmark toggle OOB-syncs #edit-series-dialog without replacing #series-chapters (preserves open sections).
	serMonRec := postHTMXForm(t, srv, "/series/"+seriesID+"/monitor", nil)
	serMonBody := serMonRec.Body.String()
	if serMonRec.Code != http.StatusOK ||
		!strings.Contains(serMonBody, `id="series-monitor-form" data-monitored="false"`) ||
		!strings.Contains(serMonBody, `id="edit-series-dialog" popover="auto" hx-swap-oob="outerHTML"`) ||
		strings.Contains(serMonBody, `id="series-chapters"`) {
		t.Fatalf("series monitor toggle must sync edit dialog without replacing #series-chapters (code=%d)", serMonRec.Code)
	}
}

func assertSeriesHistoryModalMarkFailed(t *testing.T, srv *web.Server, seriesID string) {
	t.Helper()

	histDlgRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(histDlgRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/"+seriesID+"/history-dialog", nil))
	const prefix = `hx-get="/activity/history/`
	_, rest, ok := strings.Cut(histDlgRec.Body.String(), prefix)
	if !ok {
		t.Fatalf("expected history event details trigger in series history dialog (code=%d)", histDlgRec.Code)
	}
	evPath, _, ok := strings.Cut(rest, `"`)
	if !ok {
		t.Fatalf("malformed history details URL in dialog")
	}
	evURL := "/activity/history/" + evPath
	if !strings.Contains(evURL, "series_id="+seriesID) {
		t.Fatalf("series history details trigger %q missing series_id context", evURL)
	}

	detRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(detRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, evURL, nil))
	if detRec.Code != http.StatusOK || !strings.Contains(detRec.Body.String(), `hx-target="#section-history-body"`) {
		t.Fatalf("history details from series modal must target #section-history-body (code=%d)", detRec.Code)
	}

	evID, _, _ := strings.Cut(evPath, "?")
	failRec := postHTMXForm(t, srv, "/activity/history/"+evID+"/failed", url.Values{testFormSeriesID: {seriesID}})
	if failRec.Code != http.StatusOK ||
		!strings.Contains(failRec.Body.String(), `History —`) ||
		!strings.Contains(failRec.Body.String(), `Marked release as failed and added to Blocklist.`) {
		t.Fatalf("mark failed from series history modal failed: code=%d", failRec.Code)
	}
}

// assertHTML5TemplateOOBIntact parses an HTMX row-swap response using HTMX 2.0.4's exact
// <body><template>...</template></body> wrapper under HTML5 parser rules, proving that:
// 1. The swapped <tr> carries hx-swap-oob="outerHTML" inside a <table hidden> wrapper (never bare <tr>).
// 2. Trailing <form hx-swap-oob="outerHTML"> elements retain their <button> children (never split/foster-parented).
// 3. No stray top-level <button> elements leak into the fragment outside an OOB wrapper.
func assertHTML5TemplateOOBIntact(t *testing.T, label, body, wantRowID string) {
	t.Helper()

	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<body><template class="internal-htmx-wrapper">` + body + `</template></body>`))
	if err != nil {
		t.Fatalf("%s: parse HTML5 template: %v", label, err)
	}
	tpl := doc.Find("template.internal-htmx-wrapper")
	if tpl.Find("table[hidden] tr#"+wantRowID+`[hx-swap-oob="outerHTML"]`).Length() != 1 {
		t.Fatalf("%s: expected <table hidden><tbody><tr id=%q hx-swap-oob=\"outerHTML\"> to prevent HTML5 table-body foster parenting", label, wantRowID)
	}
	if tpl.Children().Filter("button").Length() > 0 {
		t.Fatalf("%s: found %d stray top-level <button> element(s) leaked out of <form> under HTML5 <template> parsing", label, tpl.Children().Filter("button").Length())
	}
	tpl.Find(`form[hx-swap-oob="outerHTML"]`).Each(func(_ int, sel *goquery.Selection) {
		if sel.Find("button").Length() == 0 {
			id, _ := sel.Attr("id")
			t.Errorf("%s: OOB <form id=%q> lost its <button> child under HTML5 <template> parsing", label, id)
		}
	})
}
