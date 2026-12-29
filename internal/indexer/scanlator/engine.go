package scanlator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/time/rate"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	engineUserAgent   = "ChapterCity/1.0 (+https://github.com/ddervisis/ChapterCity)"
	maxTestChapters   = 5
	maxChapterPages   = 25
	defaultRenderWait = 3 // seconds
)

var (
	chapterKeywordNumRE   = regexp.MustCompile(`(?i)(?:\b(?:ch(?:apter)?\.?|ep(?:isode)?\.?|c\.?)|#)\s*(\d+(?:\.\d+)?)\b`)
	chapterPrefixStripRE  = regexp.MustCompile(`(?i)\b(?:season|s|vol(?:ume)?\.?|v|part|pt\.?)\s*\d+\b`)
	chapterSeasonExtractR = regexp.MustCompile(`(?i)\b(?:season|s)\s*(\d+)\b`)
	chapterNumFallbackRE  = regexp.MustCompile(`(\d+(?:\.\d+)?)`)
	relativeDateRE        = regexp.MustCompile(`(?i)^(\d+)\s*(s|sec|secs|second|seconds|m|min|mins|minute|minutes|h|hr|hrs|hour|hours|d|day|days|w|wk|wks|week|weeks|mo|mos|month|months|y|yr|yrs|year|years)(?:\s+ago)?$`)
)

// TestReport summarizes a live Test Scraper run against a YAML definition (for Settings -> Indexers UI).
type TestReport struct {
	DefinitionID   string
	DefinitionName string
	Query          string
	SeriesHits     []indexer.SeriesMatch
	SampleChapters []indexer.ChapterEntry
	SamplePages    int
	Error          string
}

// BrowserProxies bundles optional admin-configured external browser helpers (FlareSolverr & Headless Browser CDP).
type BrowserProxies struct {
	Flare *indexer.FlareSolverrClient
	CDP   *indexer.CDPClient
}

// Engine executes declarative YAML scanlator definitions through the strict public SSRF-guarded HTTP client
// with polite per-host rate limiting and optional admin-configured FlareSolverr/CDP proxies.
type Engine struct {
	publicHTTP *http.Client
	mu         sync.Mutex
	limiters   map[string]*rate.Limiter
}

// NewEngine creates a generic YAML scanlator execution engine bound to publicHTTP (strict SSRF-guarded).
func NewEngine(publicHTTP *http.Client) *Engine {
	if publicHTTP == nil {
		publicHTTP = netutil.NewPublicHTTPClient(20 * time.Second)
	}

	return &Engine{
		publicHTTP: publicHTTP,
		limiters:   make(map[string]*rate.Limiter),
	}
}

// SearchSeriesWithProxies runs def.Search for queryText using optional FlareSolverr/CDP proxies.
func (e *Engine) SearchSeriesWithProxies(ctx context.Context, def Definition, queryText string, proxies BrowserProxies) ([]indexer.SeriesMatch, error) {
	cleanQ := strings.TrimSpace(queryText)
	normQ := domain.NormalizeTitle(cleanQ)
	if normQ == "" {
		normQ = cleanQ
	}
	vars := map[string]string{
		varBaseURL:         def.BaseURL,
		"query":            url.QueryEscape(cleanQ),
		"query_js":         jsonStringLiteral(cleanQ),
		"query_normalized": url.QueryEscape(normQ),
	}
	targetURL, body, err := e.executeRequest(ctx, def, def.Search.Request, vars, proxies)
	if err != nil {
		return nil, fmt.Errorf("search %s: %w", def.ID, err)
	}

	switch ExtractMode(strings.ToLower(string(def.Search.Mode))) {
	case ModeJSON:
		return extractSearchFromJSON(body, targetURL, def.Search)
	case ModeNextData:
		rawJSON, nErr := extractNextDataJSON(body)
		if nErr != nil {
			return nil, nErr
		}
		return extractSearchFromJSON(rawJSON, targetURL, def.Search)
	case ModeHTML, ModeRegex, "":
		return extractSearchFromHTML(body, targetURL, def.Search)
	default:
		return extractSearchFromHTML(body, targetURL, def.Search)
	}
}

// ListChaptersWithProxies runs def.Chapters for seriesURL (single page for smoke tests) using optional proxies.
func (e *Engine) ListChaptersWithProxies(ctx context.Context, def Definition, seriesURL string, proxies BrowserProxies) ([]indexer.ChapterEntry, error) {
	return e.listChaptersPaginated(ctx, def, seriesURL, nil, nil, 1, proxies)
}

// ListChaptersForTargetWithProxies runs def.Chapters for seriesURL with optional pagination
// (interpolation + binary search + boundary expansion) using optional FlareSolverr/CDP proxies.
func (e *Engine) ListChaptersForTargetWithProxies(
	ctx context.Context,
	def Definition,
	seriesURL string,
	targetChapter *float64,
	proxies BrowserProxies,
) ([]indexer.ChapterEntry, error) {
	return e.ListChaptersForTargetWithOffsets(ctx, def, seriesURL, targetChapter, nil, proxies)
}

// ListChaptersForTargetWithOffsets runs def.Chapters with optional pagination and external season offsets.
func (e *Engine) ListChaptersForTargetWithOffsets(
	ctx context.Context,
	def Definition,
	seriesURL string,
	targetChapter *float64,
	seasonOffsets map[int]int,
	proxies BrowserProxies,
) ([]indexer.ChapterEntry, error) {
	maxPages := 1
	if strings.TrimSpace(def.Chapters.PageParam) != "" && def.Chapters.MaxPages > 1 {
		maxPages = min(def.Chapters.MaxPages, maxChapterPages)
	}
	return e.listChaptersPaginated(ctx, def, seriesURL, targetChapter, seasonOffsets, maxPages, proxies)
}

func appendUniqueChapters(
	dst *[]indexer.ChapterEntry,
	seenURLs map[string]struct{},
	pageEntries []indexer.ChapterEntry,
	targetChapter *float64,
) (added int, hitTarget bool) {
	for _, ch := range pageEntries {
		if _, dup := seenURLs[ch.URL]; dup {
			continue
		}
		seenURLs[ch.URL] = struct{}{}
		*dst = append(*dst, ch)
		added++
		if targetChapter != nil && ch.NumberNumeric != nil && *ch.NumberNumeric == *targetChapter {
			hitTarget = true
		}
	}
	return added, hitTarget
}

func (e *Engine) fetchChapterPageWithBody(
	ctx context.Context,
	def Definition,
	pageSeriesURL string,
	targetChapter *float64,
	proxies BrowserProxies,
) (chapterPageFetch, error) {
	chStr := ""
	if targetChapter != nil {
		chStr = domain.FormatChapterNumber(*targetChapter)
	}
	vars := map[string]string{
		varBaseURL:      def.BaseURL,
		"series_url":    pageSeriesURL,
		"series_url_js": jsonStringLiteral(pageSeriesURL),
		"chapter":       chStr,
		"chapter_js":    jsonStringLiteral(chStr),
	}
	targetURL, body, err := e.executeRequest(ctx, def, def.Chapters.Request, vars, proxies)
	if err != nil {
		return chapterPageFetch{}, fmt.Errorf("chapters %s: %w", def.ID, err)
	}

	var (
		entries  []indexer.ChapterEntry
		htmlBody = body
	)
	switch ExtractMode(strings.ToLower(string(def.Chapters.Mode))) {
	case ModeJSON:
		entries, err = extractChaptersFromJSON(body, targetURL, def)
	case ModeNextData:
		rawJSON, nErr := extractNextDataJSON(body)
		if nErr != nil {
			return chapterPageFetch{}, nErr
		}
		entries, err = extractChaptersFromJSON(rawJSON, targetURL, def)
	case ModeHTML, ModeRegex, "":
		htmlBody, err = unwrapChaptersHTML(body, def.Chapters.HTMLJSONPath)
		if err == nil {
			entries, err = extractChaptersFromHTMLBytes(htmlBody, targetURL, def)
		}
	default:
		htmlBody, err = unwrapChaptersHTML(body, def.Chapters.HTMLJSONPath)
		if err == nil {
			entries, err = extractChaptersFromHTMLBytes(htmlBody, targetURL, def)
		}
	}
	if err != nil {
		return chapterPageFetch{}, err
	}
	return chapterPageFetch{entries: entries, body: htmlBody}, nil
}

// FetchPagesWithProxies runs def.Pages for chapterURL using optional FlareSolverr/CDP proxies.
func (e *Engine) FetchPagesWithProxies(ctx context.Context, def Definition, chapterURL string, proxies BrowserProxies) ([]indexer.ChapterPage, error) {
	cleanURL := strings.TrimSpace(chapterURL)
	vars := map[string]string{
		varBaseURL:       def.BaseURL,
		"chapter_url":    cleanURL,
		"chapter_url_js": jsonStringLiteral(cleanURL),
	}
	reqSpec := def.Pages.Request
	if def.Pages.ScrollAll {
		reqSpec.ScrollAll = true
	}
	targetURL, body, err := e.executeRequest(ctx, def, reqSpec, vars, proxies)
	if err != nil {
		return nil, fmt.Errorf("pages %s: %w", def.ID, err)
	}

	rawURLs, err := extractRawPageURLs(body, def.Pages)
	if err != nil {
		return nil, err
	}

	return buildChapterPages(rawURLs, targetURL, def.Pages, vars), nil
}

func extractRawPageURLs(body []byte, spec PagesSpec) ([]string, error) {
	switch ExtractMode(strings.ToLower(string(spec.Mode))) {
	case ModeJSON:
		return extractPagesFromJSON(body, spec)
	case ModeNextData:
		rawJSON, err := extractNextDataJSON(body)
		if err != nil {
			return nil, err
		}
		return extractPagesFromJSON(rawJSON, spec)
	case ModeRegex:
		return extractPagesFromRegex(body, spec)
	case ModeHTML, "":
		return extractPagesFromHTML(body, spec)
	default:
		return extractPagesFromHTML(body, spec)
	}
}

func buildChapterPages(rawURLs []string, targetURL string, spec PagesSpec, vars map[string]string) []indexer.ChapterPage {
	imgHeaders := renderHeaders(spec.ImageHeaders, vars)
	seen := make(map[string]struct{}, len(rawURLs))
	pages := make([]indexer.ChapterPage, 0, len(rawURLs))

	for _, raw := range rawURLs {
		u := strings.TrimSpace(raw)
		if u == "" {
			continue
		}
		if spec.URLPrefix != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			u = strings.TrimRight(spec.URLPrefix, "/") + "/" + strings.TrimLeft(u, "/")
		}
		u = resolveRelativeURL(targetURL, u)
		if spec.DedupeEnabled() {
			if _, ok := seen[u]; ok {
				continue
			}
			seen[u] = struct{}{}
		}
		pages = append(pages, indexer.ChapterPage{
			Index:   len(pages) + 1,
			URL:     u,
			Headers: maps.Clone(imgHeaders),
		})
	}

	return pages
}

// RunTestWithProgress executes an end-to-end smoke test and invokes onProgress before each phase
// so callers can surface live step-by-step status and incremental hits.
func (e *Engine) RunTestWithProgress(
	ctx context.Context,
	def Definition,
	sampleQuery string,
	proxies BrowserProxies,
	onProgress func(step string, partial TestReport),
) TestReport {
	q := strings.TrimSpace(sampleQuery)
	if q == "" {
		q = "a"
	}

	report := TestReport{
		DefinitionID:   def.ID,
		DefinitionName: def.Name,
		Query:          q,
	}
	notify := func(step string) {
		if onProgress != nil {
			onProgress(step, report)
		}
	}

	notify("Step 1/3 · Searching series catalog…")
	hits, err := e.SearchSeriesWithProxies(ctx, def, q, proxies)
	if err != nil {
		report.Error = err.Error()
		return report
	}
	if len(hits) > 5 {
		hits = prioritizeMatchingHits(hits, q)[:5]
	}
	report.SeriesHits = hits
	if len(hits) == 0 || hits[0].URL == "" {
		return report
	}

	notify("Step 2/3 · Fetching chapters for " + hits[0].Title + "…")
	chapters, chErr := e.ListChaptersWithProxies(ctx, def, hits[0].URL, proxies)
	if chErr != nil {
		report.Error = "search ok, chapters failed: " + chErr.Error()
		return report
	}
	if len(chapters) > maxTestChapters {
		report.SampleChapters = chapters[:maxTestChapters]
	} else {
		report.SampleChapters = chapters
	}
	if len(chapters) == 0 || chapters[0].URL == "" {
		return report
	}

	notify("Step 3/3 · Extracting pages from Ch. " + chapters[0].NumberDisplay + "…")
	pages, pErr := e.FetchPagesWithProxies(ctx, def, chapters[0].URL, proxies)
	if pErr != nil {
		report.Error = "search & chapters ok, pages failed: " + pErr.Error()
		return report
	}
	report.SamplePages = len(pages)

	return report
}

func prioritizeMatchingHits(hits []indexer.SeriesMatch, query string) []indexer.SeriesMatch {
	qLower := strings.ToLower(strings.TrimSpace(query))
	if qLower == "" {
		return hits
	}
	matched := make([]indexer.SeriesMatch, 0, len(hits))
	rest := make([]indexer.SeriesMatch, 0, len(hits))
	for _, h := range hits {
		if strings.Contains(strings.ToLower(h.Title), qLower) {
			matched = append(matched, h)
		} else {
			rest = append(rest, h)
		}
	}
	return append(matched, rest...)
}

// Adapter wraps Engine + a single Definition to satisfy indexer.Client and indexer.PageFetcher.
type Adapter struct {
	IndexerID   string
	IndexerName string
	Def         Definition
	Engine      *Engine
	Flare       *indexer.FlareSolverrClient
	CDP         *indexer.CDPClient
}

func (a *Adapter) proxies() BrowserProxies {
	return BrowserProxies{Flare: a.Flare, CDP: a.CDP}
}

// Test verifies the definition's base URL / search endpoint responds cleanly.
func (a *Adapter) Test(ctx context.Context) error {
	_, err := a.Engine.SearchSeriesWithProxies(ctx, a.Def, "a", a.proxies())
	return err
}

// Search searches the YAML scanlator for q.SeriesTitle (falling back to q.Aliases if needed),
// lists chapters for the best matching series, and returns normalized indexer.Release entries.
// If the active domain fails and additional mirrors are defined, it automatically fails over in order.
func (a *Adapter) Search(ctx context.Context, q indexer.SearchQuery) ([]indexer.Release, error) {
	domains := a.Def.AllDomains()
	var firstErr error
	for i, dom := range domains {
		if i > 0 {
			if ctx.Err() != nil {
				break
			}
			q.ReportProgress("Mirror failed, trying " + hostLabel(dom) + "…")
		}
		attempt := *a
		attempt.Def = a.Def.WithActiveDomain(dom)
		releases, err := attempt.searchOnActiveDomain(ctx, q)
		if err == nil {
			return releases, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr
}

func (a *Adapter) searchOnActiveDomain(ctx context.Context, q indexer.SearchQuery) ([]indexer.Release, error) {
	q.ReportProgress("Searching series catalog…")
	best, err := a.searchWithAliasFallback(ctx, q)
	if err != nil || best.URL == "" {
		return nil, err
	}

	if q.ChapterNumber != nil {
		q.ReportProgress("Matched " + best.Title + ", finding Ch. " + domain.FormatChapterNumber(*q.ChapterNumber) + "…")
	} else {
		q.ReportProgress("Matched " + best.Title + ", fetching chapters…")
	}
	chapters, err := a.Engine.ListChaptersForTargetWithOffsets(ctx, a.Def, best.URL, q.ChapterNumber, q.SeasonOffsets, a.proxies())
	if err != nil {
		return nil, err
	}

	out := make([]indexer.Release, 0, len(chapters))
	for _, ch := range chapters {
		if !chapterMatchesQuery(ch, q) {
			continue
		}
		out = append(out, a.chapterToRelease(best.Title, ch))
	}

	return out, nil
}

func (a *Adapter) searchWithAliasFallback(ctx context.Context, q indexer.SearchQuery) (indexer.SeriesMatch, error) {
	queries := buildSearchQueryCandidates(q.SeriesTitle, q.Aliases, defUsesNormalizedQuery(a.Def.Search.Request))

	var (
		lastErr    error
		anySuccess bool
	)
	for _, queryText := range queries {
		hits, err := a.Engine.SearchSeriesWithProxies(ctx, a.Def, queryText, a.proxies())
		if err != nil {
			lastErr = err
			continue
		}
		anySuccess = true
		if best := pickBestSeriesHit(q.SeriesTitle, q.Aliases, hits); best.URL != "" {
			return best, nil
		}
	}

	if anySuccess {
		return indexer.SeriesMatch{}, nil
	}
	return indexer.SeriesMatch{}, lastErr
}

func defUsesNormalizedQuery(req RequestSpec) bool {
	if strings.Contains(req.Path, tmplQueryNormalized) ||
		strings.Contains(req.JSONBody, tmplQueryNormalized) ||
		strings.Contains(req.BrowserEval, tmplQueryNormalized) {
		return true
	}
	for _, v := range req.FormBody {
		if strings.Contains(v, tmplQueryNormalized) {
			return true
		}
	}
	return false
}

func buildSearchQueryCandidates(title string, aliases []string, alreadyNormalized bool) []string {
	rawTitles := make([]string, 0, 4)
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		rawTitles = append(rawTitles, trimmed)
	}
	for _, alias := range aliases {
		trimmed := strings.TrimSpace(alias)
		if trimmed != "" && !slices.Contains(rawTitles, trimmed) {
			rawTitles = append(rawTitles, trimmed)
		}
		if len(rawTitles) >= 4 {
			break
		}
	}

	out := make([]string, 0, len(rawTitles)*2)
	seen := make(map[string]struct{}, len(rawTitles)*2)
	appendUniqueQuery := func(q string) {
		key := strings.ToLower(q)
		if _, dup := seen[key]; dup || q == "" {
			return
		}
		seen[key] = struct{}{}
		out = append(out, q)
	}
	for _, raw := range rawTitles {
		appendUniqueQuery(raw)
		if !alreadyNormalized {
			if norm := domain.NormalizeTitle(raw); norm != "" && !strings.EqualFold(norm, raw) {
				appendUniqueQuery(norm)
			}
		}
	}
	return out
}

func chapterMatchesQuery(ch indexer.ChapterEntry, q indexer.SearchQuery) bool {
	if q.ChapterNumber != nil && (ch.NumberNumeric == nil || *ch.NumberNumeric != *q.ChapterNumber) {
		return false
	}
	if q.VolumeNumber != nil && (ch.VolumeNumber == nil || *ch.VolumeNumber != *q.VolumeNumber) {
		return false
	}

	return true
}

func (a *Adapter) chapterToRelease(seriesTitle string, ch indexer.ChapterEntry) indexer.Release {
	lang := ch.Language
	if lang == "" {
		lang = a.Def.Language
	}
	lang = domain.NormalizeLanguage(lang)
	group := ch.Group
	if group == "" {
		group = a.Def.Name
	}

	return indexer.Release{
		GUID:           a.Def.ID + ":" + ch.URL,
		Title:          indexer.FormatDirectReleaseTitle(seriesTitle, ch.VolumeNumber, ch.NumberNumeric, ch.NumberDisplay, ch.Title, group, lang),
		IndexerID:      a.IndexerID,
		IndexerName:    a.IndexerName,
		Protocol:       domain.ProtocolDirect,
		DownloadURL:    ch.URL,
		InfoURL:        ch.URL,
		LanguageCode:   lang,
		ScanlatorGroup: group,
		IsOfficial:     ch.IsOfficial,
		ChapterNumber:  ch.NumberNumeric,
		VolumeNumber:   ch.VolumeNumber,
		PublishedAt:    ch.ReleasedAt,
		ImageHeaders:   renderHeaders(a.Def.Pages.ImageHeaders, map[string]string{varBaseURL: a.Def.BaseURL, "chapter_url": ch.URL}),
	}
}

// RSS returns nil for direct scanlators (direct scanlators are polled per linked series).
func (a *Adapter) RSS(_ context.Context, _ []int, _ int) ([]indexer.Release, error) {
	return nil, nil
}

// FetchChapterPages extracts ordered image URLs for a direct chapter URL, failing over across configured mirrors on error.
func (a *Adapter) FetchChapterPages(ctx context.Context, chapterRef string) ([]indexer.ChapterPage, error) {
	domains := a.Def.AllDomains()
	var firstErr error
	for i, dom := range domains {
		if i > 0 && ctx.Err() != nil {
			break
		}
		def := a.Def.WithActiveDomain(dom)
		ref := chapterRef
		if i > 0 {
			ref = rewriteURLDomain(chapterRef, dom)
		}
		pages, err := a.Engine.FetchPagesWithProxies(ctx, def, ref, a.proxies())
		if err == nil {
			return pages, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr
}

func hostLabel(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}

func rewriteURLDomain(rawURL, targetDomain string) string {
	srcU, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || srcU.Host == "" {
		return rawURL
	}
	dstU, err := url.Parse(strings.TrimSpace(targetDomain))
	if err != nil || dstU.Scheme == "" || dstU.Host == "" {
		return rawURL
	}
	srcU.Scheme = dstU.Scheme
	srcU.Host = dstU.Host
	return srcU.String()
}

func (e *Engine) executeRequest(ctx context.Context, def Definition, spec RequestSpec, vars map[string]string, proxies BrowserProxies) (string, []byte, error) {
	if strings.TrimSpace(spec.BrowserEval) != "" {
		if err := e.waitHostRate(ctx, def.BaseURL, def.RateLimitMS); err != nil {
			return "", nil, err
		}
		return executeBrowserEval(ctx, def, spec, vars, proxies.CDP)
	}

	targetURL := buildRequestURL(def.BaseURL, spec.Path, vars)
	if err := e.waitHostRate(ctx, targetURL, def.RateLimitMS); err != nil {
		return "", nil, err
	}

	if shouldRenderJS(def, spec) {
		return executeBrowserRender(ctx, def, spec, targetURL, proxies)
	}

	req, err := buildHTTPRequest(ctx, targetURL, def.Headers, spec, vars)
	if err != nil {
		return "", nil, err
	}

	resp, err := e.publicHTTP.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("http request %q: %w", targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, indexer.MaxHTTPResponseBytes))
	if err != nil {
		return "", nil, fmt.Errorf("read response %q: %w", targetURL, err)
	}

	if indexer.IsCloudflareChallenge(resp.StatusCode, resp.Header, body) {
		return handleFlareFallback(ctx, def, req.Method, targetURL, proxies.Flare)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, def.Name)
	}

	return targetURL, body, nil
}

func shouldRenderJS(def Definition, spec RequestSpec) bool {
	if spec.RenderJS != nil {
		return *spec.RenderJS
	}
	return def.RenderJS
}

func resolveWaitMS(def Definition, spec RequestSpec) int {
	if spec.RenderWaitMS > 0 {
		return spec.RenderWaitMS
	}
	return def.RenderWaitMS
}

func executeBrowserEval(ctx context.Context, def Definition, spec RequestSpec, vars map[string]string, cdp *indexer.CDPClient) (string, []byte, error) {
	if cdp == nil {
		return "", nil, fmt.Errorf("%s requires a Headless Browser URL (configure in Settings -> Indexers)", def.Name)
	}
	evalVars := maps.Clone(vars)
	if evalVars == nil {
		evalVars = make(map[string]string, 2)
	}
	evalVars["base_url_js"] = jsonStringLiteral(def.BaseURL)
	script := applyTemplate(spec.BrowserEval, evalVars)
	out, err := cdp.EvalJSON(ctx, def.BaseURL, script, resolveWaitMS(def, spec))
	if err != nil {
		return "", nil, err
	}
	return def.BaseURL, out, nil
}

func executeBrowserRender(ctx context.Context, def Definition, spec RequestSpec, targetURL string, proxies BrowserProxies) (string, []byte, error) {
	waitMS := resolveWaitMS(def, spec)
	if proxies.CDP != nil {
		rendered, err := proxies.CDP.FetchHTML(ctx, targetURL, waitMS, spec.ScrollAll)
		if err != nil {
			return "", nil, err
		}
		return targetURL, rendered, nil
	}

	if proxies.Flare == nil {
		return "", nil, fmt.Errorf("%s requires a Headless Browser or FlareSolverr URL (configure in Settings -> Indexers)", def.Name)
	}
	waitSec := defaultRenderWait
	if waitMS > 0 {
		waitSec = max((waitMS+999)/1000, 1)
	}
	rendered, err := proxies.Flare.FetchHTMLWithWait(ctx, targetURL, waitSec)
	if err != nil {
		return "", nil, err
	}
	return targetURL, rendered, nil
}

func jsonStringLiteral(s string) string {
	raw, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(raw)
}

func buildHTTPRequest(ctx context.Context, targetURL string, defHeaders map[string]string, spec RequestSpec, vars map[string]string) (*http.Request, error) {
	method := strings.ToUpper(strings.TrimSpace(spec.Method))
	if method == "" {
		method = http.MethodGet
	}

	var reqBody io.Reader
	contentType := ""
	if spec.JSONBody != "" {
		reqBody = strings.NewReader(applyTemplate(spec.JSONBody, vars))
		contentType = "application/json"
	} else if len(spec.FormBody) > 0 {
		form := url.Values{}
		for k, v := range spec.FormBody {
			form.Set(k, applyTemplate(v, vars))
		}
		reqBody = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	}

	req, err := http.NewRequestWithContext(ctx, method, targetURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("build request %q: %w", targetURL, err)
	}
	req.Header.Set("User-Agent", engineUserAgent)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range renderHeaders(defHeaders, vars) {
		req.Header.Set(k, v)
	}
	for k, v := range renderHeaders(spec.Headers, vars) {
		req.Header.Set(k, v)
	}

	return req, nil
}

func handleFlareFallback(ctx context.Context, def Definition, method, targetURL string, flare *indexer.FlareSolverrClient) (string, []byte, error) {
	if def.UseFlareSolver && flare != nil && method == http.MethodGet {
		solved, err := flare.FetchHTML(ctx, targetURL)
		if err != nil {
			return "", nil, err
		}
		return targetURL, solved, nil
	}

	return "", nil, fmt.Errorf("%w on %s", indexer.ErrCloudflareChallenge, def.Name)
}

func (e *Engine) waitHostRate(ctx context.Context, rawURL string, delayMS int) error {
	if delayMS <= 0 {
		delayMS = 500
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("parse rate-limit host %q: %w", rawURL, err)
	}
	host := strings.ToLower(u.Host)

	e.mu.Lock()
	lim, ok := e.limiters[host]
	if !ok {
		lim = rate.NewLimiter(rate.Every(time.Duration(delayMS)*time.Millisecond), 2)
		e.limiters[host] = lim
	}
	e.mu.Unlock()

	return lim.Wait(ctx)
}

func extractSearchFromHTML(body []byte, baseURL string, spec SearchSpec) ([]indexer.SeriesMatch, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse search html: %w", err)
	}
	if spec.ListSelector == "" {
		return nil, nil
	}

	var hits []indexer.SeriesMatch
	doc.Find(spec.ListSelector).Each(func(_ int, sel *goquery.Selection) {
		title := extractHTMLField(sel, spec.Title, baseURL)
		href := extractHTMLField(sel, spec.URL, baseURL)
		if title == "" || href == "" {
			return
		}
		hits = append(hits, indexer.SeriesMatch{
			Title:    title,
			URL:      href,
			Slug:     extractHTMLField(sel, spec.Slug, baseURL),
			CoverURL: extractHTMLField(sel, spec.Cover, baseURL),
		})
	})

	return hits, nil
}

func extractSearchFromJSON(body []byte, baseURL string, spec SearchSpec) ([]indexer.SeriesMatch, error) {
	items, err := jsonListAtPath(body, spec.ListJSONPath)
	if err != nil {
		return nil, err
	}

	hits := make([]indexer.SeriesMatch, 0, len(items))
	for _, it := range items {
		title := extractJSONField(it, spec.Title, baseURL)
		href := extractJSONField(it, spec.URL, baseURL)
		if title == "" || href == "" {
			continue
		}
		hits = append(hits, indexer.SeriesMatch{
			Title:    title,
			URL:      href,
			Slug:     extractJSONField(it, spec.Slug, baseURL),
			CoverURL: extractJSONField(it, spec.Cover, baseURL),
		})
	}

	return hits, nil
}

type rawChapterFields struct {
	numRaw     string
	volRaw     string
	title      string
	href       string
	dateRaw    string
	group      string
	isOfficial bool
	language   string
}

func unwrapChaptersHTML(body []byte, htmlJSONPath string) ([]byte, error) {
	if strings.TrimSpace(htmlJSONPath) == "" {
		return body, nil
	}
	var parsed any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("parse chapters json wrapper: %w", err)
	}
	return []byte(stringifyJSON(jsonValueAtPath(parsed, htmlJSONPath))), nil
}

func extractChaptersFromHTMLBytes(htmlBytes []byte, baseURL string, def Definition) ([]indexer.ChapterEntry, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(htmlBytes))
	if err != nil {
		return nil, fmt.Errorf("parse chapters html: %w", err)
	}
	if def.Chapters.ListSelector == "" {
		return nil, nil
	}

	var entries []indexer.ChapterEntry
	doc.Find(def.Chapters.ListSelector).Each(func(_ int, sel *goquery.Selection) {
		href := extractHTMLField(sel, def.Chapters.URL, baseURL)
		if href == "" {
			return
		}
		isOfficial := false
		if strings.TrimSpace(def.Chapters.IsOfficialSelector) != "" {
			isOfficial = sel.Find(def.Chapters.IsOfficialSelector).Length() > 0
		}
		entries = append(entries, buildChapterEntry(rawChapterFields{
			numRaw:     extractHTMLField(sel, def.Chapters.Number, baseURL),
			volRaw:     extractHTMLField(sel, def.Chapters.Volume, baseURL),
			title:      extractHTMLField(sel, def.Chapters.Title, baseURL),
			href:       href,
			dateRaw:    extractHTMLField(sel, def.Chapters.ReleasedAt, baseURL),
			group:      extractHTMLField(sel, def.Chapters.Group, baseURL),
			isOfficial: isOfficial,
			language:   extractHTMLField(sel, def.Chapters.Language, baseURL),
		}))
	})

	return entries, nil
}

func extractChaptersFromJSON(body []byte, baseURL string, def Definition) ([]indexer.ChapterEntry, error) {
	items, err := jsonListAtPath(body, def.Chapters.ListJSONPath)
	if err != nil {
		return nil, err
	}

	entries := make([]indexer.ChapterEntry, 0, len(items))
	for _, it := range items {
		href := extractJSONField(it, def.Chapters.URL, baseURL)
		if href == "" {
			continue
		}
		isOfficial := false
		if strings.TrimSpace(def.Chapters.IsOfficialJSONPath) != "" {
			isOfficial = isTruthyJSON(jsonValueAtPath(it, def.Chapters.IsOfficialJSONPath))
		}
		entries = append(entries, buildChapterEntry(rawChapterFields{
			numRaw:     extractJSONField(it, def.Chapters.Number, baseURL),
			volRaw:     extractJSONField(it, def.Chapters.Volume, baseURL),
			title:      extractJSONField(it, def.Chapters.Title, baseURL),
			href:       href,
			dateRaw:    extractJSONField(it, def.Chapters.ReleasedAt, baseURL),
			group:      extractJSONField(it, def.Chapters.Group, baseURL),
			isOfficial: isOfficial,
			language:   extractJSONField(it, def.Chapters.Language, baseURL),
		}))
	}

	return entries, nil
}

func buildChapterEntry(in rawChapterFields) indexer.ChapterEntry {
	var numPtr *float64
	numDisp := strings.TrimSpace(in.numRaw)
	if v, err := strconv.ParseFloat(numDisp, 64); err == nil {
		numPtr = &v
		numDisp = domain.FormatChapterNumber(v)
	}

	var volPtr *float64
	if v, err := strconv.ParseFloat(strings.TrimSpace(in.volRaw), 64); err == nil {
		volPtr = &v
	}

	var released *time.Time
	if ts, ok := parseFlexibleDate(in.dateRaw); ok {
		released = &ts
	}

	var seasonPtr *int
	if sNum, ok := extractSeasonNumber(in.title, in.numRaw); ok {
		seasonPtr = &sNum
	}

	return indexer.ChapterEntry{
		NumberDisplay: numDisp,
		NumberNumeric: numPtr,
		SeasonNumber:  seasonPtr,
		VolumeNumber:  volPtr,
		Title:         strings.TrimSpace(in.title),
		URL:           in.href,
		Group:         strings.TrimSpace(in.group),
		IsOfficial:    in.isOfficial,
		Language:      strings.TrimSpace(in.language),
		ReleasedAt:    released,
	}
}

func extractSeasonNumber(candidates ...string) (int, bool) {
	for _, raw := range candidates {
		if m := chapterSeasonExtractR.FindStringSubmatch(raw); len(m) > 1 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n <= 50 {
				return n, true
			}
		}
	}
	return 0, false
}

func parseChapterNumberString(val string) string {
	if m := chapterKeywordNumRE.FindStringSubmatch(val); len(m) > 1 {
		return m[1]
	}
	stripped := chapterPrefixStripRE.ReplaceAllString(val, " ")
	if m := chapterNumFallbackRE.FindStringSubmatch(stripped); len(m) > 1 {
		return m[1]
	}
	if m := chapterNumFallbackRE.FindStringSubmatch(val); len(m) > 1 {
		return m[1]
	}
	return val
}

func extractPagesFromHTML(body []byte, spec PagesSpec) ([]string, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse pages html: %w", err)
	}
	if spec.ImageSelector == "" {
		return nil, nil
	}

	primaryAttr := spec.ImageAttr
	if primaryAttr == "" {
		primaryAttr = attrSrc
	}

	var urls []string
	doc.Find(spec.ImageSelector).Each(func(_ int, sel *goquery.Selection) {
		val, ok := sel.Attr(primaryAttr)
		if (!ok || strings.TrimSpace(val) == "") && spec.ImageFallback != "" {
			val, _ = sel.Attr(spec.ImageFallback)
		}
		val = strings.TrimSpace(val)
		if val != "" && !strings.HasPrefix(val, "data:") {
			urls = append(urls, val)
		}
	})

	return urls, nil
}

func extractPagesFromJSON(body []byte, spec PagesSpec) ([]string, error) {
	items, err := jsonListAtPath(body, spec.ListJSONPath)
	if err != nil {
		return nil, err
	}

	urls := make([]string, 0, len(items))
	for _, it := range items {
		switch v := it.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				urls = append(urls, strings.TrimSpace(v))
			}
		default:
			if spec.URLJSONPath != "" {
				if val := stringifyJSON(jsonValueAtPath(it, spec.URLJSONPath)); val != "" {
					urls = append(urls, val)
				}
			}
		}
	}

	return urls, nil
}

func extractPagesFromRegex(body []byte, spec PagesSpec) ([]string, error) {
	if spec.Regex == "" {
		return nil, nil
	}
	re, err := regexp.Compile(spec.Regex)
	if err != nil {
		return nil, fmt.Errorf("compile pages regex: %w", err)
	}

	matches := re.FindAllStringSubmatch(string(body), -1)
	urls := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) > 1 && strings.TrimSpace(m[1]) != "" {
			urls = append(urls, strings.TrimSpace(m[1]))
		} else if len(m) > 0 && strings.TrimSpace(m[0]) != "" {
			urls = append(urls, strings.TrimSpace(m[0]))
		}
	}

	return urls, nil
}

func extractNextDataJSON(body []byte) ([]byte, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse next_data html: %w", err)
	}
	raw := strings.TrimSpace(doc.Find("script#__NEXT_DATA__").First().Text())
	if raw == "" {
		return nil, errors.New("script#__NEXT_DATA__ not found in HTML")
	}

	return []byte(raw), nil
}

func extractHTMLField(sel *goquery.Selection, spec FieldSpec, baseURL string) string {
	if spec.Selector == "" && spec.Attr == "" && spec.Regex == "" {
		return ""
	}

	target := sel
	if spec.Selector != "" {
		target = sel.Find(spec.Selector).First()
	}
	if target.Length() == 0 {
		return ""
	}

	var raw string
	if spec.Attr != "" {
		raw, _ = target.Attr(spec.Attr)
	} else {
		raw = target.Text()
	}

	return applyFieldPost(raw, spec, baseURL)
}

func extractJSONField(obj any, spec FieldSpec, baseURL string) string {
	if spec.JSONPath == "" {
		return ""
	}
	raw := stringifyJSON(jsonValueAtPath(obj, spec.JSONPath))
	return applyFieldPost(raw, spec, baseURL)
}

func applyFieldPost(raw string, spec FieldSpec, baseURL string) string {
	val := strings.TrimSpace(raw)
	if spec.Regex != "" {
		val = applyRegexExtract(val, spec.Regex)
	}

	for _, flt := range spec.Filters {
		val = applyFilter(val, flt, baseURL)
	}

	return strings.TrimSpace(val)
}

func applyFilter(val string, flt FilterSpec, baseURL string) string {
	switch FilterName(strings.ToLower(strings.TrimSpace(string(flt.Name)))) {
	case FilterTrim:
		return strings.TrimSpace(val)
	case FilterLower:
		return strings.ToLower(val)
	case FilterUpper:
		return strings.ToUpper(val)
	case FilterURLResolve:
		return resolveRelativeURL(baseURL, val)
	case FilterRegexExtract:
		return applyRegexExtract(val, flt.Pattern)
	case FilterRegexReplace:
		if re, err := regexp.Compile(flt.Pattern); err == nil {
			return re.ReplaceAllString(val, flt.Replace)
		}
		return val
	case FilterParseChapterNumber:
		return parseChapterNumberString(val)
	case FilterParseDate:
		return applyDateFilter(val, flt.Layout)
	default:
		return val
	}
}

func applyRegexExtract(val, pattern string) string {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return val
	}
	if m := re.FindStringSubmatch(val); len(m) > 1 {
		return m[1]
	} else if len(m) == 1 {
		return m[0]
	}

	return val
}

func applyDateFilter(val, layout string) string {
	if layout != "" {
		if ts, err := time.Parse(layout, strings.TrimSpace(val)); err == nil {
			return ts.UTC().Format(time.RFC3339)
		}
	}
	if ts, ok := parseFlexibleDate(val); ok {
		return ts.Format(time.RFC3339)
	}

	return val
}

func jsonListAtPath(raw []byte, dotPath string) ([]any, error) {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse json payload: %w", err)
	}

	node := parsed
	if strings.TrimSpace(dotPath) != "" {
		node = jsonValueAtPath(parsed, dotPath)
	}
	arr, ok := node.([]any)
	if !ok {
		return nil, nil
	}

	return arr, nil
}

func jsonValueAtPath(root any, dotPath string) any {
	cur := root
	for seg := range strings.SplitSeq(dotPath, ".") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		switch node := cur.(type) {
		case map[string]any:
			cur = node[seg]
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil
			}
			cur = node[idx]
		default:
			return nil
		}
	}

	return cur
}

func stringifyJSON(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(val)
	default:
		return fmt.Sprintf("%v", val)
	}
}

func buildRequestURL(baseURL, pathTmpl string, vars map[string]string) string {
	rendered := strings.TrimSpace(applyTemplate(pathTmpl, vars))
	if strings.HasPrefix(rendered, "http://") || strings.HasPrefix(rendered, "https://") {
		return rendered
	}
	if rendered == "" {
		return baseURL
	}

	return resolveRelativeURL(baseURL+"/", rendered)
}

func applyTemplate(tmpl string, vars map[string]string) string {
	out := tmpl
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
	}

	return out
}

func renderHeaders(hdrs, vars map[string]string) map[string]string {
	if len(hdrs) == 0 {
		return nil
	}
	out := make(map[string]string, len(hdrs))
	for k, v := range hdrs {
		out[k] = applyTemplate(v, vars)
	}

	return out
}

func resolveRelativeURL(baseRaw, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		return href
	}
	base, err := url.Parse(baseRaw)
	if err != nil {
		return href
	}
	ref, err := url.Parse(href)
	if err != nil {
		return href
	}

	return base.ResolveReference(ref).String()
}

func parseFlexibleDate(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339,
		"2006-01-02",
		"January 2, 2006",
		"Jan 2, 2006",
		"2 January 2006",
		"2006/01/02",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts.UTC(), true
		}
	}

	return parseRelativeDate(s)
}

func parseRelativeDate(raw string) (time.Time, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	now := time.Now().UTC()
	switch lower {
	case "just now", "now", "today":
		return now, true
	case "yesterday":
		return now.Add(-24 * time.Hour), true
	}

	m := relativeDateRE.FindStringSubmatch(lower)
	if len(m) < 3 {
		return time.Time{}, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 0 {
		return time.Time{}, false
	}
	unitDur := relativeUnitDuration(m[2])
	if unitDur <= 0 {
		return time.Time{}, false
	}
	return now.Add(-time.Duration(n) * unitDur), true
}

func relativeUnitDuration(unit string) time.Duration {
	switch unit {
	case "s", "sec", "secs", "second", "seconds":
		return time.Second
	case "m", "min", "mins", "minute", "minutes":
		return time.Minute
	case "h", "hr", "hrs", "hour", "hours":
		return time.Hour
	case "d", "day", "days":
		return 24 * time.Hour
	case "w", "wk", "wks", "week", "weeks":
		return 7 * 24 * time.Hour
	case "mo", "mos", "month", "months":
		return 30 * 24 * time.Hour
	case "y", "yr", "yrs", "year", "years":
		return 365 * 24 * time.Hour
	default:
		return 0
	}
}

func dedupeChapterEntries(in []indexer.ChapterEntry) []indexer.ChapterEntry {
	seen := make(map[string]struct{}, len(in))
	out := make([]indexer.ChapterEntry, 0, len(in))
	for _, e := range in {
		key := e.URL
		if e.NumberNumeric != nil {
			key = "n:" + domain.FormatChapterNumber(*e.NumberNumeric)
			// Preserve distinct provider/group versions on multi-group aggregators.
			if grp := strings.ToLower(strings.TrimSpace(e.Group)); grp != "" {
				key += "|g:" + grp
			}
			if e.IsOfficial {
				key += "|official"
			}
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}

	return out
}

func isTruthyJSON(v any) bool {
	switch val := v.(type) {
	case bool:
		return val
	case float64:
		return val != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(val))
		return s == "true" || s == "1" || s == "yes"
	default:
		return false
	}
}

func pickBestSeriesHit(title string, aliases []string, hits []indexer.SeriesMatch) indexer.SeriesMatch {
	targets := make([]string, 0, 1+len(aliases))
	if norm := domain.NormalizeTitle(title); norm != "" {
		targets = append(targets, norm)
	}
	for _, a := range aliases {
		if norm := domain.NormalizeTitle(a); norm != "" && !slices.Contains(targets, norm) {
			targets = append(targets, norm)
		}
	}
	if len(targets) == 0 {
		return indexer.SeriesMatch{}
	}

	var (
		best      indexer.SeriesMatch
		bestScore float64
	)
	for _, h := range hits {
		normHit := domain.NormalizeTitle(h.Title)
		if normHit == "" {
			continue
		}
		for _, target := range targets {
			score := scoreSeriesTitleMatch(target, normHit)
			if score > bestScore {
				bestScore = score
				best = h
			}
		}
	}

	if bestScore == 0 {
		return indexer.SeriesMatch{}
	}
	return best
}

func scoreSeriesTitleMatch(normTarget, normHit string) float64 {
	if normTarget == normHit {
		return 1.0
	}

	tCore := stripLeadingArticle(normTarget)
	hCore := stripLeadingArticle(normHit)
	if tCore != "" && tCore == hCore {
		return 0.95
	}
	if prefixScore := multiWordPrefixScore(tCore, hCore); prefixScore > 0 {
		return prefixScore
	}

	tSet := uniqueTitleTokens(tCore)
	hSet := uniqueTitleTokens(hCore)
	overlap := countSharedTokens(tSet, hSet)
	if overlap == 0 {
		return 0
	}

	jaccard := float64(overlap) / float64(len(tSet)+len(hSet)-overlap)
	if len(tSet) == 1 {
		if len(hSet) <= 2 && jaccard >= 0.5 {
			return jaccard
		}
		return 0
	}
	if overlap >= 2 && jaccard >= 0.6 {
		return jaccard
	}
	return 0
}

// multiWordPrefixScore matches titles where one side omits a subtitle (e.g.
// "Starlight Almanac" vs "Starlight Almanac: Paper Moon") while requiring at
// least 2 words in the shared prefix so single common words never false-match.
func multiWordPrefixScore(a, b string) float64 {
	shorter, longer := a, b
	if len(shorter) > len(longer) {
		shorter, longer = b, a
	}
	if len(strings.Fields(shorter)) < 2 || !strings.HasPrefix(longer, shorter+" ") {
		return 0
	}
	return 0.8 + 0.1*(float64(len(shorter))/float64(len(longer)))
}

func countSharedTokens(a, b map[string]struct{}) int {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	overlap := 0
	for tok := range a {
		if _, ok := b[tok]; ok {
			overlap++
		}
	}
	return overlap
}

func stripLeadingArticle(norm string) string {
	for _, prefix := range []string{"the ", "a ", "an "} {
		if trimmed, ok := strings.CutPrefix(norm, prefix); ok && trimmed != "" {
			return trimmed
		}
	}
	return norm
}

func uniqueTitleTokens(norm string) map[string]struct{} {
	fields := strings.Fields(norm)
	set := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		set[f] = struct{}{}
	}
	return set
}
