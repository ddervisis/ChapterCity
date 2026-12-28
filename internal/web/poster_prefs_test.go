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

func TestSeriesIndexToolbarDropdownsOverviewAndPosterOptions(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, newSampleStubMeta())

	qps, err := libSvc.ListQualityProfiles(ctx)
	if err != nil || len(qps) == 0 {
		t.Fatalf("ListQualityProfiles = %d, err=%v", len(qps), err)
	}
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Primary Manga",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	alID := 100001
	if _, err := libSvc.AddSeries(ctx, library.AddSeriesInput{
		AniListID:        &alID,
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		MonitoringMode:   domain.MonitoringAll,
	}); err != nil {
		t.Fatalf("AddSeries: %v", err)
	}

	assertGETContains(t, srv, "/",
		`id="series-index-shell"`,
		`name="series-toolbar-menu"`,
		`popovertarget="poster-options-dialog"`,
		`/static/icons.svg#sort`,
		`/static/icons.svg#filter`,
		`Overview`,
		`minmax(11.5rem,1fr)`,
		`Primary Manga`,
	)

	assertGETContains(t, srv, "/?view=overview",
		`progress-track--detailed`,
		qps[0].Name,
		`Search Monitored — Starlight Almanac: Paper Moon`,
	)

	unmonRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(unmonRec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/?status=unmonitored", nil))
	unmonBody := unmonRec.Body.String()
	if unmonRec.Code != http.StatusOK || !strings.Contains(unmonBody, "No series match the current filter") || !strings.Contains(unmonBody, "Clear Filters") {
		t.Fatalf("GET /?status=unmonitored = %d, expected filtered empty state with Clear Filters", unmonRec.Code)
	}
	if strings.Contains(unmonBody, "Add a Root Folder") {
		t.Fatal("filtered empty state must not prompt to add a root folder")
	}

	assertPosterPrefsSaveAndReset(t, srv, qps[0].Name)
}

func assertPosterPrefsSaveAndReset(t *testing.T, srv *web.Server, qpName string) {
	t.Helper()
	ctx := t.Context()

	saveForm := url.Values{
		testFormReturnTo:        {"/"},
		"poster_size":           {"large"},
		"detailed_progress_bar": {testBoolTrue},
		"show_title":            {testBoolTrue},
		"show_monitored":        {testBoolTrue},
		"show_format":           {testBoolTrue},
		"show_quality_profile":  {testBoolTrue},
		"show_search":           {testBoolTrue},
	}
	saveRec := postHTMXForm(t, srv, "/preferences/posters", saveForm)
	if saveRec.Code != http.StatusOK {
		t.Fatalf("HTMX POST /preferences/posters = %d, want 200", saveRec.Code)
	}
	saveBody := saveRec.Body.String()
	for _, needle := range []string{
		`minmax(14.5rem,1fr)`,
		`progress-track--detailed`,
		qpName,
		`Search Monitored — Starlight Almanac: Paper Moon`,
		`Poster options saved.`,
	} {
		if !strings.Contains(saveBody, needle) {
			t.Fatalf("HTMX poster save body missing %q", needle)
		}
	}

	posterCookie := findCookie(saveRec.Result().Cookies(), "chaptercity_posters")
	if posterCookie == nil {
		t.Fatal("expected chaptercity_posters cookie to be set")
	}

	getReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	getReq.AddCookie(posterCookie)
	getRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `minmax(14.5rem,1fr)`) {
		t.Fatalf("GET / with poster cookie = %d, expected Large grid", getRec.Code)
	}

	resetRec := postHTMXForm(t, srv, "/preferences/posters", url.Values{testFormReturnTo: {"/"}, "action": {"reset"}})
	if resetRec.Code != http.StatusOK || !strings.Contains(resetRec.Body.String(), `minmax(11.5rem,1fr)`) || !strings.Contains(resetRec.Body.String(), "Poster options reset to defaults.") {
		t.Fatalf("HTMX poster reset = %d, expected Medium grid + reset toast", resetRec.Code)
	}

	// Non-HTMX redirect rejects open-redirect vectors like /\evil.example and //evil.example.
	for _, bad := range []string{`/\evil.example`, `//evil.example`, `https://evil.example/path`} {
		rec := postSameOriginForm(t, srv, "/preferences/posters", url.Values{testFormReturnTo: {bad}})
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
			t.Fatalf("POST /preferences/posters return_to=%q -> %d Location=%q, want 303 /", bad, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func postHTMXForm(t *testing.T, srv *web.Server, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, ck := range cookies {
		if ck.Name == name {
			return ck
		}
	}
	return nil
}
