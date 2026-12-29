// Package indexer implements unified release search, RSS polling, and direct chapter page
// extraction across Torznab, Newznab, native MangaDex API, and declarative YAML scanlator definitions.
// It never imports internal/ent or internal/web.
package indexer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	// MaxHTTPResponseBytes bounds XML/HTML/JSON payloads fetched from indexers and scanlators.
	MaxHTTPResponseBytes = 10 << 20 // 10 MiB
	defaultUserAgent     = "ChapterCity/1.0 (+https://github.com/ddervisis/ChapterCity)"
)

// ErrCloudflareChallenge indicates a direct scanlator returned a Cloudflare interstitial requiring FlareSolverr.
var ErrCloudflareChallenge = errors.New("cloudflare challenge detected")

// SearchQuery scopes an indexer search to a series, volume, or specific chapter.
type SearchQuery struct {
	SeriesTitle   string
	Aliases       []string
	MangaDexID    string
	VolumeNumber  *float64
	ChapterNumber *float64
	SeasonOffsets map[int]int // Optional season -> absolute chapter offset (e.g. {2: 206} => S2 Ep 1 = Ch. 207)
	Categories    []int
	Limit         int
	OnProgress    func(phase string) // Optional live progress callback for Interactive Search UI.
}

// ReportProgress invokes OnProgress when configured.
func (q SearchQuery) ReportProgress(phase string) {
	if q.OnProgress != nil {
		q.OnProgress(phase)
	}
}

// Release represents a single candidate returned by any Torznab, Newznab, MangaDex, or YAML scanlator source.
type Release struct {
	GUID           string
	Title          string
	IndexerID      string
	IndexerName    string
	Protocol       domain.Protocol
	DownloadURL    string // .torrent / magnet / .nzb / direct chapter URL or chapter ID
	InfoURL        string
	SizeBytes      int64
	Seeders        int
	Peers          int
	LanguageCode   string
	ScanlatorGroup string
	IsOfficial     bool
	ChapterNumber  *float64
	VolumeNumber   *float64
	PublishedAt    *time.Time
	PageCount      int
	ImageHeaders   map[string]string // optional Referer/Origin headers for direct page image downloads
}

// ChapterPage represents one ordered image URL extracted from a direct scanlator chapter.
type ChapterPage struct {
	Index   int
	URL     string
	Headers map[string]string
}

// SeriesMatch represents a series hit returned by direct scanlator title search.
type SeriesMatch struct {
	Title    string
	URL      string
	Slug     string
	CoverURL string
}

// ChapterEntry represents a chapter entry returned by a direct scanlator series page.
type ChapterEntry struct {
	NumberDisplay string
	NumberNumeric *float64
	SeasonNumber  *int
	VolumeNumber  *float64
	Title         string
	URL           string
	Group         string
	IsOfficial    bool
	Language      string
	ReleasedAt    *time.Time
}

// Client is the unified contract implemented by Torznab, Newznab, MangaDex, and YAML scanlators.
type Client interface {
	Test(ctx context.Context) error
	Search(ctx context.Context, q SearchQuery) ([]Release, error)
	RSS(ctx context.Context, categories []int, limit int) ([]Release, error)
}

// PageFetcher is implemented by direct sources (MangaDex, YAML scanlators) that extract ordered chapter page URLs.
type PageFetcher interface {
	FetchChapterPages(ctx context.Context, chapterRef string) ([]ChapterPage, error)
}

// FlareSolverrClient optionally solves Cloudflare JS/Turnstile challenges via an external FlareSolverr instance.
type FlareSolverrClient struct {
	Endpoint            string
	HTTPClient          *http.Client
	AllowPrivateTargets bool // Test-only override; production always enforces netutil.ValidatePublicURL.
}

type flareSolverrReq struct {
	Cmd           string `json:"cmd"`
	URL           string `json:"url"`
	MaxTimeout    int    `json:"maxTimeout"`
	WaitInSeconds int    `json:"waitInSeconds,omitempty"`
}

type flareSolverrResp struct {
	Status   string `json:"status"`
	Message  string `json:"message"`
	Solution struct {
		URL      string `json:"url"`
		Status   int    `json:"status"`
		Response string `json:"response"`
	} `json:"solution"`
}

// FetchHTML fetches targetURL via FlareSolverr (local integration HTTP client).
func (f *FlareSolverrClient) FetchHTML(ctx context.Context, targetURL string) ([]byte, error) {
	return f.FetchHTMLWithWait(ctx, targetURL, 0)
}

func (f *FlareSolverrClient) httpClientForFetch() *http.Client {
	const flareHTTPTimeout = 60 * time.Second
	if f.HTTPClient == nil {
		return netutil.NewLocalIntegrationHTTPClient(flareHTTPTimeout)
	}
	cloned := *f.HTTPClient
	if cloned.Timeout < flareHTTPTimeout {
		cloned.Timeout = flareHTTPTimeout
	}
	return &cloned
}

// FetchHTMLWithWait fetches targetURL via FlareSolverr, optionally waiting waitSeconds after load
// for client-side JavaScript SPAs to populate the DOM.
func (f *FlareSolverrClient) FetchHTMLWithWait(ctx context.Context, targetURL string, waitSeconds int) ([]byte, error) {
	if f == nil || strings.TrimSpace(f.Endpoint) == "" {
		return nil, fmt.Errorf("%w: FlareSolverr URL not configured", ErrCloudflareChallenge)
	}
	if !f.AllowPrivateTargets {
		if err := netutil.ValidatePublicURL(ctx, targetURL); err != nil {
			return nil, err
		}
	}

	client := f.httpClientForFetch()
	payload, err := json.Marshal(flareSolverrReq{
		Cmd:           "request.get",
		URL:           targetURL,
		MaxTimeout:    45000,
		WaitInSeconds: max(0, min(waitSeconds, 15)),
	})
	if err != nil {
		return nil, fmt.Errorf("marshal flaresolverr request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(f.Endpoint), bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("create flaresolverr request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, sanitizeProxyError("flaresolverr", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxHTTPResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read flaresolverr response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("flaresolverr HTTP %d", resp.StatusCode)
	}

	var parsed flareSolverrResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode flaresolverr json: %w", err)
	}
	if !strings.EqualFold(parsed.Status, "ok") {
		return nil, fmt.Errorf("flaresolverr error: %s", parsed.Message)
	}

	return []byte(parsed.Solution.Response), nil
}

// Test verifies FlareSolverr is reachable by posting a lightweight sessions.list command.
func (f *FlareSolverrClient) Test(ctx context.Context) error {
	if f == nil || strings.TrimSpace(f.Endpoint) == "" {
		return fmt.Errorf("%w: FlareSolverr URL not configured", domain.ErrInvalidInput)
	}

	client := netutil.NewLocalIntegrationHTTPClient(15 * time.Second)
	if f.HTTPClient != nil {
		client = f.HTTPClient
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(f.Endpoint), bytes.NewReader([]byte(`{"cmd":"sessions.list"}`)))
	if err != nil {
		return fmt.Errorf("create flaresolverr test request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return sanitizeProxyError("connect to flaresolverr", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("flaresolverr returned HTTP %d", resp.StatusCode)
	}

	return nil
}

// IsCloudflareChallenge detects Cloudflare mitigation responses (403/503 with cf-mitigated header or challenge HTML).
func IsCloudflareChallenge(statusCode int, hdr http.Header, body []byte) bool {
	if strings.EqualFold(strings.TrimSpace(hdr.Get("Cf-Mitigated")), "challenge") {
		return true
	}
	if statusCode != http.StatusForbidden && statusCode != http.StatusServiceUnavailable {
		return false
	}

	lower := strings.ToLower(string(body[:min(len(body), 4096)]))
	return strings.Contains(lower, "just a moment") || strings.Contains(lower, "cf-browser-verification") || strings.Contains(lower, "challenges.cloudflare.com")
}

// sanitizeProxyError wraps transport errors for internal proxy services (FlareSolverr, Headless Browser CDP)
// without leaking internal Docker/LAN URLs, hosts, or IP:port addresses while preserving sentinel unwrapping.
func sanitizeProxyError(label string, err error) error {
	if err == nil {
		return nil
	}
	inner := err
	if uErr, ok := errors.AsType[*url.Error](inner); ok && uErr.Err != nil {
		inner = uErr.Err
	}
	if opErr, ok := errors.AsType[*net.OpError](inner); ok && opErr.Err != nil {
		return fmt.Errorf("%s: %s: %w", label, opErr.Op, opErr.Err)
	}
	return fmt.Errorf("%s: %w", label, inner)
}

// RedactURLError strips sensitive query parameters (apikey, token, password) from *url.Error
// so plaintext credentials never leak into SQLite last_error, logs, or UI toasts.
func RedactURLError(err error) error {
	if err == nil {
		return nil
	}

	if uErr, ok := errors.AsType[*url.Error](err); ok {
		cloned := *uErr
		cloned.URL = redactURLQuerySecrets(cloned.URL)
		return &cloned
	}

	return err
}

func redactURLQuerySecrets(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.RawQuery == "" {
		return raw
	}

	q := u.Query()
	changed := false
	for key := range q {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "key") || strings.Contains(lower, "token") || strings.Contains(lower, "pass") || strings.Contains(lower, "secret") {
			q.Set(key, "REDACTED")
			changed = true
		}
	}
	if !changed {
		return raw
	}

	u.RawQuery = q.Encode()
	return u.String()
}

// FormatDirectReleaseTitle formats a clean release title for MangaDex and YAML direct scanlator chapters.
func FormatDirectReleaseTitle(seriesTitle string, volNum, chNum *float64, chDisplay, chTitle, group, lang string) string {
	var b strings.Builder
	if trimmed := strings.TrimSpace(seriesTitle); trimmed != "" {
		b.WriteString(trimmed)
	}
	if volNum != nil {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString("Vol.")
		b.WriteString(domain.FormatChapterNumber(*volNum))
	}

	disp := strings.TrimSpace(chDisplay)
	if disp == "" && chNum != nil {
		disp = domain.FormatChapterNumber(*chNum)
	}
	if disp != "" {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString("Ch.")
		b.WriteString(disp)
	}

	cleanChTitle := strings.TrimSpace(chTitle)
	if cleanChTitle != "" && !strings.EqualFold(cleanChTitle, "Chapter "+disp) {
		b.WriteString(" - ")
		b.WriteString(cleanChTitle)
	}
	if cleanGroup := strings.TrimSpace(group); cleanGroup != "" {
		b.WriteString(" [")
		b.WriteString(cleanGroup)
		b.WriteByte(']')
	}
	if lang != "" && !strings.EqualFold(lang, "en") {
		b.WriteString(" [")
		b.WriteString(strings.ToUpper(lang))
		b.WriteByte(']')
	}

	return strings.TrimSpace(b.String())
}
