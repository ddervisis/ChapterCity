package web_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/auth"
	"github.com/ddervisis/ChapterCity/internal/config"
	ccrypto "github.com/ddervisis/ChapterCity/internal/crypto"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/indexer/scanlator"
	"github.com/ddervisis/ChapterCity/internal/jobs"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/metadata"
	"github.com/ddervisis/ChapterCity/internal/notify"
	"github.com/ddervisis/ChapterCity/internal/sysops"
	"github.com/ddervisis/ChapterCity/internal/web"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	testSampleMDID      = "md-sample"
	testSeriesStarlight = "Starlight Almanac"
	testExtPNG          = ".png"
	testFieldKind       = "kind"
	testFieldEnabled    = "enabled"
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

	taskQueue, acqSvc, notifySvc := newTestJobsAndAcq(t, dir, store)
	logStore, err := sysops.NewLogStore(dir)
	if err != nil {
		t.Fatalf("sysops.NewLogStore: %v", err)
	}
	t.Cleanup(func() { _ = logStore.Close() })
	sysSvc := sysops.NewService(cfg, store, logStore)

	logger := slog.New(slog.NewJSONHandler(logStore, nil))
	srv := web.NewServer(web.ServerDeps{
		Config:      cfg,
		Logger:      logger,
		Auth:        authSvc,
		Health:      stubHealth{err: healthErr},
		Library:     libSvc,
		Covers:      covers,
		PublicHTTP:  &http.Client{},
		Tasks:       taskQueue,
		Acquisition: acqSvc,
		Notify:      notifySvc,
		SysOps:      sysSvc,
	})

	return srv, cfg, authSvc, libSvc
}

func newTestJobsAndAcq(t *testing.T, dir string, store *db.Store) (*jobs.Queue, *acquisition.Service, *notify.Service) {
	t.Helper()
	key, err := ccrypto.LoadOrGenerateKey(dir, "")
	if err != nil {
		t.Fatalf("LoadOrGenerateKey: %v", err)
	}
	cipher, err := ccrypto.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	taskQueue, err := jobs.NewQueue(t.Context(), store, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("jobs.NewQueue: %v", err)
	}
	notifySvc := notify.NewService(db.NewConnectionRepository(store), cipher, &http.Client{}, &http.Client{}, slog.New(slog.DiscardHandler))
	acqSvc, err := acquisition.NewService(store, cipher, dir, &http.Client{}, &http.Client{}, nil, notifySvc, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("acquisition.NewService: %v", err)
	}
	if err := acqSvc.EnsureDefaultCBZClient(t.Context()); err != nil {
		t.Fatalf("EnsureDefaultCBZClient: %v", err)
	}

	return taskQueue, acqSvc, notifySvc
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

	form := url.Values{"theme": {"dark"}, testFormReturnTo: {"/system/status"}}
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
	if !strings.Contains(body, `id="theme-state" hidden data-theme="dark"`) {
		t.Fatal(`expected hidden #theme-state marker with data-theme="dark" in rendered HTML`)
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
	assertHTMXThemeSwitchNoReload(t, srv)
	assertDarkThemeStylesheet(t, srv)
}

func assertHTMXThemeSwitchNoReload(t *testing.T, srv *web.Server) {
	t.Helper()

	form := url.Values{"theme": {"light"}, testFormReturnTo: {"/settings/indexers"}}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/preferences/theme", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("HTMX POST /preferences/theme = %d, want 200", rec.Code)
	}
	if rec.Header().Get("HX-Refresh") != "" {
		t.Fatal("HTMX theme switch must not emit HX-Refresh full-page reload")
	}
	body := rec.Body.String()
	for _, needle := range []string{
		`id="theme-state" hidden data-theme="light" hx-swap-oob="outerHTML"`,
		`id="theme-switcher-desktop"`,
		`id="theme-switcher-mobile"`,
	} {
		if !strings.Contains(body, needle) {
			t.Fatalf("HTMX theme switch response missing %q", needle)
		}
	}
}

func assertDarkThemeStylesheet(t *testing.T, srv *web.Server) {
	t.Helper()

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/static/site.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /static/site.css = %d, want 200", rec.Code)
	}
	css := rec.Body.String()
	for _, needle := range []string{"#15131c", "#1e1b28", "--color-border", "--color-accent"} {
		if !strings.Contains(css, needle) {
			t.Fatalf("/static/site.css missing dark-theme token %q", needle)
		}
	}
	if strings.Contains(css, "#e6ddd0") {
		t.Fatal("/static/site.css still contains retired light-sticker dark-mode override #e6ddd0")
	}
	for _, stale := range []string{"#6b5317", "#2e2618"} {
		if strings.Contains(css, stale) {
			t.Fatalf("/static/site.css still contains stale Auto dark-mode token %q", stale)
		}
	}
	assertDarkAutoThemeParity(t)
}

func assertDarkAutoThemeParity(t *testing.T) {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("..", "..", "assets", "styles", "base.css"))
	if err != nil {
		t.Fatalf("read assets/styles/base.css: %v", err)
	}
	src := string(raw)

	darkTokens := extractBraceBlock(t, src, `:root:has(#theme-state[data-theme="dark"])`)
	autoTokens := extractBraceBlock(t, src, `:root:has(#theme-state[data-theme="auto"])`)
	if normalizeCSSForParity(darkTokens) != normalizeCSSForParity(autoTokens) {
		t.Fatalf("Dark and Auto token blocks in assets/styles/base.css drifted:\nDark: %s\nAuto: %s", darkTokens, autoTokens)
	}

	utilBlock := extractBraceBlock(t, src, "@layer utilities")
	mediaStart := strings.Index(utilBlock, "@media (prefers-color-scheme: dark)")
	if mediaStart < 0 {
		t.Fatal("@layer utilities missing @media (prefers-color-scheme: dark) block")
	}
	darkUtils := utilBlock[:mediaStart]
	autoUtils := strings.ReplaceAll(extractBraceBlock(t, utilBlock[mediaStart:], "@media (prefers-color-scheme: dark)"), `:root:has(#theme-state[data-theme="auto"])`, `:root:has(#theme-state[data-theme="dark"])`)
	if normalizeCSSForParity(darkUtils) != normalizeCSSForParity(autoUtils) {
		t.Fatal("Dark and Auto utility rules in assets/styles/base.css drifted")
	}
}

func extractBraceBlock(t *testing.T, src, header string) string {
	t.Helper()

	idx := strings.Index(src, header)
	if idx < 0 {
		t.Fatalf("CSS header %q not found", header)
	}
	open := strings.IndexByte(src[idx+len(header):], '{')
	if open < 0 {
		t.Fatalf("opening brace for %q not found", header)
	}
	start := idx + len(header) + open + 1
	depth := 1
	for i := start; i < len(src); i++ {
		switch src[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[start:i]
			}
		}
	}
	t.Fatalf("unterminated CSS block for %q", header)
	return ""
}

func normalizeCSSForParity(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				break
			}
			i += end + 4
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return strings.Join(strings.Fields(b.String()), " ")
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
	if errRec.Header().Get("HX-Reswap") != testValNone {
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
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, newSampleStubMeta())

	for _, path := range []string{"/settings", "/settings/media", "/settings/profiles", "/settings/general"} {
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

	libRec := postSameOriginForm(t, srv, "/settings/root-folders", url.Values{
		testFormName:                 {"Manga"},
		"root_path":                  {t.TempDir()},
		"default_quality_profile_id": {qps[0].ID.String()},
	})
	if libRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/root-folders = %d, want 303", libRec.Code)
	}

	libs, err := libSvc.ListLibraries(ctx)
	if err != nil || len(libs) != 1 {
		t.Fatalf("ListLibraries = %d, %v; want 1", len(libs), err)
	}

	assertGETContains(t, srv, "/add?q=Starlight", "Starlight Almanac", "A. Author")
	assertSettingsUpdateRoutes(t, srv, libSvc, libs[0].Entity.ID.String(), libs[0].Entity.RootPath, qps[0].ID.String())

	addRec := postSameOriginForm(t, srv, "/add", url.Values{
		"anilist_id":         {"100001"},
		"mangadex_id":        {testSampleMDID},
		testFieldLibraryID:   {libs[0].Entity.ID.String()},
		"quality_profile_id": {qps[0].ID.String()},
		"monitoring_mode":    {"all"},
	})
	loc := addRec.Header().Get("Location")
	if addRec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/series/") {
		t.Fatalf("POST /add = %d (%q), want 303 /series/...", addRec.Code, loc)
	}

	assertGETContains(t, srv, loc, "Volume 1", "Ch. 1")
	assertGETContains(t, srv, "/?q=Harbor", "Starlight Almanac")
}

func TestAddSeriesCoverProxyRoute(t *testing.T) {
	t.Parallel()

	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 10, 14))
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	pngBytes := pngBuf.Bytes()

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/covers/sample.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(imgSrv.Close)

	meta := &stubMetaService{
		hits: []metadata.SearchResult{{
			MangaDexID:     testSampleMDID,
			TitleCanonical: "Starlight Almanac",
			MediaType:      domain.MediaTypeManga,
			Status:         domain.PublicationStatusReleasing,
			CoverURL:       imgSrv.URL + "/covers/sample.png",
			Sources:        []string{"mangadex"},
		}},
	}
	srv, _, _, _ := newTestServerWithMeta(t, domain.AuthNone, nil, meta)

	addRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(addRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/add?q=Starlight", nil))
	body := addRec.Body.String()
	if addRec.Code != http.StatusOK {
		t.Fatalf("GET /add?q=Starlight = %d, want 200", addRec.Code)
	}
	if strings.Contains(body, imgSrv.URL) {
		t.Fatalf("expected /add HTML to proxy cover URL instead of exposing %q directly", imgSrv.URL)
	}

	const marker = `src="/add/cover/`
	_, rest, ok := strings.Cut(body, marker)
	if !ok {
		t.Fatalf("expected proxied cover src %q in /add HTML", marker)
	}
	tok, _, ok := strings.Cut(rest, `"`)
	if !ok || tok == "" {
		t.Fatalf("failed to parse cover proxy token from %q", rest)
	}

	// Valid token returns validated PNG with nosniff and private cache headers.
	assertCoverProxyResponse(t, srv, "/add/cover/"+tok, pngBytes)

	// Unknown token returns 404 (cannot be abused as an open proxy).
	missRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(missRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/add/cover/nonexistent-token", nil))
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("GET /add/cover/nonexistent-token = %d, want 404", missRec.Code)
	}
}

func TestSeriesDetailZeroChapterVolumePackRendering(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	meta := newSampleStubMeta()
	meta.resolved.Volumes = []metadata.CanonicalVolume{
		{VolumeNumber: 1, VolumeDisplay: "1"},
		{VolumeNumber: 2, VolumeDisplay: "2"},
		{VolumeNumber: 3, VolumeDisplay: "3"},
	}
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, meta)

	qps, _ := libSvc.ListQualityProfiles(ctx)
	rootDir := t.TempDir()
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manhwa",
		RootPath:              rootDir,
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	alID := 100001
	ser, err := libSvc.AddSeries(ctx, library.AddSeriesInput{
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		AniListID:        &alID,
		MonitoringMode:   domain.MonitoringAll,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}

	libRoot, err := os.OpenRoot(rootDir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = libRoot.Close() })

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	vol2Rel := ser.FolderName + "/Starlight Almanac - Vol. 02.cbz"
	if err := media.PackageCBZ(libRoot, vol2Rel, []media.PageInput{{Extension: testExtPNG, Data: pngBuf.Bytes()}}, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: ser.TitleCanonical, Number: "2", Publisher: "Ize Press"},
	}); err != nil {
		t.Fatalf("PackageCBZ: %v", err)
	}
	if _, err := libSvc.RescanSeriesDisk(ctx, ser.ID); err != nil {
		t.Fatalf("RescanSeriesDisk: %v", err)
	}

	assertGETContains(
		t,
		srv,
		"/series/"+ser.ID.String(),
		"1 / 3 Vols · 0 / 2 Ch.",
		`id="volumes-table-card"`,
		`id="table-options-volumes"`,
		`id="section-history-dialog"`,
		`section-header-bar`,
		`hover-card--top`,
		`Volume 1 Information`,
		`Volume Information`,
		`With Files`,
		`Size on disk`,
		`/static/icons.svg#circle-chevron-down`,
		`/static/icons.svg#history`,
		`/static/icons.svg#wrench`,
		`hx-get="/series/`+ser.ID.String()+`/history-dialog"`,
		"Volume 2",
		"CBZ · Official Digital Volume",
		"✓ Official",
		"Starlight Almanac - Vol. 02.cbz",
		"Missing",
	)

	assertScopedSeriesDialogs(t, srv, ser.ID.String())

	// Series Index grid & table show volume progress ("1 / 3 Vols", 33% bar) instead of "0 / 2".
	assertGETContains(t, srv, "/", "1 / 3 Vols", "width:33%")
	assertGETContains(t, srv, "/?view=table", "1 / 3 Vols")
	assertGETContains(t, srv, "/?status=missing", ser.TitleCanonical)

	// Completing all 3 volumes fills the progress bar to 100% and removes the series from status=missing.
	for _, v := range []struct {
		file string
		num  string
	}{
		{file: "/Starlight Almanac - Vol. 01.cbz", num: "1"},
		{file: "/Starlight Almanac - Vol. 03.cbz", num: "3"},
	} {
		if err := media.PackageCBZ(libRoot, ser.FolderName+v.file, []media.PageInput{{Extension: testExtPNG, Data: pngBuf.Bytes()}}, media.PackageOptions{
			ComicInfo: &media.ComicInfo{Series: ser.TitleCanonical, Number: v.num},
		}); err != nil {
			t.Fatalf("PackageCBZ %s: %v", v.file, err)
		}
	}
	if _, err := libSvc.RescanSeriesDisk(ctx, ser.ID); err != nil {
		t.Fatalf("RescanSeriesDisk(complete): %v", err)
	}
	assertGETContains(t, srv, "/", "3 / 3 Vols", "width:100%")
	missRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(missRec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/?status=missing", nil))
	if missRec.Code != http.StatusOK || strings.Contains(missRec.Body.String(), ser.TitleCanonical) {
		t.Fatalf("GET /?status=missing should exclude complete volume collection (code=%d)", missRec.Code)
	}
}

func assertScopedSeriesDialogs(t *testing.T, srv *web.Server, seriesID string) {
	t.Helper()

	assertGETContains(t, srv, "/series/"+seriesID+"/files-dialog?scope=volumes", "Manage Files — Volumes", "Starlight Almanac - Vol. 02.cbz")
	chFilesRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(chFilesRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/"+seriesID+"/files-dialog?scope=chapters", nil))
	if chFilesRec.Code != http.StatusOK || !strings.Contains(chFilesRec.Body.String(), "Manage Files — Chapters") || strings.Contains(chFilesRec.Body.String(), "Starlight Almanac - Vol. 02.cbz") {
		t.Fatalf("scoped chapters files-dialog leaked volume pack or failed: code=%d", chFilesRec.Code)
	}
	assertGETContains(t, srv, "/series/"+seriesID+"/history-dialog", "History — Starlight Almanac", "No history events recorded for this series yet.")
	assertGETContains(t, srv, "/series/"+seriesID+"/history-dialog?scope=volumes", "History — Volumes", "No history events recorded for this section yet.")
	assertGETContains(t, srv, "/series/"+seriesID+"/history-dialog?scope=chapters", "History — Chapters", "No history events recorded for this section yet.")

	assertSeriesExpandToggle(t, srv, seriesID)

	// Top toolbar omits series-level Interactive Search and wraps Refresh & Scan on 2 lines.
	pageRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pageRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/"+seriesID, nil))
	pageBody := pageRec.Body.String()
	if pageRec.Code != http.StatusOK ||
		strings.Contains(pageBody, `<span>Interactive Search</span>`) ||
		!strings.Contains(pageBody, `<span>Refresh &amp;<br>Scan</span>`) ||
		!strings.Contains(pageBody, `<span>Manage<br>Files</span>`) ||
		!strings.Contains(pageBody, `id="series-search-monitored"`) {
		t.Fatalf("series detail top toolbar contract failed (code=%d)", pageRec.Code)
	}

	assertDisabledSearchStates(t, srv, seriesID)
}

func assertDisabledSearchStates(t *testing.T, srv *web.Server, seriesID string) {
	t.Helper()

	// Unmonitoring the series itself must NOT disable Search Monitored or section #search while chapters/volumes remain monitored.
	unmonRec := postHTMXMonitor(t, srv, "/series/"+seriesID+"/monitor", nil)
	if unmonRec.Code != http.StatusOK || strings.Contains(unmonRec.Body.String(), `No monitored volumes in this section`) {
		t.Fatalf("series unmonitor must not disable section search while chapters/volumes are monitored: code=%d", unmonRec.Code)
	}
	remonRec := postHTMXMonitor(t, srv, "/series/"+seriesID+"/monitor", nil)
	if remonRec.Code != http.StatusOK {
		t.Fatalf("series re-monitor failed: code=%d", remonRec.Code)
	}

	// Applying bulk preset "none" unmonitors all chapters & volumes, disabling both top-bar Search Monitored
	// (via OOB #series-search-monitored) and section-level #search icons.
	noneRec := postHTMXMonitor(t, srv, "/series/"+seriesID+"/monitoring", url.Values{"preset": {string(domain.BulkMonitorNone)}})
	noneBody := noneRec.Body.String()
	if noneRec.Code != http.StatusOK ||
		!strings.Contains(noneBody, `id="series-search-monitored" hx-swap-oob="outerHTML"`) ||
		!strings.Contains(noneBody, `No monitored chapters or volumes in this series`) ||
		!strings.Contains(noneBody, `No monitored volumes in this section`) {
		t.Fatalf("bulk preset=none should disable Search Monitored & section search: code=%d", noneRec.Code)
	}
	// Restore monitoring so subsequent assertions in caller see monitored targets again.
	allRec := postHTMXMonitor(t, srv, "/series/"+seriesID+"/monitoring", url.Values{"preset": {string(domain.BulkMonitorAll)}})
	if allRec.Code != http.StatusOK || strings.Contains(allRec.Body.String(), `No monitored chapters or volumes in this series`) {
		t.Fatalf("bulk preset=all should re-enable Search Monitored: code=%d", allRec.Code)
	}
}

func assertSeriesExpandToggle(t *testing.T, srv *web.Server, seriesID string) {
	t.Helper()

	collapseReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/"+seriesID+"?expand=none", nil)
	collapseReq.Header.Set("HX-Request", "true")
	collapseRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(collapseRec, collapseReq)
	collapseBody := collapseRec.Body.String()
	if collapseRec.Code != http.StatusOK ||
		!strings.Contains(collapseBody, `id="series-expand-toggle" hx-swap-oob="outerHTML"`) ||
		!strings.Contains(collapseBody, `Expand All`) ||
		strings.Contains(collapseBody, `id="volumes-table-card" open`) ||
		strings.Contains(collapseBody, `section-header-bar grid grid-cols-[1fr_auto_1fr] items-center gap-3 border-b-2`) ||
		strings.Contains(collapseBody, `volume-group-card surface overflow-hidden rounded-2xl border-2 border-ink bg-paper-soft shadow-key-sm`) {
		t.Fatalf("expand=none HTMX response failed contract: code=%d", collapseRec.Code)
	}

	expandReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/"+seriesID+"?expand=all", nil)
	expandReq.Header.Set("HX-Request", "true")
	expandRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(expandRec, expandReq)
	expandBody := expandRec.Body.String()
	if expandRec.Code != http.StatusOK ||
		!strings.Contains(expandBody, `id="series-expand-toggle" hx-swap-oob="outerHTML"`) ||
		!strings.Contains(expandBody, `Collapse All`) ||
		!strings.Contains(expandBody, `id="volumes-table-card" open`) {
		t.Fatalf("expand=all HTMX response failed contract: code=%d", expandRec.Code)
	}
}

func assertCoverProxyResponse(t *testing.T, srv *web.Server, path string, wantBytes []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", path, rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=3600" {
		t.Fatalf("Cache-Control = %q, want private, max-age=3600", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), wantBytes) {
		t.Fatalf("proxied PNG bytes mismatch (got %d bytes, want %d)", rec.Body.Len(), len(wantBytes))
	}
}

func assertSettingsUpdateRoutes(t *testing.T, srv *web.Server, libSvc *library.Service, libID, rootPath, qpID string) {
	t.Helper()

	editLibRec := postSameOriginForm(t, srv, "/settings/root-folders/"+libID, url.Values{
		"name":                       {"Manga Updated"},
		"root_path":                  {rootPath},
		"default_quality_profile_id": {qpID},
	})
	if editLibRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/root-folders/:id = %d, want 303", editLibRec.Code)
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

func newSampleStubMeta() *stubMetaService {
	alID := 100001
	vol1 := 1.0
	return &stubMetaService{
		hits: []metadata.SearchResult{
			{
				AniListID:      &alID,
				MangaDexID:     testSampleMDID,
				TitleCanonical: "Starlight Almanac: Paper Moon",
				TitleRomaji:    "Hoshikage no Kiroku",
				Authors:        []string{"A. Author"},
				Artists:        []string{"B. Artist"},
				MediaType:      domain.MediaTypeManga,
				Status:         domain.PublicationStatusReleasing,
				Sources:        []string{"anilist", "mangadex"},
			},
		},
		resolved: &metadata.ResolvedSeries{
			AniListID:      &alID,
			MangaDexID:     testSampleMDID,
			TitleCanonical: "Starlight Almanac: Paper Moon",
			TitleRomaji:    "Hoshikage no Kiroku",
			Aliases:        []metadata.AliasEntry{{Alias: "Starlight Harbor Tales", Source: "anilist"}},
			MediaType:      domain.MediaTypeManga,
			ReadingMode:    domain.ReadingModeRTL,
			Status:         domain.PublicationStatusReleasing,
			Genres:         []string{"Adventure", "Fantasy"},
			Volumes:        []metadata.CanonicalVolume{{VolumeNumber: 1, VolumeDisplay: "1"}},
			Chapters: []metadata.CanonicalChapter{
				{Kind: domain.ChapterKindMain, NumberNumeric: 1, NumberDisplay: "1", VolumeNumber: &vol1, VolumeDisplay: "1", Title: "The First Bell", Source: domain.MetadataSourceMangaDex},
				{Kind: domain.ChapterKindMain, NumberNumeric: 2, NumberDisplay: "2", VolumeNumber: &vol1, VolumeDisplay: "1", Title: "Lantern Light", Source: domain.MetadataSourceMangaDex},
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

func TestM2MediaManagementImportExistingAndRescanFlow(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, newSampleStubMeta())

	// Settings -> Media Management + live HTMX naming preview + persistent default templates.
	assertGETContains(t, srv, "/settings/media", "Media Management", "Naming Templates")
	assertGETContains(t, srv, "/settings/media/preview?chapter_template={Series+Title}/Ch.{Chapter:000}.cbz", "Starlight Almanac Paper Moon", "/Ch.124.5.cbz")

	binDir := t.TempDir()
	saveMediaRec := postSameOriginForm(t, srv, "/settings/media", url.Values{
		"use_hardlinks":            {testBoolTrue},
		"recycle_bin_path":         {binDir},
		"recycle_bin_cleanup_days": {"14"},
		"chapter_template":         {"{Series Title}/Ch.{Chapter:000}.cbz"},
		"volume_template":          {"{Series Title}/Vol.{Volume:00}.cbz"},
	})
	if saveMediaRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/media = %d, want 303", saveMediaRec.Code)
	}
	assertGETContains(t, srv, "/settings/media", "{Series Title}/Ch.{Chapter:000}.cbz", "{Series Title}/Vol.{Volume:00}.cbz")

	// Create library pointing to a temp dir with an existing unmapped manga folder containing a CBZ.
	mangaRoot := t.TempDir()
	libRoot, err := os.OpenRoot(mangaRoot)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = libRoot.Close() })

	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 100, G: 150, B: 200, A: 255})
	_ = png.Encode(&pngBuf, img)
	if err := media.PackageCBZ(libRoot, "Starlight Almanac/Ch.001.cbz", []media.PageInput{{Extension: testExtPNG, Data: pngBuf.Bytes()}}, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: testSeriesStarlight, Number: "1", Volume: "1"},
	}); err != nil {
		t.Fatalf("PackageCBZ: %v", err)
	}

	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "ExistingManga",
		RootPath:              mangaRoot,
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}

	assertBatchLibraryImportEndpoints(t, srv, lib.ID.String(), qps[0].ID.String())

	impRec := postSameOriginForm(t, srv, "/add/import", url.Values{
		testFieldLibraryID:   {lib.ID.String()},
		"folder_name":        {"Starlight Almanac"},
		"anilist_id":         {"100001"},
		"mangadex_id":        {testSampleMDID},
		"quality_profile_id": {qps[0].ID.String()},
		"monitoring_mode":    {"all"},
	})
	loc := impRec.Header().Get("Location")
	if impRec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/series/") {
		t.Fatalf("POST /add/import = %d (%q), want 303 /series/...", impRec.Code, loc)
	}

	seriesPath := assertFlashCookieAndHTMXRefresh(t, srv, impRec)
	assertHTMXMonitorSwaps(t, srv, libSvc, seriesPath)
	assertTableOptionsFlow(t, srv, seriesPath)
	assertManageFilesManualMapping(t, srv, libSvc, libRoot, seriesPath)

	// Verify Edit Series popover modal updates profiles/monitoring cleanly.
	rps, err := libSvc.ListReleaseProfiles(ctx)
	if err != nil || len(rps) == 0 {
		t.Fatalf("ListReleaseProfiles: %v", err)
	}
	assertGETContains(t, srv, seriesPath, `id="edit-series-dialog"`, qps[0].Name)
	editRec := postSameOriginForm(t, srv, seriesPath+"/edit", url.Values{
		"library_id":         {lib.ID.String()},
		"quality_profile_id": {qps[0].ID.String()},
		"release_profile_id": {rps[0].ID.String()},
		"monitored":          {"true"},
	})
	if editRec.Code != http.StatusSeeOther || editRec.Header().Get("Location") != seriesPath {
		t.Fatalf("POST /edit = %d (%q), want 303 %q", editRec.Code, editRec.Header().Get("Location"), seriesPath)
	}
	assertGETContains(t, srv, seriesPath, rps[0].Name)
}

func assertFlashCookieAndHTMXRefresh(t *testing.T, srv *web.Server, impRec *httptest.ResponseRecorder) string {
	t.Helper()

	ctx := t.Context()
	loc := impRec.Header().Get("Location")
	if strings.Contains(loc, "notice=") {
		t.Fatalf("expected clean redirect URL without ?notice=, got %q", loc)
	}
	flashCookies := impRec.Result().Cookies()
	if len(flashCookies) == 0 {
		t.Fatal("expected one-shot flash cookie on redirect")
	}

	firstReq := httptest.NewRequestWithContext(ctx, http.MethodGet, loc, nil)
	firstReq.AddCookie(flashCookies[0])
	firstRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(firstRec, firstReq)
	if firstRec.Code != http.StatusOK || !strings.Contains(firstRec.Body.String(), "Imported existing folder") || !strings.Contains(firstRec.Body.String(), `hx-trigger="load delay:6s"`) {
		t.Fatalf("first GET after redirect missing flash toast: status=%d", firstRec.Code)
	}

	clearRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(clearRec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/ui/toast/clear", nil))
	if clearRec.Code != http.StatusOK || clearRec.Body.String() != "" {
		t.Fatalf("GET /ui/toast/clear = %d (%q), want 200 empty", clearRec.Code, clearRec.Body.String())
	}

	seriesPath, _, _ := strings.Cut(loc, "?")
	assertGETContains(t, srv, seriesPath, "1 / 2 Owned", "CBZ")

	hxRefReq := httptest.NewRequestWithContext(ctx, http.MethodPost, seriesPath+"/refresh", nil)
	hxRefReq.Header.Set("HX-Request", "true")
	hxRefReq.Header.Set("Sec-Fetch-Site", "same-origin")
	hxRefRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(hxRefRec, hxRefReq)
	if hxRefRec.Code != http.StatusOK || !strings.Contains(hxRefRec.Body.String(), "Refresh &amp; Scan:") || !strings.Contains(hxRefRec.Body.String(), `id="toast-region" hx-swap-oob="innerHTML"`) {
		t.Fatalf("HTMX POST refresh = %d, unexpected body", hxRefRec.Code)
	}

	return seriesPath
}

func assertBatchLibraryImportEndpoints(t *testing.T, srv *web.Server, libID, qpID string) {
	t.Helper()

	assertGETContains(t, srv, "/add/import?picker=1", "Import series you already have", "Root Folders", "Unmapped Folders")
	assertGETContains(t, srv, "/add/import?library_id="+libID, `id="import-scan-loader"`, `hx-get="/add/import/scan?library_id=`+libID+`"`, `hx-trigger="load"`)
	assertGETContains(t, srv, "/add/import/scan?library_id="+libID, "Starlight Almanac", "1 comic archive(s) detected", "ComicInfo: Starlight Almanac", "Import 1 Series")
	assertGETContains(t, srv, "/add/import/search?library_id="+libID+"&folder_name=Starlight+Almanac&index=0&q=Starlight", "import-candidates-0", testSeriesStarlight)

	selRec := postHTMXForm(t, srv, "/add/import/selection", url.Values{
		"row_index":           {"0"},
		"folder_0_name":       {testSeriesStarlight},
		"folder_0_anilist_id": {"100001"},
		"select_mode":         {testValNone},
	})
	if selRec.Code != http.StatusOK || !strings.Contains(selRec.Body.String(), "Import 0 Series") {
		t.Fatalf("POST /add/import/selection none = %d (%q)", selRec.Code, selRec.Body.String())
	}

	defRec := postHTMXForm(t, srv, "/add/import/apply-defaults", url.Values{
		"row_index":    {"0"},
		"apply_field":  {"monitor"},
		"bulk_monitor": {testValMissing},
	})
	if defRec.Code != http.StatusOK || !strings.Contains(defRec.Body.String(), `id="import-monitor-0"`) {
		t.Fatalf("POST /add/import/apply-defaults = %d", defRec.Code)
	}

	matchRec := postHTMXForm(t, srv, "/add/import/select-match", url.Values{
		"index":            {"0"},
		testFieldLibraryID: {libID},
		"folder_name":      {testSeriesStarlight},
		"anilist_id":       {"100001"},
		"title_canonical":  {testSeriesStarlight},
	})
	if matchRec.Code != http.StatusOK || !strings.Contains(matchRec.Body.String(), "Import 1 Series") || !strings.Contains(matchRec.Body.String(), `id="import-check-0"`) {
		t.Fatalf("POST /add/import/select-match = %d", matchRec.Code)
	}

	batchRec := postHTMXForm(t, srv, "/add/import/batch", url.Values{
		testFieldLibraryID:            {libID},
		"selected":                    {"0"},
		"folder_0_name":               {testSeriesStarlight},
		"folder_0_anilist_id":         {"100001"},
		"folder_0_title_hint":         {testSeriesStarlight},
		"folder_0_quality_profile_id": {qpID},
		"folder_0_monitoring_mode":    {testValNone},
	})
	if batchRec.Code != http.StatusOK || !strings.Contains(batchRec.Body.String(), "Queued import of 1 series") || !strings.Contains(batchRec.Body.String(), `id="import-row-0" hx-swap-oob="delete"`) {
		t.Fatalf("POST /add/import/batch = %d (%q)", batchRec.Code, batchRec.Body.String())
	}
}

func assertManageFilesManualMapping(t *testing.T, srv *web.Server, libSvc *library.Service, libRoot *os.Root, seriesPath string) {
	t.Helper()

	ctx := t.Context()
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	_ = png.Encode(&pngBuf, img)
	if err := media.PackageCBZ(libRoot, "Starlight Almanac/UnparseableSpecial.cbz", []media.PageInput{{Extension: testExtPNG, Data: pngBuf.Bytes()}}, media.PackageOptions{}); err != nil {
		t.Fatalf("PackageCBZ unmatched: %v", err)
	}

	rescanRec := postSameOriginForm(t, srv, seriesPath+"/refresh", url.Values{})
	if rescanRec.Code != http.StatusSeeOther {
		t.Fatalf("refresh = %d, want 303", rescanRec.Code)
	}
	assertGETContains(t, srv, seriesPath+"/files-dialog", "UnparseableSpecial.cbz")
	assertGETContains(t, srv, seriesPath, "Manage Files (1)")

	allSeries, _ := libSvc.ListSeries(ctx, library.SeriesListFilter{})
	detail, _ := libSvc.GetSeriesDetail(ctx, allSeries[0].ID)
	var unmatchedMFID string
	for _, mf := range detail.MediaFiles {
		if strings.HasSuffix(mf.RelativePath, "UnparseableSpecial.cbz") {
			unmatchedMFID = mf.ID.String()
		}
	}
	var ch2ID string
	for _, ch := range detail.VolumeGroups[0].Chapters {
		if ch.NumberDisplay == "2" {
			ch2ID = ch.ID.String()
		}
	}

	mapRec := postSameOriginForm(t, srv, seriesPath+"/files/manage", url.Values{
		testFormAction:             {"save"},
		"map_" + unmatchedMFID:     {"ch:" + ch2ID},
		"group_" + unmatchedMFID:   {"SampleGroup"},
		"quality_" + unmatchedMFID: {string(domain.QualityTierOfficialDigitalChapter)},
		"lang_" + unmatchedMFID:    {"en"},
	})
	if mapRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /files/manage save = %d, want 303", mapRec.Code)
	}
	assertGETContains(t, srv, seriesPath, "2 / 2 Owned", "Manage Files (2)")
	assertGETContains(t, srv, seriesPath+"/files-dialog", "100%", "Manual", "SampleGroup")

	// Refresh & Scan must preserve the user's manual mapping (still 2 / 2 Owned and 100% Manual).
	rescanAgain := postSameOriginForm(t, srv, seriesPath+"/refresh", url.Values{})
	if rescanAgain.Code != http.StatusSeeOther {
		t.Fatalf("second refresh = %d, want 303", rescanAgain.Code)
	}
	assertGETContains(t, srv, seriesPath, "2 / 2 Owned")
	assertGETContains(t, srv, seriesPath+"/files-dialog", "100%", "Manual")

	// Alternate Titles hover card renders beside the title in the hero (no redundant tabs).
	assertGETContains(t, srv, seriesPath, "Alternate Titles", "Starlight Harbor Tales", "Use as Title")

	// Per-row Select Language dialog HTMX POST OOB-updates pill and closes only the inner language dialog.
	assertBulkFileHTMX(t, srv, seriesPath, url.Values{
		"field":          {"language"},
		"scope":          {"dlg"},
		"single_file_id": {unmatchedMFID},
		"file_ids":       {unmatchedMFID},
		"language_code":  {"ja"},
	}, `id="dlg-lang-pill-`+unmatchedMFID+`"`, "Japanese", `id="dlg-lang-dialog-`+unmatchedMFID+`"`, `id="chapter-row-`+ch2ID+`" hx-swap-oob="outerHTML"`)

	// Bulk Select Group via checked delete_ids OOB-updates input and resets bulk menu.
	assertBulkFileHTMX(t, srv, seriesPath, url.Values{
		"field":           {"group"},
		"scope":           {"dlg"},
		"delete_ids":      {unmatchedMFID},
		"scanlator_group": {"BulkGroup"},
	}, `id="dlg-group-`+unmatchedMFID+`"`, `value="BulkGroup"`, `id="manage-files-bulk-menu-dlg"`)

	// Manage Files bulk delete safely removes selected file.
	delRec := postSameOriginForm(t, srv, seriesPath+"/files/manage", url.Values{
		testFormAction: {"delete"},
		"delete_ids":   {unmatchedMFID},
	})
	if delRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /files/manage delete = %d, want 303", delRec.Code)
	}
	assertGETContains(t, srv, seriesPath, "1 / 2 Owned", "Manage Files (1)")
}

func assertBulkFileHTMX(t *testing.T, srv *web.Server, seriesPath string, form url.Values, needles ...string) {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, seriesPath+"/files/bulk", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s/files/bulk = %d, want 200", seriesPath, rec.Code)
	}
	body := rec.Body.String()
	for _, needle := range needles {
		if !strings.Contains(body, needle) {
			t.Fatalf("POST %s/files/bulk missing %q in body", seriesPath, needle)
		}
	}
}

func postHTMXMonitor(t *testing.T, srv *web.Server, target string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("HX-Request", "true")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func assertHTMXMonitorSwaps(t *testing.T, srv *web.Server, libSvc *library.Service, seriesPath string) {
	t.Helper()

	ctx := t.Context()
	seriesIDStr := strings.TrimPrefix(seriesPath, "/series/")

	hxMonitorRec := postHTMXMonitor(t, srv, seriesPath+"/monitor", nil)
	if hxMonitorRec.Code != http.StatusOK {
		t.Fatalf("HTMX series monitor = %d, want 200", hxMonitorRec.Code)
	}
	assertHTMLMatches(t, "HTMX series unmonitor", hxMonitorRec.Body.String(),
		[]string{`id="series-monitor-form" data-monitored="false"`},
		[]string{`id="series-chapters"`, "<!doctype html>"},
	)
	if !strings.Contains(hxMonitorRec.Header().Get("Vary"), "HX-Request") {
		t.Fatal("HTMX series monitor missing Vary: HX-Request")
	}

	allSeries, _ := libSvc.ListSeries(ctx, library.SeriesListFilter{})
	detail, _ := libSvc.GetSeriesDetail(ctx, allSeries[0].ID)
	chID := detail.VolumeGroups[0].Chapters[0].ID.String()

	// While Series is unmonitored, chapter monitor toggle is rejected cleanly.
	chForm := url.Values{"series_id": {seriesIDStr}}
	lockedRec := postHTMXMonitor(t, srv, "/chapters/"+chID+"/monitor", chForm)
	if lockedRec.Code != http.StatusBadRequest || !strings.Contains(lockedRec.Body.String(), "cannot toggle monitored state when series is unmonitored") {
		t.Fatalf("HTMX chapter monitor while unmonitored = %d (%q), want 400", lockedRec.Code, lockedRec.Body.String())
	}

	// Re-monitor the Series so chapter monitor toggle succeeds.
	if reMonRec := postHTMXMonitor(t, srv, seriesPath+"/monitor", nil); reMonRec.Code != http.StatusOK {
		t.Fatalf("re-monitor series = %d", reMonRec.Code)
	}

	hxChRec := postHTMXMonitor(t, srv, "/chapters/"+chID+"/monitor", chForm)
	if hxChRec.Code != http.StatusOK || !strings.Contains(hxChRec.Body.String(), `id="chapter-row-`+chID+`"`) || !strings.Contains(hxChRec.Body.String(), `id="nav-badge-wanted" hx-swap-oob="outerHTML"`) {
		t.Fatalf("HTMX chapter monitor = %d, unexpected body: %s", hxChRec.Code, hxChRec.Body.String())
	}

	// HTMX bulk monitoring preset swaps #series-tab-panel + OOB toast & badge.
	bulkForm := url.Values{"preset": {testValNone}, testFormTab: {testTableKeyChapters}}
	hxBulkRec := postHTMXMonitor(t, srv, seriesPath+"/monitoring", bulkForm)
	if hxBulkRec.Code != http.StatusOK || !strings.Contains(hxBulkRec.Body.String(), "Monitoring updated (0 chapter(s) monitored).") {
		t.Fatalf("HTMX bulk monitor = %d, unexpected body", hxBulkRec.Code)
	}
}

const (
	testTableKeyChapters = "chapters"
	testColChapter       = "chapter"
	testColPages         = "pages"
	testColStatus        = "status"
	testFormReturnTo     = "return_to"
	testFormAction       = "action"
	testFormName         = "name"
	testFormTab          = "tab"
	testFieldLibraryID   = "library_id"
	testValNone          = "none"
	testValMissing       = "missing"
	testBoolTrue         = "true"
	testFieldQPID        = "quality_profile_id"
)

func assertTableOptionsFlow(t *testing.T, srv *web.Server, seriesPath string) {
	t.Helper()

	assertTableOptionsDefaultAndMove(t, srv, seriesPath)
	cookie := assertTableOptionsSave(t, srv, seriesPath)
	assertTableOptionsCookieAndReset(t, srv, seriesPath, cookie)
}

func assertTableOptionsDefaultAndMove(t *testing.T, srv *web.Server, seriesPath string) {
	t.Helper()
	ctx := t.Context()

	defaultRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(defaultRec, httptest.NewRequestWithContext(ctx, http.MethodGet, seriesPath, nil))
	defaultBody := defaultRec.Body.String()
	if !strings.Contains(defaultBody, `popovertarget="table-options-chapters"`) || !strings.Contains(defaultBody, `id="table-options-chapters"`) {
		t.Fatal("series detail missing Table Options trigger or dialog")
	}
	if strings.Contains(defaultBody, "sort=pages") || strings.Contains(defaultBody, "sort=score") {
		t.Fatal("Pages and Score columns should be hidden by default")
	}
	if !strings.Contains(defaultBody, `value="score"`) {
		t.Fatal("Table Options dialog missing selectable Score column")
	}

	moveForm := url.Values{
		"table_key":      {testTableKeyChapters},
		"dialog_id":      {"table-options-chapters"},
		testFormReturnTo: {seriesPath},
		"col_order":      {testColChapter, "source", "released", testColPages, "size", "language", "group", testColStatus},
		"visible_cols":   {testColChapter, testColPages, testColStatus},
		"move":           {"up:source"},
	}
	moveReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/preferences/table", strings.NewReader(moveForm.Encode()))
	moveReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	moveReq.Header.Set("HX-Request", "true")
	moveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	moveRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(moveRec, moveReq)
	moveBody := moveRec.Body.String()
	if moveRec.Code != http.StatusOK || !strings.Contains(moveBody, `id="table-options-list-chapters"`) {
		t.Fatalf("HTMX table move = %d, unexpected body", moveRec.Code)
	}
	if strings.Index(moveBody, `value="source"`) > strings.Index(moveBody, `value="chapter"`) {
		t.Fatal("expected source to move before chapter in swapped list")
	}
	if len(moveRec.Result().Cookies()) != 0 {
		t.Fatal("HTMX move inside dialog must not persist cookie before Save")
	}
}

func assertTableOptionsSave(t *testing.T, srv *web.Server, seriesPath string) *http.Cookie {
	t.Helper()

	saveRec := postSameOriginForm(t, srv, "/preferences/table", url.Values{
		"table_key":      {testTableKeyChapters},
		"dialog_id":      {"table-options-chapters"},
		testFormReturnTo: {seriesPath},
		testFormAction:   {"save"},
		"col_order":      {testColStatus, testColPages, "score", testColChapter, "source", "released", "size", "language", "group"},
		"visible_cols":   {testColStatus, testColPages, "score", testColChapter},
	})
	if saveRec.Code != http.StatusSeeOther || saveRec.Header().Get("Location") != seriesPath {
		t.Fatalf("POST /preferences/table save = %d (%q), want 303 %q", saveRec.Code, saveRec.Header().Get("Location"), seriesPath)
	}
	cookies := saveRec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "chaptercity_table_chapters" {
		t.Fatalf("expected chaptercity_table_chapters cookie, got %+v", cookies)
	}

	return cookies[0]
}

func assertTableOptionsCookieAndReset(t *testing.T, srv *web.Server, seriesPath string, cookie *http.Cookie) {
	t.Helper()
	ctx := t.Context()

	customReq := httptest.NewRequestWithContext(ctx, http.MethodGet, seriesPath, nil)
	customReq.AddCookie(cookie)
	customRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(customRec, customReq)
	customBody := customRec.Body.String()
	for _, want := range []string{"sort=pages", "sort=score", `aria-sort="ascending"`, `hx-swap="innerHTML"`, `class="icon-action`, `/static/icons.svg#user`, `class="score-hover-card surface"`} {
		if !strings.Contains(customBody, want) {
			t.Fatalf("custom series detail missing %q", want)
		}
	}
	if strings.Contains(customBody, "sort=source") {
		t.Fatal("custom table cookie did not hide Source header")
	}
	if strings.Index(customBody, "sort=status") > strings.Index(customBody, "sort=chapter") {
		t.Fatal("custom table cookie did not reorder Status before Chapter")
	}

	resetRec := postSameOriginForm(t, srv, "/preferences/table", url.Values{
		"table_key":      {testTableKeyChapters},
		testFormReturnTo: {seriesPath},
		testFormAction:   {"reset"},
	})
	if resetRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /preferences/table reset = %d, want 303", resetRec.Code)
	}
	resetCookies := resetRec.Result().Cookies()
	if len(resetCookies) == 0 || !strings.Contains(resetCookies[0].Value, "pages:0") || !strings.Contains(resetCookies[0].Value, "source:1") {
		t.Fatalf("reset cookie unexpected: %+v", resetCookies)
	}
}

func TestM3TasksIndexersYAMLAndInteractiveSearch(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, newSampleStubMeta())

	// System -> Tasks renders seeded scheduled tasks and allows HTMX Run Now.
	assertGETContains(t, srv, "/system/tasks", "Scheduled Tasks", "RssSync", "SyncDefinitions")
	runForm := url.Values{"task": {"CheckHealth"}}
	runReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/system/tasks/run", strings.NewReader(runForm.Encode()))
	runReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	runReq.Header.Set("HX-Request", "true")
	runReq.Header.Set("Sec-Fetch-Site", "same-origin")
	runRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(runRec, runReq)
	if runRec.Code != http.StatusOK || !strings.Contains(runRec.Body.String(), "Task CheckHealth queued.") {
		t.Fatalf("POST /system/tasks/run = %d, unexpected body", runRec.Code)
	}

	// Mock direct scanlator site for live YAML Test Scraper & Interactive Search.
	scanSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<div class="listupd"><div class="bs"><div class="bsx"><a href="/s/starlight" title="Starlight Almanac"></a></div></div></div>`))
		case "/s/starlight":
			_, _ = w.Write([]byte(`<ul id="chapterlist"><li data-num="1"><a href="/c/1"><span class="chapternum">Chapter 1</span></a></li></ul>`))
		case "/c/1":
			_, _ = w.Write([]byte(`<div id="readerarea"><img data-src="/p1.webp"/><img data-src="/p2.webp"/></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(scanSrv.Close)

	// Settings -> Indexers: starts with default FlareSolverr URL, no embedded examples, File Browser, sticky No Changes button, and dirty check.
	assertSettingsDirtyChecksAndFSBrowser(t, srv)
	customYAML := "schema_version: 1\nid: test-direct\nname: Test Direct\nbase_url: " + scanSrv.URL + "\npreset: mangastream\nrate_limit_ms: 1\n"
	saveDefRec := postSameOriginForm(t, srv, "/settings/indexers/definitions", url.Values{"yaml_body": {customYAML}})
	if saveDefRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/indexers/definitions = %d, want 303", saveDefRec.Code)
	}
	assertGETContains(t, srv, "/settings/indexers", `target="_blank" rel="noopener noreferrer"`, scanSrv.URL)

	testDefForm := url.Values{"sample_query": {"Starlight"}}
	testDefReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/settings/indexers/definitions/test-direct/test", strings.NewReader(testDefForm.Encode()))
	testDefReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	testDefReq.Header.Set("HX-Request", "true")
	testDefReq.Header.Set("Sec-Fetch-Site", "same-origin")
	testDefRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(testDefRec, testDefReq)
	if testDefRec.Code != http.StatusOK || !strings.Contains(testDefRec.Body.String(), "2 page(s) extracted") {
		t.Fatalf("POST /definitions/test-direct/test = %d, body=%s", testDefRec.Code, testDefRec.Body.String())
	}
	assertGETContains(t, srv, "/settings/indexers/definitions/test-direct/test/reset", "Run Live Test", "Enter a search query")

	addIdxRec := postSameOriginForm(t, srv, "/settings/indexers", url.Values{
		testFormName:                {"Test Direct"},
		testFieldKind:               {"direct_yaml"},
		"definition_id":             {"test-direct"},
		testFieldEnabled:            {testBoolTrue},
		"enable_interactive_search": {testBoolTrue},
		"enable_auto_search":        {testBoolTrue},
		"priority":                  {"15"},
	})
	if addIdxRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/indexers = %d, want 303", addIdxRec.Code)
	}

	// Add Series and verify Interactive Search, Auto Search, and Grab endpoints.
	assertM3SearchAndGrab(t, srv, libSvc, scanSrv.URL)

	// Verify Remote Definition Manifest URL (always visible), source picker modal, and filtered sync + auto-enable.
	assertManifestSourcePicker(t, srv)

	// Verify multi-provider aggregator Interactive Search: Official ranking badge + instant HTMX provider filter pills.
	assertAggregatorProviderFilter(t, srv, libSvc)
}

func assertSettingsDirtyChecksAndFSBrowser(t *testing.T, srv *web.Server) {
	t.Helper()

	assertGETContains(t, srv, "/settings/indexers", "Configured Indexers", "add-tile-card", `/static/icons.svg#plus`, domain.DefaultFlareSolverrURL, "fs-browser-dialog", "No Changes")
	cleanDirty := postSameOriginForm(t, srv, "/settings/indexers/dirty", url.Values{
		"flaresolverr_url":    {domain.DefaultFlareSolverrURL},
		"browser_cdp_url":     {domain.DefaultBrowserCDPURL},
		"source_manifest_url": {""},
	})
	if cleanDirty.Code != http.StatusOK || !strings.Contains(cleanDirty.Body.String(), "No Changes") {
		t.Fatalf("clean POST /settings/indexers/dirty = %d, body=%s", cleanDirty.Code, cleanDirty.Body.String())
	}
	changedDirty := postSameOriginForm(t, srv, "/settings/indexers/dirty", url.Values{
		"flaresolverr_url":    {domain.DefaultFlareSolverrURL},
		"browser_cdp_url":     {"not-a-valid-url"},
		"source_manifest_url": {"/scanlators/manifest.json"},
	})
	if changedDirty.Code != http.StatusOK || !strings.Contains(changedDirty.Body.String(), "Save Changes") || !strings.Contains(changedDirty.Body.String(), `id="browser-cdp-test-btn" type="button" disabled`) {
		t.Fatalf("dirty POST /settings/indexers/dirty = %d, body=%s", changedDirty.Code, changedDirty.Body.String())
	}
	mediaDirty := postSameOriginForm(t, srv, "/settings/media/dirty", url.Values{
		"chapter_template": {"{Series Title} - Ch.{Chapter:000}"},
		"volume_template":  {"{Series Title} - Vol.{Volume:00}"},
		"use_hardlinks":    {"false"},
		"cbz_image_format": {"jpeg"},
	})
	if mediaDirty.Code != http.StatusOK || !strings.Contains(mediaDirty.Body.String(), "Save Changes") {
		t.Fatalf("dirty POST /settings/media/dirty = %d, body=%s", mediaDirty.Code, mediaDirty.Body.String())
	}
	genDirty := postSameOriginForm(t, srv, "/settings/general/dirty", url.Values{
		"log_level": {"debug"},
	})
	if genDirty.Code != http.StatusOK || !strings.Contains(genDirty.Body.String(), "Save Changes") {
		t.Fatalf("dirty POST /settings/general/dirty = %d, body=%s", genDirty.Code, genDirty.Body.String())
	}
	fsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(fsDir, "manifest.json"), []byte(`{"schema_version":1,"definitions":[]}`), 0o600); err != nil {
		t.Fatalf("write fs browser manifest: %v", err)
	}
	assertGETContains(t, srv, "/settings/fs-browse?target=source-manifest-url&path="+url.QueryEscape(fsDir), "manifest.json", "fs-browser-path")
	assertGETContains(t, srv, "/settings/fs-browse/apply?target=source-manifest-url&path="+url.QueryEscape(filepath.Join(fsDir, "manifest.json")), `hx-swap-oob="outerHTML"`, "manifest.json")
}

func newSampleAggregatorServer(t *testing.T) *httptest.Server {
	t.Helper()
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 12))
	img.Set(0, 0, color.RGBA{R: 120, G: 80, B: 200, A: 255})
	_ = png.Encode(&pngBuf, img)
	samplePNG := pngBuf.Bytes()

	aggSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			_, _ = w.Write([]byte(`<div class="card"><a class="link" href="/s/starlight">Starlight Almanac</a></div>`))
		case "/s/starlight":
			_, _ = w.Write([]byte(`
				<div class="row"><a class="ch" href="/c/1-fan">Ch.1</a><a class="grp">AlphaGroup</a></div>
				<div class="row"><a class="ch" href="/c/1-off">Ch.1</a><a class="grp is-official">OfficialPub</a></div>
			`))
		case "/c/1-fan", "/c/1-off":
			_, _ = w.Write([]byte(`<div id="pages"><img src="/img/1.png"/><img src="/img/2.png"/></div>`))
		case "/img/1.png", "/img/2.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(samplePNG)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(aggSrv.Close)
	return aggSrv
}

func assertAggregatorProviderFilter(t *testing.T, srv *web.Server, libSvc *library.Service) {
	t.Helper()

	aggSrv := newSampleAggregatorServer(t)

	aggYAML := "schema_version: 1\nid: sample-agg\nname: SampleAgg\nbase_url: " + aggSrv.URL + "\npreset: generic_html\nrate_limit_ms: 1\n" +
		"search:\n  request:\n    path: \"/search?q={{query}}\"\n  mode: html\n  list_selector: \"div.card\"\n  title:\n    selector: \"a.link\"\n  url:\n    selector: \"a.link\"\n    attr: href\n    filters:\n      - name: url_resolve\n" +
		"chapters:\n  request:\n    path: \"{{series_url}}\"\n  mode: html\n  list_selector: \"div.row\"\n  number:\n    selector: \"a.ch\"\n    filters:\n      - name: parse_chapter_number\n  url:\n    selector: \"a.ch\"\n    attr: href\n    filters:\n      - name: url_resolve\n  group:\n    selector: \"a.grp\"\n  is_official_selector: \"a.grp.is-official\"\n" +
		"pages:\n  request:\n    path: \"{{chapter_url}}\"\n  mode: html\n  image_selector: \"#pages img\"\n  image_attr: src\n"
	if rec := postSameOriginForm(t, srv, "/settings/indexers/definitions", url.Values{"yaml_body": {aggYAML}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("save sample-agg yaml = %d", rec.Code)
	}
	if rec := postSameOriginForm(t, srv, "/settings/indexers", url.Values{
		testFormName:                {"SampleAgg"},
		"kind":                      {"direct_yaml"},
		"definition_id":             {"sample-agg"},
		"enabled":                   {testBoolTrue},
		"enable_interactive_search": {testBoolTrue},
		"enable_auto_search":        {testBoolTrue},
		"priority":                  {"10"},
	}); rec.Code != http.StatusSeeOther {
		t.Fatalf("create sample-agg indexer = %d", rec.Code)
	}

	list, err := libSvc.ListSeries(t.Context(), library.SeriesListFilter{})
	if err != nil || len(list) == 0 {
		t.Fatalf("ListSeries = %d, err=%v", len(list), err)
	}
	seriesID := list[0].ID.String()

	searchReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/"+seriesID+"/search", nil)
	searchReq.Header.Set("HX-Request", "true")
	searchRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(searchRec, searchReq)
	body := searchRec.Body.String()
	if searchRec.Code != http.StatusOK {
		t.Fatalf("GET /series/%s/search = %d", seriesID, searchRec.Code)
	}
	body = pollInteractiveSearchUntilDone(t, srv, seriesID, body)
	for _, want := range []string{"✓ Official", "OfficialPub", "AlphaGroup", "SampleAgg"} {
		if !strings.Contains(body, want) {
			t.Fatalf("GET /series/%s/search missing %q: %s", seriesID, want, body)
		}
	}

	// Extract cached searchID from the filter pill URL and verify zero-re-scrape provider filtering.
	marker := "/series/" + seriesID + "/search/filter/"
	idx := strings.Index(body, marker)
	if idx < 0 {
		t.Fatalf("expected filter pill URL containing %q", marker)
	}
	rest := body[idx+len(marker):]
	end := strings.IndexAny(rest, `"?&'`)
	searchID := rest[:end]

	offRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(offRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, marker+searchID+"?provider=__official__", nil))
	offBody := offRec.Body.String()
	if offRec.Code != http.StatusOK || !strings.Contains(offBody, "OfficialPub") || strings.Contains(offBody, "Starlight Almanac Ch.1 [AlphaGroup]") {
		t.Fatalf("official filter failed: code=%d body=%s", offRec.Code, offBody)
	}

	assertInteractiveSearchSorting(t, srv, seriesID, searchID, body)
	assertInteractiveCompareAndPreview(t, srv, seriesID, searchID, aggSrv.URL)
}

func assertInteractiveSearchSorting(t *testing.T, srv *web.Server, seriesID, searchID, initialBody string) {
	t.Helper()

	// All 8 data columns render sortable headers; Cmp and Actions stay plain non-sortable headers.
	for _, want := range []string{
		"sort=source", "sort=title", "sort=coverage", "sort=quality",
		"sort=language", "sort=age", "sort=size", "sort=score",
		`aria-sort="descending"`,
		`<th class="w-9 px-2.5 py-2 text-center whitespace-nowrap" title="Select up to 3 direct releases to compare">Cmp</th>`,
		`<th class="w-36 px-3 py-2 text-right whitespace-nowrap">Actions</th>`,
	} {
		if !strings.Contains(initialBody, want) {
			t.Fatalf("interactive search table missing %q", want)
		}
	}

	assertTBodyOrder(t, initialBody, "OfficialPub", "AlphaGroup", "default score desc")

	ascBody := fetchSearchFilterHTML(t, srv, "/series/"+seriesID+"/search/filter/"+searchID+"?sort=score&dir=asc")
	if !strings.Contains(ascBody, `aria-sort="ascending"`) {
		t.Fatalf("expected aria-sort=ascending on score asc response")
	}
	assertTBodyOrder(t, ascBody, "AlphaGroup", "OfficialPub", "score asc")
	if !strings.Contains(ascBody, "dir=asc&amp;provider=__official__&amp;sort=score") {
		t.Fatalf("expected provider pill to preserve sort=score&dir=asc: %s", ascBody)
	}

	combBody := fetchSearchFilterHTML(t, srv, "/series/"+seriesID+"/search/filter/"+searchID+"?provider=__official__&sort=title&dir=asc")
	if !strings.Contains(combBody, "OfficialPub") || strings.Contains(combBody, "Starlight Almanac Ch.1 [AlphaGroup]") {
		t.Fatalf("combined filter+sort failed: %s", combBody)
	}
	if !strings.Contains(combBody, "dir=desc&amp;provider=__official__&amp;sort=title") {
		t.Fatalf("expected active title sort header to preserve provider=__official__ and toggle dir=desc")
	}

	// Regression: expired search session must NEVER claim "No enabled indexers configured" or "Starting interactive search…".
	expBody := fetchSearchFilterHTML(t, srv, "/series/"+seriesID+"/search/filter/expired-id?chapter_id=ch-99&sort=score&dir=asc")
	for _, want := range []string{"Search session expired", "Search Again", "/series/" + seriesID + "/search?chapter_id=ch-99"} {
		if !strings.Contains(expBody, want) {
			t.Fatalf("expired search response missing %q: %s", want, expBody)
		}
	}
	for _, forbid := range []string{"No enabled indexers configured", "Starting interactive search"} {
		if strings.Contains(expBody, forbid) {
			t.Fatalf("expired search response must not contain %q: %s", forbid, expBody)
		}
	}
}

func fetchSearchFilterHTML(t *testing.T, srv *web.Server, targetURL string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, targetURL, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Vary"), "HX-Request") {
		t.Fatalf("GET %s = %d vary=%q", targetURL, rec.Code, rec.Header().Get("Vary"))
	}
	return rec.Body.String()
}

func assertTBodyOrder(t *testing.T, htmlBody, first, second, label string) {
	t.Helper()
	_, tbody, ok := strings.Cut(htmlBody, "<tbody")
	if !ok {
		t.Fatalf("%s: missing <tbody>", label)
	}
	idxFirst := strings.Index(tbody, first)
	idxSecond := strings.Index(tbody, second)
	if idxFirst < 0 || idxSecond < 0 || idxFirst > idxSecond {
		t.Fatalf("%s: expected %q before %q inside <tbody>", label, first, second)
	}
}

func assertInteractiveCompareAndPreview(t *testing.T, srv *web.Server, seriesID, searchID, aggURL string) {
	t.Helper()

	cmpRec := postSameOriginForm(t, srv, "/series/"+seriesID+"/search/compare/"+searchID, url.Values{
		"candidate_guid": {"sample-agg:" + aggURL + "/c/1-off", "sample-agg:" + aggURL + "/c/1-fan"},
	})
	cmpBody := cmpRec.Body.String()
	if cmpRec.Code != http.StatusOK {
		t.Fatalf("POST /search/compare = %d, body=%s", cmpRec.Code, cmpBody)
	}
	for _, want := range []string{"OfficialPub", "AlphaGroup", "PNG", "8×12", "Grab This"} {
		if !strings.Contains(cmpBody, want) {
			t.Fatalf("compare output missing %q: %s", want, cmpBody)
		}
	}

	prevMarker := "/series/" + seriesID + "/search/preview/" + searchID + "/"
	pIdx := strings.Index(cmpBody, prevMarker)
	if pIdx < 0 {
		t.Fatalf("expected proxied preview URL containing %q", prevMarker)
	}
	rest := cmpBody[pIdx:]
	prevPath := rest[:strings.IndexAny(rest, `"'`)]
	prevRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(prevRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, prevPath, nil))
	if prevRec.Code != http.StatusOK || prevRec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("GET %s = %d ct=%q", prevPath, prevRec.Code, prevRec.Header().Get("Content-Type"))
	}
}

func pollInteractiveSearchUntilDone(t *testing.T, srv *web.Server, seriesID, body string) string {
	t.Helper()
	pollMarker := "/series/" + seriesID + "/search/poll/"
	for range 120 {
		idx := strings.Index(body, pollMarker)
		if idx < 0 {
			return body
		}
		rest := body[idx:]
		end := strings.IndexAny(rest, `"'?&`)
		pollPath := rest[:end]
		time.Sleep(100 * time.Millisecond)
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, pollPath, nil)
		req.Header.Set("HX-Request", "true")
		srv.Handler().ServeHTTP(rec, req)
		body = rec.Body.String()
	}
	return body
}

func assertManifestSourcePicker(t *testing.T, srv *web.Server) {
	t.Helper()

	var manifestSrv *httptest.Server
	var alphaYAML, betaYAML []byte
	var alphaSum, betaSum [32]byte
	manifestSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(scanlator.Manifest{
				SchemaVersion: 1,
				Definitions: []scanlator.ManifestEntry{
					{ID: "manifest-alpha", Name: "Manifest Alpha", Language: "en", Preset: "madara", BaseURL: manifestSrv.URL, URL: "sources/manifest-alpha.yaml", SHA256: hex.EncodeToString(alphaSum[:])},
					{ID: "manifest-beta", Name: "Manifest Beta", Language: "en", Preset: "mangastream", BaseURL: manifestSrv.URL, URL: "sources/manifest-beta.yaml", SHA256: hex.EncodeToString(betaSum[:])},
				},
			})
		case "/sources/manifest-alpha.yaml":
			_, _ = w.Write(alphaYAML)
		case "/sources/manifest-beta.yaml":
			_, _ = w.Write(betaYAML)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(manifestSrv.Close)
	alphaYAML = []byte("schema_version: 1\nid: manifest-alpha\nname: Manifest Alpha\nbase_url: " + manifestSrv.URL + "\npreset: madara\n")
	betaYAML = []byte("schema_version: 1\nid: manifest-beta\nname: Manifest Beta\nbase_url: " + manifestSrv.URL + "\npreset: mangastream\n")
	alphaSum = sha256.Sum256(alphaYAML)
	betaSum = sha256.Sum256(betaYAML)

	// Manifest URL field is always visible on /settings/indexers (even without Show Advanced).
	assertGETContains(t, srv, "/settings/indexers", "Source Manifest URL or Local Path")

	saveGlobal := postSameOriginForm(t, srv, "/settings/indexers/global", url.Values{
		"flaresolverr_url":    {domain.DefaultFlareSolverrURL},
		"source_manifest_url": {manifestSrv.URL + "/manifest.json"},
	})
	if saveGlobal.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/indexers/global = %d, want 303", saveGlobal.Code)
	}
	assertGETContains(t, srv, "/settings/indexers", domain.DefaultFlareSolverrURL, "Choose Sources", "Sync Definitions Now")
	assertGETContains(t, srv, "/settings/indexers/manifest/sources", "Manifest Alpha", "Manifest Beta", "Auto-enable selected as Indexers")

	// Select only manifest-alpha and auto-enable as Indexer.
	saveSel := postSameOriginForm(t, srv, "/settings/indexers/manifest/selection", url.Values{
		"definition_id": {"manifest-alpha"},
		"auto_enable":   {testBoolTrue},
	})
	if saveSel.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/indexers/manifest/selection = %d, want 303", saveSel.Code)
	}
	assertGETContains(t, srv, "/settings/indexers", "Manifest Alpha", "yaml:manifest-alpha", "1 selected", `/static/icons.svg#list-check`, "Configured Indexers (0)", `id="configured-indexers-section"`, `id="yaml-definitions-section"`, "Add Indexer", "New Custom YAML")
	assertIndexersExcludesYAMLPicker(t, srv)
	assertHTMXConfiguredIndexerToggleAndDelete(t, srv)
	assertHTMXDefinitionToggle(t, srv, "manifest-alpha", "Manifest Alpha")
}

func assertHTMXConfiguredIndexerToggleAndDelete(t *testing.T, srv *web.Server) {
	t.Helper()

	addRec := postSameOriginForm(t, srv, "/settings/indexers", url.Values{
		"name":                      {"Sample MangaDex"},
		testFieldKind:               {"direct_mangadex"},
		"priority":                  {"20"},
		"rate_limit_rpm":            {"30"},
		testFieldEnabled:            {testBoolTrue},
		"enable_rss":                {testBoolTrue},
		"enable_interactive_search": {testBoolTrue},
		"enable_auto_search":        {testBoolTrue},
	})
	if addRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/indexers (direct_mangadex) = %d, want 303", addRec.Code)
	}

	pageRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pageRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/settings/indexers", nil))
	idxID := extractFirstActionID(t, pageRec.Body.String(), "/settings/indexers/", "/toggle")

	for _, want := range []struct {
		icon  string
		toast string
	}{
		{icon: "icon-action--power-off", toast: "Disabled Sample MangaDex."},
		{icon: "icon-action--power-on", toast: "Enabled Sample MangaDex."},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/settings/indexers/"+idxID+"/toggle", nil)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `id="configured-indexers-section"`) || !strings.Contains(body, want.icon) || !strings.Contains(body, want.toast) {
			t.Fatalf("HTMX indexer toggle = %d, missing %+v", rec.Code, want)
		}
	}

	delReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/settings/indexers/"+idxID+"/delete", nil)
	delReq.Header.Set("HX-Request", "true")
	delReq.Header.Set("Sec-Fetch-Site", "same-origin")
	delRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(delRec, delReq)
	delBody := delRec.Body.String()
	if delRec.Code != http.StatusOK || !strings.Contains(delBody, "Configured Indexers (0)") || !strings.Contains(delBody, "Indexer removed.") {
		t.Fatalf("HTMX indexer delete = %d, body missing empty section or toast", delRec.Code)
	}
}

func extractFirstActionID(t *testing.T, body, prefix, suffix string) string {
	t.Helper()

	start := strings.Index(body, prefix)
	for start >= 0 {
		rest := body[start+len(prefix):]
		if end := strings.Index(rest, suffix); end > 0 && end < 64 {
			candidate := rest[:end]
			if !strings.Contains(candidate, "/") && !strings.Contains(candidate, `"`) {
				return candidate
			}
		}
		next := strings.Index(rest, prefix)
		if next < 0 {
			break
		}
		start += len(prefix) + next
	}
	t.Fatalf("could not locate action ID between %q and %q", prefix, suffix)
	return ""
}

func assertIndexersExcludesYAMLPicker(t *testing.T, srv *web.Server) {
	t.Helper()

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/settings/indexers", nil))
	body := rec.Body.String()
	for _, forbidden := range []string{"add-idx-direct_yaml", "or any loaded YAML scanlator source", "Add YAML Scanlator"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("GET /settings/indexers should not contain %q", forbidden)
		}
	}
}

func assertHTMXDefinitionToggle(t *testing.T, srv *web.Server, defID, defName string) {
	t.Helper()

	for _, want := range []struct {
		badge string
		icon  string
		toast string
	}{
		{badge: "Disabled", icon: "icon-action--power-off", toast: "Disabled " + defName + "."},
		{badge: "Enabled", icon: "icon-action--power-on", toast: "Enabled " + defName + "."},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/settings/indexers/definitions/"+defID+"/toggle", nil)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `id="yaml-def-card-`+defID+`"`) || !strings.Contains(body, want.badge) || !strings.Contains(body, want.icon) || !strings.Contains(body, want.toast) {
			t.Fatalf("HTMX YAML toggle = %d, missing %+v", rec.Code, want)
		}
	}

	assertHTMXDefinitionsReload(t, srv)

	// Re-running Sync Definitions Now with unchanged manifest renders up-to-date toast after redirect.
	syncAgain := postSameOriginForm(t, srv, "/settings/indexers/sync", url.Values{})
	if syncAgain.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/indexers/sync = %d, want 303", syncAgain.Code)
	}
	getAfterSync := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/settings/indexers", nil)
	for _, ck := range syncAgain.Result().Cookies() {
		getAfterSync.AddCookie(ck)
	}
	afterRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(afterRec, getAfterSync)
	if afterRec.Code != http.StatusOK || !strings.Contains(afterRec.Body.String(), "All 1 definition(s) already up to date.") {
		t.Fatalf("expected up-to-date toast on /settings/indexers, code=%d", afterRec.Code)
	}
}

func assertHTMXDefinitionsReload(t *testing.T, srv *web.Server) {
	t.Helper()

	reloadReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/settings/indexers/reload", nil)
	reloadReq.Header.Set("HX-Request", "true")
	reloadReq.Header.Set("Sec-Fetch-Site", "same-origin")
	reloadRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(reloadRec, reloadReq)
	reloadBody := reloadRec.Body.String()
	if reloadRec.Code != http.StatusOK || !strings.Contains(reloadBody, `id="yaml-definitions-section"`) || !strings.Contains(reloadBody, `/static/icons.svg#refresh`) || !strings.Contains(reloadBody, "Reloaded YAML scanlator definitions from disk.") {
		t.Fatalf("HTMX YAML reload = %d, missing definitions section or toast", reloadRec.Code)
	}
}

func assertM3SearchAndGrab(t *testing.T, srv *web.Server, libSvc *library.Service, scanBaseURL string) {
	t.Helper()
	ctx := t.Context()

	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, _ := libSvc.CreateLibrary(ctx, library.CreateInput{Name: "M3Lib", RootPath: t.TempDir(), DefaultQualityProfile: qps[0].ID})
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

	seriesPath := "/series/" + ser.ID.String()
	assertGETContains(t, srv, seriesPath+"/search", "Starlight Almanac", "Test Direct", "Grab", `/static/icons.svg#download`, `/static/icons.svg#eye`)

	autoReq := httptest.NewRequestWithContext(ctx, http.MethodPost, seriesPath+"/search/auto", nil)
	autoReq.Header.Set("HX-Request", "true")
	autoReq.Header.Set("Sec-Fetch-Site", "same-origin")
	autoRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(autoRec, autoReq)
	if autoRec.Code != http.StatusOK || !strings.Contains(autoRec.Body.String(), "Queued automatic series search.") || !strings.Contains(autoRec.Body.String(), `hx-trigger="every 2s"`) {
		t.Fatalf("POST /search/auto = %d, body=%s", autoRec.Code, autoRec.Body.String())
	}

	grabForm := url.Values{
		"release_title": {"Starlight Almanac Ch.1 [Test Direct]"},
		"indexer_name":  {"Test Direct"},
		"protocol":      {"direct"},
		"download_url":  {scanBaseURL + "/c/1"},
	}
	grabReq := httptest.NewRequestWithContext(ctx, http.MethodPost, seriesPath+"/grab", strings.NewReader(grabForm.Encode()))
	grabReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	grabReq.Header.Set("HX-Request", "true")
	grabReq.Header.Set("Sec-Fetch-Site", "same-origin")
	grabRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(grabRec, grabReq)
	if grabRec.Code != http.StatusOK || !strings.Contains(grabRec.Body.String(), "Grabbed") || !strings.Contains(grabRec.Body.String(), `id="nav-badge-queue" hx-swap-oob="outerHTML"`) || !strings.Contains(grabRec.Body.String(), `id="series-chapters-poll" hidden hx-swap-oob="outerHTML"`) {
		t.Fatalf("POST /grab = %d, body=%s", grabRec.Code, grabRec.Body.String())
	}

	// Series Detail live chapters poll renders active download state and OOB queue badge.
	assertGETContains(t, srv, seriesPath+"/chapters-poll", `hx-trigger="every 2s"`, `id="nav-badge-queue" hx-swap-oob="outerHTML"`)

	// M4: Settings -> Download Clients & Activity triad (Queue, History, Blocklist).
	assertQBittorrentModalAndAPIKeyTest(t, srv)
	assertGETContains(t, srv, "/activity/queue", "Download Queue", "Starlight Almanac Ch.1 [Test Direct]", `id="queue-remove-dialog"`, `id="queue-manual-import-dialog"`)
	assertQueueDialogsSurviveLivePolling(t, srv)
	assertGETContains(t, srv, "/activity/history", "History", "Starlight Almanac Ch.1 [Test Direct]", "grabbed", "Total records:")
	assertHistoryDetailsAndMarkFailed(t, srv)
	assertGETContains(t, srv, "/activity/blocklist",
		"Blocklist",
		"Starlight Almanac Ch.1 [Test Direct]",
		`id="table-options-blocklist"`,
		`id="blocklist-details-dialog"`,
		`id="blocklist-clear-dialog"`,
		"Total records:",
	)
	assertBlocklistDetailsSelectionAndClear(t, srv)
}

func assertQBittorrentModalAndAPIKeyTest(t *testing.T, srv *web.Server) {
	t.Helper()

	assertGETContains(
		t,
		srv,
		"/settings/downloaders",
		"Download Clients",
		"Built-in CBZ Downloader",
		"modal-adv-toggle",
		`hx-post="/settings/downloaders/test"`,
		"Post-Import Category",
		"Initial State",
		"Sequential Order",
		"First and Last First",
		"Content Layout",
	)

	qbitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/app/version" && r.Header.Get("Authorization") == "Bearer qbt_livekey" {
			_, _ = w.Write([]byte("v5.2.0"))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(qbitSrv.Close)

	draftTestRec := postHTMXForm(t, srv, "/settings/downloaders/test", url.Values{
		testFieldKind: {"qbittorrent"},
		testFormName:  {"Homelab qBit"},
		"host":        {qbitSrv.URL},
		"api_key":     {"qbt_livekey"},
	})
	if draftTestRec.Code != http.StatusOK || !strings.Contains(draftTestRec.Body.String(), "Download client test succeeded.") {
		t.Fatalf("POST /settings/downloaders/test = %d, body=%q", draftTestRec.Code, draftTestRec.Body.String())
	}

	bothRec := postHTMXForm(t, srv, "/settings/downloaders/test", url.Values{
		testFieldKind: {"qbittorrent"},
		testFormName:  {"Invalid Both"},
		"host":        {qbitSrv.URL},
		"api_key":     {"qbt_livekey"},
		"username":    {"admin"},
	})
	if bothRec.Code != http.StatusOK || !strings.Contains(bothRec.Body.String(), "cannot use both API Key and Username/Password") {
		t.Fatalf("expected mutual exclusion error, got code=%d body=%q", bothRec.Code, bothRec.Body.String())
	}

	createQBit := postSameOriginForm(t, srv, "/settings/downloaders", url.Values{
		testFieldKind:          {"qbittorrent"},
		testFormName:           {"Homelab qBit"},
		"host":                 {qbitSrv.URL},
		"api_key":              {"qbt_livekey"},
		"category":             {"chaptercity"},
		"post_import_category": {"chaptercity-done"},
		"initial_state":        {"stopped"},
		"sequential_order":     {testBoolTrue},
		"first_and_last_first": {testBoolTrue},
		"content_layout":       {"subfolder"},
		"enabled":              {testBoolTrue},
	})
	if createQBit.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/downloaders create = %d, want 303", createQBit.Code)
	}
	assertGETContains(t, srv, "/settings/downloaders", "Homelab qBit", "chaptercity-done")
}

func assertBlocklistDetailsSelectionAndClear(t *testing.T, srv *web.Server) {
	t.Helper()

	blkRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(blkRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/activity/blocklist", nil))
	if blkRec.Code != http.StatusOK {
		t.Fatalf("GET /activity/blocklist = %d, want 200", blkRec.Code)
	}
	const prefix = `hx-get="/activity/blocklist/`
	_, after, ok := strings.Cut(blkRec.Body.String(), prefix)
	if !ok {
		t.Fatal("GET /activity/blocklist missing details button hx-get")
	}
	blkID, _, ok := strings.Cut(after, `"`)
	if !ok || blkID == "" {
		t.Fatal("GET /activity/blocklist failed to parse blocklist ID")
	}

	assertGETContains(t, srv, "/activity/blocklist/"+blkID, "Details", "Starlight Almanac Ch.1 [Test Direct]", "Marked as failed from Activity History")

	selRec := postHTMXForm(t, srv, "/activity/blocklist/selection", url.Values{"blocklist_ids": {blkID}})
	if selRec.Code != http.StatusOK || !strings.Contains(selRec.Body.String(), "Remove (1)") {
		t.Fatalf("POST /activity/blocklist/selection = %d, unexpected body", selRec.Code)
	}

	clearRec := postHTMXForm(t, srv, "/activity/blocklist/clear", url.Values{})
	if clearRec.Code != http.StatusOK || !strings.Contains(clearRec.Body.String(), "Cleared 1 release(s) from blocklist.") {
		t.Fatalf("POST /activity/blocklist/clear = %d, unexpected body", clearRec.Code)
	}
}

func assertQueueDialogsSurviveLivePolling(t *testing.T, srv *web.Server) {
	t.Helper()

	pollReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/activity/queue", nil)
	pollReq.Header.Set("HX-Request", "true")
	pollRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pollRec, pollReq)
	if pollRec.Code != http.StatusOK {
		t.Fatalf("HTMX GET /activity/queue = %d, want 200", pollRec.Code)
	}
	pollBody := pollRec.Body.String()
	if strings.Contains(pollBody, `popover="auto"`) {
		t.Fatal("HTMX poll swap for #activity-queue-panel must not contain popover dialogs (would wipe open Remove/Manual Import modal)")
	}

	const prefix = `hx-get="/activity/queue/`
	_, after, ok := strings.Cut(pollBody, prefix)
	if !ok {
		t.Fatal("HTMX GET /activity/queue missing lazy remove-dialog trigger")
	}
	queueID, _, ok := strings.Cut(after, `/`)
	if !ok || queueID == "" {
		t.Fatal("HTMX GET /activity/queue failed to parse queue item ID")
	}

	assertGETContains(t, srv, "/activity/queue/"+queueID+"/remove-dialog",
		"Remove From Queue",
		"Starlight Almanac Ch.1 [Test Direct]",
		`/activity/queue/`+queueID+`/cancel`,
	)
	assertGETContains(t, srv, "/activity/queue/"+queueID+"/manual-import-dialog",
		"Manual Import",
		"Starlight Almanac Ch.1 [Test Direct]",
		`/activity/queue/`+queueID+`/manual-import`,
	)
}

func assertHistoryDetailsAndMarkFailed(t *testing.T, srv *web.Server) {
	t.Helper()

	histRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(histRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/activity/history", nil))
	if histRec.Code != http.StatusOK {
		t.Fatalf("GET /activity/history = %d, want 200", histRec.Code)
	}
	const prefix = `hx-get="/activity/history/`
	body := histRec.Body.String()
	_, after, ok := strings.Cut(body, prefix)
	if !ok {
		t.Fatal("GET /activity/history missing details button hx-get")
	}
	evID, _, ok := strings.Cut(after, `"`)
	if !ok || evID == "" {
		t.Fatal("GET /activity/history failed to parse history event ID")
	}

	assertGETContains(t, srv, "/activity/history/"+evID, "Grabbed", "Starlight Almanac Ch.1 [Test Direct]", "Mark as Failed")

	failRec := postHTMXForm(t, srv, "/activity/history/"+evID+"/failed", url.Values{})
	if failRec.Code != http.StatusOK || !strings.Contains(failRec.Body.String(), "Marked release as failed and added to Blocklist.") {
		t.Fatalf("POST /activity/history/%s/failed = %d, unexpected body", evID, failRec.Code)
	}
}

func TestM5WantedCalendarConnectionsAndOPDS(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, newSampleStubMeta())

	libRoot := filepath.Join(t.TempDir(), "manga")
	if err := os.MkdirAll(filepath.Join(libRoot, testSeriesStarlight), 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	rootFS, err := os.OpenRoot(libRoot)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = rootFS.Close() })
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 100, G: 150, B: 200, A: 255})
	_ = png.Encode(&pngBuf, img)
	if err := media.PackageCBZ(rootFS, "Starlight Almanac/Ch.001.cbz", []media.PageInput{{Extension: testExtPNG, Data: pngBuf.Bytes()}}, media.PackageOptions{
		ComicInfo: &media.ComicInfo{Series: testSeriesStarlight, Number: "1", Volume: "1"},
	}); err != nil {
		t.Fatalf("PackageCBZ: %v", err)
	}

	qps, err := libSvc.ListQualityProfiles(ctx)
	if err != nil || len(qps) == 0 {
		t.Fatalf("ListQualityProfiles: %v", err)
	}
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manga",
		RootPath:              libRoot,
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, _, err := libSvc.ImportExistingFolder(ctx, library.ImportExistingInput{
		AddSeriesInput: library.AddSeriesInput{
			LibraryID:        lib.ID,
			AniListID:        new(100001),
			MangaDexID:       testSampleMDID,
			QualityProfileID: qps[0].ID,
			MonitoringMode:   domain.MonitoringAll,
		},
		FolderName: testSeriesStarlight,
	})
	if err != nil {
		t.Fatalf("ImportExistingFolder: %v", err)
	}

	assertM5ToolbarWantedAndCalendar(t, srv)
	assertM5ConnectionsFlow(t, srv)

	detail, err := libSvc.GetSeriesDetail(ctx, ser.ID)
	if err != nil || len(detail.MediaFiles) == 0 {
		t.Fatalf("GetSeriesDetail media files = %v", err)
	}
	assertM5OPDSFlow(t, srv, ser.ID.String(), detail.MediaFiles[0].ID.String())
}

func assertM5ToolbarWantedAndCalendar(t *testing.T, srv *web.Server) {
	t.Helper()

	// Series Index toolbar RSS Sync & Update All trigger toast-only HTMX enqueue.
	assertGETContains(t, srv, "/", "Update All", "RSS Sync", "/static/icons.svg#rss")
	rssRec := postHTMXMonitor(t, srv, "/system/tasks/run", url.Values{
		"task":           {"RssSync"},
		testFormReturnTo: {"/"},
		"toast_only":     {testBoolTrue},
	})
	if rssRec.Code != http.StatusOK || !strings.Contains(rssRec.Body.String(), "RSS Sync queued.") {
		t.Fatalf("POST /system/tasks/run rss_sync = %d (%q)", rssRec.Code, rssRec.Body.String())
	}

	// Wanted Missing & Cutoff Unmet + filter toggle + bulk search enqueue.
	assertGETContains(t, srv, "/wanted/missing", "Missing Chapters", testSeriesStarlight)
	assertGETContains(t, srv, "/wanted/missing?filter=all", "Missing Chapters", testSeriesStarlight)
	assertGETContains(t, srv, "/wanted/cutoff", "Cutoff Unmet")
	searchRec := postSameOriginForm(t, srv, "/wanted/search", url.Values{
		testFormTab: {"missing"},
		"action":    {"all"},
	})
	if searchRec.Code != http.StatusSeeOther || !strings.HasPrefix(searchRec.Header().Get("Location"), "/wanted/missing") {
		t.Fatalf("POST /wanted/search = %d (%q)", searchRec.Code, searchRec.Header().Get("Location"))
	}

	// Servarr 5-view Calendar (Month, Week, Forecast, Day, Agenda), iCal feed, Options cookie, and Search for Missing.
	assertServarrCalendarFlows(t, srv)
}

func assertServarrCalendarFlows(t *testing.T, srv *web.Server) {
	t.Helper()

	assertGETContains(t, srv, "/calendar",
		`id="calendar-shell"`,
		`id="calendar-options-dialog"`,
		`id="calendar-ical-dialog"`,
		`name="calendar-toolbar-menu"`,
		"iCal Link",
		"Search for Missing",
		"Month",
		"Week",
		"Forecast",
		"Day",
		"Agenda",
	)
	monthRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(monthRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/calendar", nil))
	if strings.Contains(monthRec.Body.String(), "Downloading") {
		t.Fatal("Calendar page must not display download/grab status entries")
	}

	assertGETContains(t, srv, "/calendar?view=week", `id="calendar-shell"`, "Week")
	assertGETContains(t, srv, "/calendar?view=forecast", `id="calendar-shell"`, "Yesterday", "Today", "Tomorrow")
	assertGETContains(t, srv, "/calendar?view=day", `id="calendar-shell"`, "Day")
	assertGETContains(t, srv, "/calendar?view=agenda", `id="calendar-shell"`, "Agenda")

	icalRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(icalRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/calendar.ics?pastDays=14&futureDays=60&unmonitored=true", nil))
	if icalRec.Code != http.StatusOK || !strings.Contains(icalRec.Header().Get("Content-Type"), "text/calendar") || !strings.Contains(icalRec.Body.String(), "BEGIN:VCALENDAR") {
		t.Fatalf("GET /calendar.ics = %d (%q)", icalRec.Code, icalRec.Header().Get("Content-Type"))
	}
	assertGETContains(t, srv, "/calendar/ical-url?pastDays=14&futureDays=60&unmonitored=true",
		`id="calendar-ical-url-box"`,
		`pastDays=14`,
		`futureDays=60`,
		`unmonitored=true`,
		`webcal://`,
	)

	prefRec := postSameOriginForm(t, srv, "/preferences/calendar", url.Values{
		"collapse_multiple": {"false"},
		"first_day_of_week": {"sunday"},
		testFormReturnTo:    {"/calendar?view=month"},
	})
	if prefRec.Code != http.StatusSeeOther || prefRec.Header().Get("Location") != "/calendar?view=month" {
		t.Fatalf("POST /preferences/calendar = %d (%q)", prefRec.Code, prefRec.Header().Get("Location"))
	}

	searchMissRec := postHTMXForm(t, srv, "/calendar/search-missing", url.Values{"return_to": {"/calendar"}})
	if searchMissRec.Code != http.StatusOK || !strings.Contains(searchMissRec.Body.String(), "hx-swap-oob") {
		t.Fatalf("POST /calendar/search-missing = %d, unexpected body", searchMissRec.Code)
	}
}

func assertM5ConnectionsFlow(t *testing.T, srv *web.Server) {
	t.Helper()
	assertGETContains(t, srv, "/settings/connections", "Connections", "add-tile-card", "Add Connection", `/static/icons.svg#plus`)
	connRec := postSameOriginForm(t, srv, "/settings/connections", url.Values{
		testFormName:     {"Home Komga"},
		testFieldKind:    {"komga"},
		"url":            {"http://komga:25600"},
		testFieldEnabled: {testBoolTrue},
		"on_import":      {testBoolTrue},
		"on_upgrade":     {testBoolTrue},
	})
	if connRec.Code != http.StatusSeeOther || connRec.Header().Get("Location") != "/settings/connections" {
		t.Fatalf("POST /settings/connections = %d (%q)", connRec.Code, connRec.Header().Get("Location"))
	}
	assertGETContains(t, srv, "/settings/connections", "Home Komga", "Komga")
}

func assertM5OPDSFlow(t *testing.T, srv *web.Server, seriesID, fileID string) {
	t.Helper()
	ctx := t.Context()

	assertGETContains(t, srv, "/opds", "Chapter City", "/opds/series", "/opds/libraries")
	assertGETContains(t, srv, "/opds/search.xml", "OpenSearchDescription", "/opds/series?q={searchTerms}")
	assertGETContains(t, srv, "/opds/libraries", "Manga")
	assertGETContains(t, srv, "/opds/series", testSeriesStarlight)
	assertGETContains(t, srv, "/opds/series/"+seriesID, "http://opds-spec.org/acquisition", "application/vnd.comicbook+zip")

	dlRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(dlRec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/opds/download/"+fileID, nil))
	if dlRec.Code != http.StatusOK || dlRec.Header().Get("Content-Type") != "application/vnd.comicbook+zip" || dlRec.Body.Len() == 0 {
		t.Fatalf("GET /opds/download = %d ct=%q len=%d", dlRec.Code, dlRec.Header().Get("Content-Type"), dlRec.Body.Len())
	}
}

func TestM6APIV1OpenAPISystemStatusBackupAndLogs(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, cfg, _, _ := newTestServerWithMeta(t, domain.AuthNone, nil, newSampleStubMeta())

	// System Web UI pages: Status, Backup, Logs, and OpenAPI Docs.
	assertGETContains(t, srv, "/system/status", "Status &amp; Health", "Disk Space", "API Docs")
	assertGETContains(t, srv, "/system/backup", "Backups", "Backup Now")
	assertGETContains(t, srv, "/system/logs", "Logs", "Download Log")
	assertGETContains(t, srv, "/api/v1/docs", "OpenAPI 3.0.3", "/api/v1/openapi.json", "root_folder_id", "delete_files", "release_title")

	// Trigger on-demand VACUUM INTO backup via Web UI.
	bkRec := postSameOriginForm(t, srv, "/system/backup/now", url.Values{})
	if bkRec.Code != http.StatusSeeOther || bkRec.Header().Get("Location") != "/system/backup" {
		t.Fatalf("POST /system/backup/now = %d (%q)", bkRec.Code, bkRec.Header().Get("Location"))
	}
	assertGETContains(t, srv, "/system/backup", "chaptercity_backup_", "Download")

	// Versioned /api/v1 endpoints with strict header-only X-Api-Key auth.
	apiGET := func(path string, wantCode int, needles ...string) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		req.Header.Set("X-Api-Key", cfg.Auth.APIKey)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != wantCode {
			t.Fatalf("GET %s = %d, want %d (body=%s)", path, rec.Code, wantCode, rec.Body.String())
		}
		for _, want := range needles {
			if !strings.Contains(rec.Body.String(), want) {
				t.Fatalf("GET %s missing %q in %s", path, want, rec.Body.String())
			}
		}
	}

	// Browser Download openapi.json link works under UI auth while query-string apikey is still rejected.
	assertGETContains(t, srv, "/api/v1/openapi.json", `"openapi":"3.0.3"`, `"ApiResponseError"`, `"ApiSystemStatusBody"`)
	qRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(qRec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/openapi.json?apikey=leak", nil))
	if qRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/openapi.json?apikey=leak = %d, want 401", qRec.Code)
	}

	apiGET("/api/v1/openapi.json", http.StatusOK, `"openapi":"3.0.3"`, `"ApiKeyAuth"`, `"/api/v1/series"`)
	apiGET("/api/v1/series/not-a-uuid", http.StatusNotFound, `"code":"not_found"`, `"message"`, `"request_id"`)
	apiGET("/api/v1/system/status", http.StatusOK, `"app":"Chapter City"`, `"db_size_bytes"`)
	apiGET("/api/v1/system/health", http.StatusOK, `"issues"`)
	apiGET("/api/v1/system/backups", http.StatusOK, `"chaptercity_backup_`)
	apiGET("/api/v1/root-folders", http.StatusOK, `"root_folders"`)
	apiGET("/api/v1/series", http.StatusOK, `"series"`)
	apiGET("/api/v1/queue", http.StatusOK, `"queue"`)
	apiGET("/api/v1/history", http.StatusOK, `"history"`)
	apiGET("/api/v1/wanted/missing", http.StatusOK, `"items"`)
	apiGET("/api/v1/tasks", http.StatusOK, `"scheduled"`)

	assertGeneralAPIKeyUI(t, srv, cfg)
	apiGET("/api/v1/system/status", http.StatusOK, `"app":"Chapter City"`)
}

func assertGeneralAPIKeyUI(t *testing.T, srv *web.Server, cfg *config.Config) {
	t.Helper()
	ctx := t.Context()

	genRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(genRec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/settings/general", nil))
	if genRec.Code != http.StatusOK || strings.Contains(genRec.Body.String(), cfg.Auth.APIKey) {
		t.Fatalf("GET /settings/general leaked API key or failed: %d", genRec.Code)
	}
	revRec := postSameOriginForm(t, srv, "/settings/general/api-key/reveal", url.Values{})
	if revRec.Code != http.StatusOK || revRec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(revRec.Body.String(), cfg.Auth.APIKey) {
		t.Fatalf("POST /settings/general/api-key/reveal = %d (cc=%q)", revRec.Code, revRec.Header().Get("Cache-Control"))
	}
	hideRec := postSameOriginForm(t, srv, "/settings/general/api-key/reveal", url.Values{"hide": {"true"}})
	if hideRec.Code != http.StatusOK || strings.Contains(hideRec.Body.String(), cfg.Auth.APIKey) {
		t.Fatalf("POST /settings/general/api-key/reveal(hide=true) = %d", hideRec.Code)
	}
	oldKey := cfg.Auth.APIKey
	rotRec := postSameOriginForm(t, srv, "/settings/general/api-key/regenerate", url.Values{})
	if rotRec.Code != http.StatusSeeOther || cfg.Auth.APIKey == oldKey {
		t.Fatalf("POST /settings/general/api-key/regenerate = %d, key unchanged=%t", rotRec.Code, cfg.Auth.APIKey == oldKey)
	}

	assertGeneralAdvancedAndSave(t, srv, cfg)
}

func assertGeneralAdvancedAndSave(t *testing.T, srv *web.Server, cfg *config.Config) {
	t.Helper()
	ctx := t.Context()

	// Show/Hide Advanced cookie toggles advanced fields on Settings -> General.
	advRec := postSameOriginForm(t, srv, "/preferences/advanced", url.Values{
		"show_advanced": {"1"},
		"return_to":     {"/settings/general"},
	})
	if advRec.Code != http.StatusSeeOther || advRec.Header().Get("Location") != "/settings/general" {
		t.Fatalf("POST /preferences/advanced = %d (%q)", advRec.Code, advRec.Header().Get("Location"))
	}
	advReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/settings/general", nil)
	for _, ck := range advRec.Result().Cookies() {
		advReq.AddCookie(ck)
	}
	advGet := httptest.NewRecorder()
	srv.Handler().ServeHTTP(advGet, advReq)
	if advGet.Code != http.StatusOK || !strings.Contains(advGet.Body.String(), "Hide Advanced") || !strings.Contains(advGet.Body.String(), "backup_interval_days") {
		t.Fatalf("GET /settings/general with Show Advanced = %d, missing advanced sections", advGet.Code)
	}

	// Save General settings (Application URL, Log Level, Backups, Content Policy).
	saveRec := postSameOriginForm(t, srv, "/settings/general", url.Values{
		"auth_method":            {"none"},
		"base_url":               {"https://manga.example.test"},
		"log_level":              {"debug"},
		"backup_interval_days":   {"14"},
		"backup_retention_count": {"15"},
		"nsfw_enabled":           {"true"},
	})
	if saveRec.Code != http.StatusSeeOther || cfg.Server.BaseURL != "https://manga.example.test" || cfg.Logging.Level != "debug" {
		t.Fatalf("POST /settings/general = %d (baseURL=%q, logLevel=%q)", saveRec.Code, cfg.Server.BaseURL, cfg.Logging.Level)
	}
}

func TestAddNewServarrModalRememberedDefaultsAndInPlaceOOB(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, newSampleStubMeta())
	qps, _ := libSvc.ListQualityProfiles(ctx)
	rootDir := t.TempDir()
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manga",
		RootPath:              rootDir,
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}

	// Idle /add renders clean search bar + calm prompt (no bulky hero banner).
	assertGETContains(t, srv, "/add", `id="add-search-q"`, `hx-trigger="input changed delay:450ms, search"`, `id="add-series-dialog"`)

	// Live HTMX search returns swappable results fragment with AniList external link + modal trigger.
	searchReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/add?q=Starlight", nil)
	searchReq.Header.Set("HX-Request", "true")
	searchRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(searchRec, searchReq)
	searchBody := searchRec.Body.String()
	for _, want := range []string{
		`id="add-search-results"`,
		`id="add-result-card-0"`,
		`https://anilist.co/manga/100001`,
		`/static/icons.svg#external-link`,
		`popovertarget="add-series-dialog"`,
		`hx-get="/add/modal?hit=`,
	} {
		if searchRec.Code != http.StatusOK || !strings.Contains(searchBody, want) {
			t.Fatalf("HTMX GET /add?q=Starlight = %d, missing %q", searchRec.Code, want)
		}
	}

	_, afterHit, ok := strings.Cut(searchBody, `hx-get="/add/modal?hit=`)
	if !ok {
		t.Fatal("missing hit token in search result card")
	}
	hitToken, _, _ := strings.Cut(afterHit, `"`)

	// Opening the Add New Series modal loads root folder path, Monitoring Options hover card, and Start Search checkbox.
	assertGETContains(
		t,
		srv,
		"/add/modal?hit="+hitToken,
		"[Manga] "+rootDir,
		"Monitoring Options",
		"Start search for missing chapters",
		"Add Starlight Almanac",
	)

	// HTMX POST /add closes modal, swaps card into clickable In Library link (no redirect), and saves defaults cookie.
	const (
		fieldAniListID = "anilist_id"
		fieldQPID      = "quality_profile_id"
	)
	addRec := postHTMXForm(t, srv, "/add", url.Values{
		"hit_token":       {hitToken},
		fieldAniListID:    {"100001"},
		"title_hint":      {"Starlight Almanac"},
		"library_id":      {lib.ID.String()},
		fieldQPID:         {qps[0].ID.String()},
		"monitoring_mode": {"future"},
		"start_search":    {testBoolTrue},
	})
	assertAddNewOOBAndRememberedCookie(t, srv, hitToken, addRec)
}

func assertAddNewOOBAndRememberedCookie(t *testing.T, srv *web.Server, hitToken string, addRec *httptest.ResponseRecorder) {
	t.Helper()

	addBody := addRec.Body.String()
	if addRec.Code != http.StatusOK || addRec.Header().Get("HX-Reswap") != testValNone {
		t.Fatalf("HTMX POST /add = %d (HX-Reswap=%q), want 200 none", addRec.Code, addRec.Header().Get("HX-Reswap"))
	}
	for _, want := range []string{
		`id="add-series-dialog" popover="auto" hx-swap-oob="outerHTML"`,
		`id="add-result-card-0" hx-swap-oob="outerHTML"`,
		`In Library`,
		`href="/series/`,
		`queued search for missing chapters`,
	} {
		if !strings.Contains(addBody, want) {
			t.Fatalf("HTMX POST /add missing %q", want)
		}
	}

	nextModalReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/add/modal?hit="+hitToken, nil)
	var gotDefaultsCookie bool
	for _, ck := range addRec.Result().Cookies() {
		if ck.Name == "chaptercity_add_defaults" {
			gotDefaultsCookie = true
		}
		nextModalReq.AddCookie(ck)
	}
	if !gotDefaultsCookie {
		t.Fatal("expected POST /add to set chaptercity_add_defaults HttpOnly cookie")
	}
	nextModalRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(nextModalRec, nextModalReq)
	nextBody := nextModalRec.Body.String()
	if nextModalRec.Code != http.StatusOK ||
		!strings.Contains(nextBody, `<option value="future" selected>`) ||
		!strings.Contains(nextBody, `name="start_search" value="true" checked`) {
		t.Fatalf("GET /add/modal did not pre-select remembered defaults (code=%d)", nextModalRec.Code)
	}
}

func TestMangaUpdatesBase36SeriesLink(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	meta := newSampleStubMeta()
	muID := int64(47043095526) // base36 == "lm08sti"
	meta.resolved.MangaUpdatesID = &muID
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, meta)
	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "MUCheck",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, err := libSvc.AddSeries(ctx, library.AddSeriesInput{
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		MangaUpdatesID:   &muID,
		MonitoringMode:   domain.MonitoringNone,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/series/"+ser.ID.String(), nil))
	assertHTMLMatches(t, "MangaUpdates base36 link", rec.Body.String(),
		[]string{`href="https://www.mangaupdates.com/series/lm08sti"`},
		[]string{`series.html?id=`},
	)
}

func TestCloseAndEscapeOnlyModalsUseModalWrapper(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, newSampleStubMeta())
	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "ModalLib",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	alID := 100001
	ser, err := libSvc.AddSeries(ctx, library.AddSeriesInput{
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		AniListID:        &alID,
		MonitoringMode:   domain.MonitoringNone,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}

	routes := []struct {
		path string
		want []string
	}{
		{
			path: "/series/" + ser.ID.String(),
			want: []string{
				`id="interactive-search-dialog" popover="auto" class="site-dialog-modal"`,
				`id="compare-candidates-dialog" popover="auto" class="site-dialog-modal"`,
				`id="manage-files-dialog" popover="auto" class="site-dialog-modal"`,
				`id="edit-series-dialog" popover="auto" class="site-dialog-modal"`,
				`id="monitoring-dialog" popover="auto" class="site-dialog-modal"`,
				`id="section-history-dialog" popover="auto" class="site-dialog-modal"`,
				`class="site-dialog-panel `,
			},
		},
		{
			path: "/wanted/missing",
			want: []string{
				`id="interactive-search-dialog" popover="auto" class="site-dialog-modal"`,
				`id="compare-candidates-dialog" popover="auto" class="site-dialog-modal"`,
			},
		},
		{
			path: "/add",
			want: []string{`id="add-series-dialog" popover="auto" class="site-dialog-modal"`},
		},
		{
			path: "/settings/downloaders",
			want: []string{`class="site-dialog-modal type-form-dialog"`, `class="modal-adv-scope site-dialog-panel`},
		},
		{
			path: "/settings/indexers",
			want: []string{`id="new-yaml-dialog" popover="auto" class="site-dialog-modal"`, `id="manifest-sources-dialog" popover="auto" class="site-dialog-modal"`},
		},
		{
			path: "/settings/profiles",
			want: []string{`id="add-quality-profile-dialog" popover="auto" class="site-dialog-modal"`, `id="add-release-profile-dialog" popover="auto" class="site-dialog-modal"`},
		},
		{
			path: "/settings/connections",
			want: []string{`class="site-dialog-modal type-form-dialog"`},
		},
		{
			path: "/settings/media",
			want: []string{`id="add-root-folder-dialog" popover="auto" class="site-dialog-modal"`},
		},
	}

	for _, tc := range routes {
		assertGETContains(t, srv, tc.path, tc.want...)
	}
}

func TestOwnedChapterWithActiveDownloadShowsOnlyDownloadPill(t *testing.T) {
	t.Parallel()

	const directQualityLabel = "CBZ · Direct Web Chapter"
	cols := []view.TableColumnView{
		{Key: "chapter", Label: "Chapter", Visible: true},
		{Key: "status", Label: "Status", Visible: true},
	}

	// Owned chapter with active/failed download must show ONLY the download pill (no quality pill beside it).
	for _, tc := range []struct {
		name  string
		state string
		label string
	}{
		{name: "queued", state: "queued", label: "Queued"},
		{name: "downloading", state: "downloading", label: "Downloading"},
		{name: "failed", state: "failed", label: "Failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			row := view.ChapterRowView{
				ID:             "ch-1",
				NumberNumeric:  1,
				NumberDisplay:  "1",
				Owned:          true,
				StatusLabel:    directQualityLabel,
				ViaVolumeLabel: "Via Vol. 1",
				IsOfficial:     true,
				DownloadState:  tc.state,
				DownloadLabel:  tc.label,
			}
			var buf bytes.Buffer
			if err := pages.ChapterRow("series-1", row, cols).Render(t.Context(), &buf); err != nil {
				t.Fatalf("render ChapterRow: %v", err)
			}
			assertHTMLMatches(t, "owned chapter "+tc.name, buf.String(),
				[]string{tc.label},
				[]string{directQualityLabel, `Via Vol. 1`, `✓ Official`},
			)
		})
	}

	// Owned chapter with no active download keeps its quality pill normally.
	idle := view.ChapterRowView{
		ID:            "ch-1",
		NumberNumeric: 1,
		NumberDisplay: "1",
		Owned:         true,
		StatusLabel:   directQualityLabel,
		IsOfficial:    true,
	}
	var idleBuf bytes.Buffer
	if err := pages.ChapterRow("series-1", idle, cols).Render(t.Context(), &idleBuf); err != nil {
		t.Fatalf("render idle ChapterRow: %v", err)
	}
	assertHTMLMatches(t, "owned chapter idle", idleBuf.String(),
		[]string{directQualityLabel, `✓ Official`},
		nil,
	)
}

func TestHideDecimalChaptersGlobalAndPerSeriesUI(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	meta := newSampleStubMeta()
	meta.resolved.Chapters = []metadata.CanonicalChapter{
		{Kind: domain.ChapterKindMain, NumberNumeric: 1, NumberDisplay: "1", Title: "First", Source: domain.MetadataSourceMangaDex},
		{Kind: domain.ChapterKindMain, NumberNumeric: 1.5, NumberDisplay: "1.5", Title: "Bonus", Source: domain.MetadataSourceMangaDex},
		{Kind: domain.ChapterKindMain, NumberNumeric: 2, NumberDisplay: "2", Title: "Second", Source: domain.MetadataSourceMangaDex},
		{Kind: domain.ChapterKindMain, NumberNumeric: 2.5, NumberDisplay: "2.5", Title: "Split", Source: domain.MetadataSourceMangaDex},
	}
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, meta)
	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "DecUILib",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	alID := 100001
	ser, err := libSvc.AddSeries(ctx, library.AddSeriesInput{
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		AniListID:        &alID,
		MonitoringMode:   domain.MonitoringAll,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}

	// 1. Settings -> Media Management exposes and persists Hide Decimal Chapters (.x).
	assertGETContains(t, srv, "/settings/media", `name="hide_decimal_chapters"`, `Hide Decimal Chapters (.x)`)
	form := url.Values{
		"chapter_template":      {domain.DefaultChapterNamingTemplate},
		"volume_template":       {domain.DefaultVolumeNamingTemplate},
		"use_hardlinks":         {testBoolTrue},
		"hide_decimal_chapters": {testBoolTrue},
		"cbz_image_format":      {string(domain.CBZImageFormatOriginal)},
	}
	postRec := httptest.NewRecorder()
	postReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/settings/media", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/media status = %d, want 303", postRec.Code)
	}

	// 2. Series Detail hides unowned 1.5 & 2.5 and shows 0 / 2 Owned (whole chapters only).
	recHide := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recHide, httptest.NewRequestWithContext(ctx, http.MethodGet, "/series/"+ser.ID.String(), nil))
	assertHTMLMatches(t, "series detail global hide", recHide.Body.String(),
		[]string{`Ch. 1`, `Ch. 2`, `0 / 2 Owned`, `Use Global Default (Hidden)`},
		[]string{`Ch. 1.5`, `Ch. 2.5`},
	)

	// 3. Per-series Edit Series override to "show" displays 1.5 & 2.5 while keeping 0 / 2 Owned.
	editForm := url.Values{
		"library_id":            {lib.ID.String()},
		testFieldQPID:           {qps[0].ID.String()},
		"monitored":             {testBoolTrue},
		"hide_decimal_chapters": {"show"},
	}
	editRec := httptest.NewRecorder()
	editReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/series/"+ser.ID.String()+"/edit", strings.NewReader(editForm.Encode()))
	editReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(editRec, editReq)
	if editRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /series/:id/edit status = %d, want 303", editRec.Code)
	}

	recShow := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recShow, httptest.NewRequestWithContext(ctx, http.MethodGet, "/series/"+ser.ID.String(), nil))
	assertHTMLMatches(t, "series detail per-series show", recShow.Body.String(),
		[]string{`Ch. 1`, `Ch. 1.5`, `Ch. 2`, `Ch. 2.5`, `0 / 2 Owned`, `<option value="show" selected>`},
		nil,
	)
}
