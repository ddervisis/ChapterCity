package web_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/auth"
	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/metadata"
	"github.com/ddervisis/ChapterCity/internal/web"
)

type stubHealth struct {
	err error
}

func (s stubHealth) CheckReadiness(_ context.Context) error {
	return s.err
}

type stubMetaService struct {
	hits     []metadata.SearchResult
	resolved *metadata.ResolvedSeries
}

func (s *stubMetaService) Search(_ context.Context, _ string, _ metadata.SearchOptions) ([]metadata.SearchResult, error) {
	return s.hits, nil
}

func (s *stubMetaService) ResolveSeries(_ context.Context, _ metadata.ResolveRequest) (*metadata.ResolvedSeries, error) {
	return s.resolved, nil
}

func newTestServer(t *testing.T, method domain.AuthMethod, healthErr error) (*web.Server, *config.Config, *auth.Service) {
	t.Helper()

	srv, cfg, authSvc, _ := newTestServerWithMeta(t, method, healthErr, &stubMetaService{})
	return srv, cfg, authSvc
}

func newTestServerWithMeta(t *testing.T, method domain.AuthMethod, healthErr error, metaSvc metadata.Service) (*web.Server, *config.Config, *auth.Service, *library.Service) {
	t.Helper()

	dir := t.TempDir()
	cfg, err := config.Load(func(k string) string {
		switch k {
		case "CONFIG_DIR":
			return dir
		case "APP_ENV":
			return "development"
		case "CHAPTERCITY_AUTH_METHOD":
			return string(method)
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	store, err := db.Open(t.Context(), filepath.Join(dir, "chaptercity.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	authSvc, err := auth.NewService(cfg, store)
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}

	covers, err := media.NewCoverCache(dir, nil)
	if err != nil {
		t.Fatalf("media.NewCoverCache: %v", err)
	}
	t.Cleanup(func() { _ = covers.Close() })

	libSvc, err := library.NewService(t.Context(), store, metaSvc, covers, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("library.NewService: %v", err)
	}

	logger := slog.New(slog.DiscardHandler)
	srv := web.NewServer(cfg, logger, authSvc, stubHealth{err: healthErr}, libSvc, covers)

	return srv, cfg, authSvc, libSvc
}

func TestHealthzAndReadyz(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srvOK, _, _ := newTestServer(t, domain.AuthNone, nil)

	rec := httptest.NewRecorder()
	srvOK.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200", rec.Code)
	}

	rec = httptest.NewRecorder()
	srvOK.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /readyz = %d, want 200", rec.Code)
	}

	srvBad, _, _ := newTestServer(t, domain.AuthNone, errors.New("db down"))
	rec = httptest.NewRecorder()
	srvBad.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz (unhealthy) = %d, want 503", rec.Code)
	}
}

func TestThemeCookieZeroFOUCAndUniqueNavBadges(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _ := newTestServer(t, domain.AuthNone, nil)

	form := url.Values{"theme": {"dark"}, "return_to": {"/system/status"}}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/preferences/theme", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /preferences/theme = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/system/status" {
		t.Fatalf("Location = %q, want /system/status", loc)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected theme cookie to be set")
	}

	getReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	getReq.AddCookie(cookies[0])
	getRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", getRec.Code)
	}
	body := getRec.Body.String()
	if !strings.Contains(body, `data-theme="dark"`) {
		t.Fatal(`expected data-theme="dark" on <html>`)
	}
	if !strings.Contains(getRec.Header().Get("Vary"), "HX-Request") {
		t.Fatalf("Vary = %q, want HX-Request", getRec.Header().Get("Vary"))
	}
	for _, id := range []string{`id="nav-badge-wanted"`, `id="nav-badge-queue"`, `id="nav-badge-health"`} {
		if count := strings.Count(body, id); count != 1 {
			t.Fatalf("expected %s exactly once in rendered HTML, got %d", id, count)
		}
	}
	if strings.Contains(body, `class="chip tabular-nums"`) {
		t.Fatal("zero-count nav badges must not render empty chip pills")
	}
}

func TestHTMXPartialAndErrorContract(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _ := newTestServer(t, domain.AuthNone, nil)

	hxReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	hxReq.Header.Set("HX-Request", "true")
	hxRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(hxRec, hxReq)

	if hxRec.Code != http.StatusOK {
		t.Fatalf("HTMX GET / = %d, want 200", hxRec.Code)
	}
	if strings.Contains(strings.ToLower(hxRec.Body.String()), "<!doctype html>") {
		t.Fatal("HTMX partial must not return full HTML document")
	}

	errReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/does-not-exist", nil)
	errReq.Header.Set("HX-Request", "true")
	errRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(errRec, errReq)

	if errRec.Code != http.StatusNotFound {
		t.Fatalf("HTMX 404 status = %d, want 404", errRec.Code)
	}
	if errRec.Header().Get("HX-Reswap") != "none" {
		t.Fatalf("HX-Reswap = %q, want none", errRec.Header().Get("HX-Reswap"))
	}
	if !strings.Contains(errRec.Header().Get("Vary"), "HX-Request") {
		t.Fatalf("HTMX error Vary = %q, want HX-Request", errRec.Header().Get("Vary"))
	}
	if !strings.Contains(errRec.Body.String(), `hx-swap-oob="innerHTML"`) {
		t.Fatal("HTMX error must render ToastErrorOOB")
	}
}

func TestCSRFBlocksCrossOriginPost(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _ := newTestServer(t, domain.AuthNone, nil)

	form := url.Values{"theme": {"dark"}}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/preferences/theme", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST status = %d, want 403", rec.Code)
	}
}

func TestAPIKeyHeaderOnlyAndOPDSAuth(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, cfg, authSvc := newTestServer(t, domain.AuthForms, nil)
	if err := authSvc.SetupAdmin(ctx, "admin", "very-secure-password-123"); err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/system/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1 without key = %d, want 401", rec.Code)
	}

	qReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/system/status?apikey="+cfg.Auth.APIKey, nil)
	qReq.Header.Set("X-Api-Key", cfg.Auth.APIKey)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, qReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1 with ?apikey= = %d, want 401", rec.Code)
	}

	okReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/system/status", nil)
	okReq.Header.Set("X-Api-Key", cfg.Auth.APIKey)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, okReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1 with X-Api-Key = %d, want 200", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/opds", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /opds unauthenticated = %d, want 401", rec.Code)
	}
	if rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("expected WWW-Authenticate header on /opds 401")
	}

	opdsKeyReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/opds", nil)
	opdsKeyReq.Header.Set("X-Api-Key", cfg.Auth.APIKey)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, opdsKeyReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /opds with X-Api-Key = %d, want 200", rec.Code)
	}

	opdsBasicReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/opds", nil)
	opdsBasicReq.SetBasicAuth("admin", "very-secure-password-123")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, opdsBasicReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /opds with Basic auth = %d, want 200", rec.Code)
	}
}

func TestFormsAuthFlowAndBruteForceRateLimit(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _ := newTestServer(t, domain.AuthForms, nil)

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/setup" {
		t.Fatalf("GET / before setup = %d (%q), want 303 /setup", rec.Code, rec.Header().Get("Location"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "HX-Request") {
		t.Fatalf("auth redirect Vary = %q, want HX-Request", rec.Header().Get("Vary"))
	}

	setupForm := url.Values{"username": {"admin"}, "password": {"very-secure-password-123"}}
	setupReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/setup", strings.NewReader(setupForm.Encode()))
	setupReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	setupReq.Header.Set("Sec-Fetch-Site", "same-origin")
	setupRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(setupRec, setupReq)

	if setupRec.Code != http.StatusSeeOther || setupRec.Header().Get("Location") != "/" {
		t.Fatalf("POST /setup = %d (%q), want 303 /", setupRec.Code, setupRec.Header().Get("Location"))
	}
	sessionCookies := setupRec.Result().Cookies()
	if len(sessionCookies) == 0 {
		t.Fatal("expected session cookie after setup")
	}

	authReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	authReq.AddCookie(sessionCookies[0])
	authRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("authenticated GET / = %d, want 200", authRec.Code)
	}

	// Spoofed X-Forwarded-For / X-Real-IP headers must NOT bypass per-IP rate limiting.
	for attempt := 1; attempt <= 6; attempt++ {
		badForm := url.Values{"username": {"admin"}, "password": {"wrong-password-123"}}
		loginReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/login", strings.NewReader(badForm.Encode()))
		loginReq.RemoteAddr = "198.51.100.10:12345"
		loginReq.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('0'+attempt)))
		loginReq.Header.Set("X-Real-IP", "203.0.113."+string(rune('0'+attempt)))
		loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		loginReq.Header.Set("Sec-Fetch-Site", "same-origin")
		loginRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(loginRec, loginReq)

		want := http.StatusUnauthorized
		if attempt == 6 {
			want = http.StatusTooManyRequests
		}
		if loginRec.Code != want {
			t.Fatalf("attempt %d status = %d, want %d", attempt, loginRec.Code, want)
		}
	}
}

func TestExternalAuthAndNoneOPDSModes(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	// AuthNone allows unauthenticated Web UI and /opds, while /api/v1 still requires X-Api-Key.
	srvNone, cfgNone, _ := newTestServer(t, domain.AuthNone, nil)
	rec := httptest.NewRecorder()
	srvNone.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/opds", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /opds (auth=none) = %d, want 200", rec.Code)
	}
	rec = httptest.NewRecorder()
	srvNone.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/system/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1 (auth=none, no key) = %d, want 401", rec.Code)
	}
	apiReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/system/status", nil)
	apiReq.Header.Set("X-Api-Key", cfgNone.Auth.APIKey)
	rec = httptest.NewRecorder()
	srvNone.Handler().ServeHTTP(rec, apiReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1 (auth=none, valid key) = %d, want 200", rec.Code)
	}

	// AuthExternal bypasses Web UI login, enforces /api/v1 and /opds, and does not accept admin password on /opds.
	srvExt, cfgExt, authExt := newTestServer(t, domain.AuthExternal, nil)
	if err := authExt.SetupAdmin(ctx, "admin", "very-secure-password-123"); err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}

	rec = httptest.NewRecorder()
	srvExt.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / (auth=external) = %d, want 200", rec.Code)
	}

	rec = httptest.NewRecorder()
	srvExt.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/opds", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /opds (auth=external, unauthenticated) = %d, want 401", rec.Code)
	}

	opdsAdminReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/opds", nil)
	opdsAdminReq.SetBasicAuth("admin", "very-secure-password-123")
	rec = httptest.NewRecorder()
	srvExt.Handler().ServeHTTP(rec, opdsAdminReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /opds (auth=external, forms admin creds) = %d, want 401", rec.Code)
	}

	opdsKeyReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/opds", nil)
	opdsKeyReq.SetBasicAuth("reader", cfgExt.Auth.APIKey)
	rec = httptest.NewRecorder()
	srvExt.Handler().ServeHTTP(rec, opdsKeyReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /opds (auth=external, api key basic) = %d, want 200", rec.Code)
	}
}

func TestRedactAttrScrubsSecrets(t *testing.T) {
	t.Parallel()

	if got := web.RedactAttr(nil, slog.String("X-Api-Key", "secret123")).Value.String(); got != "[REDACTED]" {
		t.Fatalf("X-Api-Key attr = %q, want [REDACTED]", got)
	}
	if got := web.RedactAttr(nil, slog.String("query", "foo=bar&apikey=abc123&token=xyz")).Value.String(); strings.Contains(got, "abc123") || strings.Contains(got, "xyz") {
		t.Fatalf("query attr leaked secret: %q", got)
	}
	if got := web.RedactAttr(nil, slog.String("method", "GET")).Value.String(); got != "GET" {
		t.Fatalf("non-secret attr = %q, want GET", got)
	}
}

func TestM1LibraryProfilesAddSeriesAndDetailFlow(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, newFrierenStubMeta())

	for _, path := range []string{"/settings/libraries", "/settings/profiles", "/settings/general"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rec.Code)
		}
	}

	qps, err := libSvc.ListQualityProfiles(ctx)
	if err != nil || len(qps) == 0 {
		t.Fatalf("ListQualityProfiles: %v", err)
	}

	libRec := postSameOriginForm(t, srv, "/settings/libraries", url.Values{
		"name":                       {"Manga"},
		"root_path":                  {t.TempDir()},
		"default_quality_profile_id": {qps[0].ID.String()},
	})
	if libRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/libraries = %d, want 303", libRec.Code)
	}

	libs, err := libSvc.ListLibraries(ctx)
	if err != nil || len(libs) != 1 {
		t.Fatalf("ListLibraries = %d, %v; want 1", len(libs), err)
	}

	assertGETContains(t, srv, "/add?q=Frieren", "Frieren: Beyond Journey", "Kanehito Yamada")
	assertSettingsUpdateRoutes(t, srv, libSvc, libs[0].Entity.ID.String(), libs[0].Entity.RootPath, qps[0].ID.String())

	addRec := postSameOriginForm(t, srv, "/add", url.Values{
		"anilist_id":         {"118586"},
		"mangadex_id":        {"md-frieren"},
		"library_id":         {libs[0].Entity.ID.String()},
		"quality_profile_id": {qps[0].ID.String()},
		"monitoring_mode":    {"all"},
	})
	loc := addRec.Header().Get("Location")
	if addRec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/series/") {
		t.Fatalf("POST /add = %d (%q), want 303 /series/...", addRec.Code, loc)
	}

	assertGETContains(t, srv, loc, "Volume 1", "Ch. 1")
	assertGETContains(t, srv, "/?q=Funeral", "Frieren: Beyond Journey")
}

func assertSettingsUpdateRoutes(t *testing.T, srv *web.Server, libSvc *library.Service, libID, rootPath, qpID string) {
	t.Helper()

	editLibRec := postSameOriginForm(t, srv, "/settings/libraries/"+libID, url.Values{
		"name":                       {"Manga Updated"},
		"root_path":                  {rootPath},
		"default_quality_profile_id": {qpID},
	})
	if editLibRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/libraries/:id = %d, want 303", editLibRec.Code)
	}

	rps, err := libSvc.ListReleaseProfiles(t.Context())
	if err != nil || len(rps) == 0 {
		t.Fatalf("ListReleaseProfiles: %v", err)
	}
	editRPRec := postSameOriginForm(t, srv, "/settings/profiles/release/"+rps[0].ID.String(), url.Values{
		"name":                {"English + Japanese"},
		"preferred_languages": {"en, ja"},
		"prefer_protocol":     {"torrent"},
	})
	if editRPRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/profiles/release/:id = %d, want 303", editRPRec.Code)
	}
}

func newFrierenStubMeta() *stubMetaService {
	alID := 118586
	vol1 := 1.0
	return &stubMetaService{
		hits: []metadata.SearchResult{
			{
				AniListID:      &alID,
				MangaDexID:     "md-frieren",
				TitleCanonical: "Frieren: Beyond Journey's End",
				TitleRomaji:    "Sousou no Frieren",
				Authors:        []string{"Kanehito Yamada"},
				Artists:        []string{"Tsukasa Abe"},
				MediaType:      domain.MediaTypeManga,
				Status:         domain.PublicationStatusReleasing,
				Sources:        []string{"anilist", "mangadex"},
			},
		},
		resolved: &metadata.ResolvedSeries{
			AniListID:      &alID,
			MangaDexID:     "md-frieren",
			TitleCanonical: "Frieren: Beyond Journey's End",
			TitleRomaji:    "Sousou no Frieren",
			Aliases:        []metadata.AliasEntry{{Alias: "Frieren at the Funeral", Source: "anilist"}},
			MediaType:      domain.MediaTypeManga,
			ReadingMode:    domain.ReadingModeRTL,
			Status:         domain.PublicationStatusReleasing,
			Genres:         []string{"Adventure", "Fantasy"},
			Volumes:        []metadata.CanonicalVolume{{VolumeNumber: 1, VolumeDisplay: "1"}},
			Chapters: []metadata.CanonicalChapter{
				{Kind: domain.ChapterKindMain, NumberNumeric: 1, NumberDisplay: "1", VolumeNumber: &vol1, VolumeDisplay: "1", Title: "The Journey's End", Source: domain.MetadataSourceMangaDex},
			},
		},
	}
}

func postSameOriginForm(t *testing.T, srv *web.Server, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func assertGETContains(t *testing.T, srv *web.Server, path string, needles ...string) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", path, rec.Code)
	}
	body := rec.Body.String()
	for _, needle := range needles {
		if !strings.Contains(body, needle) {
			t.Fatalf("GET %s missing expected %q", path, needle)
		}
	}
}
