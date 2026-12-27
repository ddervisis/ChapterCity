package web

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	coverProxyTTL            = 15 * time.Minute
	coverProxyMaxEntries     = 256
	coverProxyMaxImageBytes  = 5 << 20  // 5 MiB per cover image
	coverProxyMaxCachedBytes = 32 << 20 // 32 MiB total in-memory byte cap
	coverProxyHTTPTimeout    = 15 * time.Second
	coverProxyUserAgent      = "ChapterCity/1.0"
)

type coverPreviewEntry struct {
	token       string
	url         string
	createdAt   time.Time
	contentType string
	data        []byte
}

// coverPreviewCache maps opaque tokens to exact metadata CoverURLs returned by /add searches,
// fetching and validating images server-side via the SSRF-hardened public HTTP client so browsers
// never hotlink third-party CDNs (fixing MangaDex's cross-site 403 hotlink blocks) with zero open-proxy risk.
type coverPreviewCache struct {
	httpClient *http.Client

	mu               sync.Mutex
	entries          map[string]*coverPreviewEntry
	byURL            map[string]string
	totalCachedBytes int64
}

func newCoverPreviewCache(httpClient *http.Client) *coverPreviewCache {
	if httpClient == nil {
		httpClient = netutil.NewPublicHTTPClient(coverProxyHTTPTimeout)
	}
	return &coverPreviewCache{
		httpClient: httpClient,
		entries:    make(map[string]*coverPreviewEntry),
		byURL:      make(map[string]string),
	}
}

// register stores rawURL under an opaque token and returns the proxied relative path ("/add/cover/<token>").
// Returns "" if rawURL is empty or not a valid http(s) URL.
func (c *coverPreviewCache) register(rawURL string) string {
	if c == nil {
		return ""
	}
	clean := strings.TrimSpace(rawURL)
	if clean == "" || domain.ValidateHTTPURL(clean) != nil {
		return ""
	}

	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()

	c.pruneExpiredLocked(now)
	if tok, exists := c.byURL[clean]; exists {
		if e, ok := c.entries[tok]; ok {
			e.createdAt = now
			return "/add/cover/" + tok
		}
		delete(c.byURL, clean)
	}

	for len(c.entries) >= coverProxyMaxEntries {
		c.evictOldestEntryLocked()
	}

	tok := uuid.NewString()
	c.entries[tok] = &coverPreviewEntry{
		token:     tok,
		url:       clean,
		createdAt: now,
	}
	c.byURL[clean] = tok
	return "/add/cover/" + tok
}

func (c *coverPreviewCache) fetch(ctx context.Context, token string) (contentType string, data []byte, ok bool) {
	if c == nil {
		return "", nil, false
	}
	cleanTok := strings.TrimSpace(token)
	if cleanTok == "" {
		return "", nil, false
	}

	targetURL, ct, cached, found := c.lookup(cleanTok)
	if !found {
		return "", nil, false
	}
	if len(cached) > 0 {
		return ct, cached, true
	}

	ct, fetched, err := c.downloadAndValidate(ctx, targetURL)
	if err != nil {
		return "", nil, false
	}

	c.storeBytes(cleanTok, ct, fetched)
	return ct, fetched, true
}

func (c *coverPreviewCache) lookup(token string) (targetURL, contentType string, data []byte, ok bool) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()

	e, exists := c.entries[token]
	if !exists {
		return "", "", nil, false
	}
	if now.Sub(e.createdAt) > coverProxyTTL {
		c.deleteEntryLocked(e)
		return "", "", nil, false
	}
	e.createdAt = now
	return e.url, e.contentType, e.data, true
}

func (c *coverPreviewCache) downloadAndValidate(ctx context.Context, targetURL string) (string, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("User-Agent", coverProxyUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, domain.ErrNotFound
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, coverProxyMaxImageBytes+1))
	if err != nil {
		return "", nil, err
	}
	if len(body) == 0 || len(body) > coverProxyMaxImageBytes {
		return "", nil, domain.ErrInvalidInput
	}

	info, err := media.InspectImageBytes(body)
	if err != nil {
		return "", nil, err
	}

	return info.ContentType, body, nil
}

func (c *coverPreviewCache) storeBytes(token, contentType string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	e, exists := c.entries[token]
	if !exists {
		return
	}
	if len(e.data) > 0 {
		c.totalCachedBytes -= int64(len(e.data))
	}
	e.contentType = contentType
	e.data = data
	e.createdAt = time.Now()
	c.totalCachedBytes += int64(len(data))

	for c.totalCachedBytes > coverProxyMaxCachedBytes {
		if !c.evictOldestPayloadLocked(token) {
			break
		}
	}
}

func (c *coverPreviewCache) pruneExpiredLocked(now time.Time) {
	for _, e := range c.entries {
		if now.Sub(e.createdAt) > coverProxyTTL {
			c.deleteEntryLocked(e)
		}
	}
}

func (c *coverPreviewCache) evictOldestEntryLocked() {
	var oldest *coverPreviewEntry
	for _, e := range c.entries {
		if oldest == nil || e.createdAt.Before(oldest.createdAt) {
			oldest = e
		}
	}
	if oldest != nil {
		c.deleteEntryLocked(oldest)
	}
}

func (c *coverPreviewCache) evictOldestPayloadLocked(skipToken string) bool {
	var oldest *coverPreviewEntry
	for _, e := range c.entries {
		if e.token == skipToken || len(e.data) == 0 {
			continue
		}
		if oldest == nil || e.createdAt.Before(oldest.createdAt) {
			oldest = e
		}
	}
	if oldest == nil {
		return false
	}
	c.totalCachedBytes -= int64(len(oldest.data))
	oldest.data = nil
	oldest.contentType = ""
	return true
}

func (c *coverPreviewCache) deleteEntryLocked(e *coverPreviewEntry) {
	if len(e.data) > 0 {
		c.totalCachedBytes -= int64(len(e.data))
	}
	delete(c.entries, e.token)
	if tok, ok := c.byURL[e.url]; ok && tok == e.token {
		delete(c.byURL, e.url)
	}
}

func handleAddCoverProxy(proxy *coverPreviewCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		ct, data, ok := proxy.fetch(c.Request().Context(), c.Param("token"))
		if !ok || len(data) == 0 {
			return c.NoContent(http.StatusNotFound)
		}
		c.Response().Header().Set("X-Content-Type-Options", "nosniff")
		c.Response().Header().Set("Cache-Control", "private, max-age=3600")
		return c.Blob(http.StatusOK, ct, data)
	}
}
