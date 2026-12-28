package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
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

	assertLivePollingEndpoints(t, srv)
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

func assertLivePollingEndpoints(t *testing.T, srv *web.Server) {
	t.Helper()

	assertGETContains(t, srv, "/", `id="nav-badges-poller"`, `hx-get="/partials/nav-badges"`, `hx-trigger="every 10s"`)
	assertGETContains(t, srv, "/activity/queue", `id="activity-queue-panel"`, `hx-trigger="every 5s"`)
	assertGETContains(t, srv, "/activity/history", `id="activity-history-shell"`, `id="activity-history-panel"`, `hx-trigger="every 10s"`)
	assertGETContains(t, srv, "/system/tasks", `id="tasks-panel"`, `hx-trigger="every 10s"`)
	assertGETContains(t, srv, "/system/status", `id="system-status-panel"`, `hx-trigger="every 15s"`)
	assertGETContains(t, srv, "/partials/nav-badges", `id="nav-badge-wanted"`, `id="nav-badge-queue"`, `id="nav-badge-health"`)
}
