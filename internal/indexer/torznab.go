package indexer

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

// TorznabClient implements Client for Torznab (Prowlarr/Jackett/Nyaa) and Newznab (Usenet) feeds.
type TorznabClient struct {
	ID            string
	Name          string
	BaseURL       string
	APIKey        string
	Protocol      domain.Protocol // ProtocolTorrent (torznab) or ProtocolUsenet (newznab)
	Categories    []int
	UseBookSearch bool // when true, queries t=book before falling back to t=search
	HTTPClient    *http.Client
}

type rssDocument struct {
	XMLName xml.Name   `xml:"rss"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title string    `xml:"title"`
	Items []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string          `xml:"title"`
	GUID        string          `xml:"guid"`
	Link        string          `xml:"link"`
	Comments    string          `xml:"comments"`
	PubDate     string          `xml:"pubDate"`
	Size        int64           `xml:"size"`
	Enclosure   rssEnclosure    `xml:"enclosure"`
	TorznabAttr []znabAttribute `xml:"http://torznab.com/schemas/2015/feed attr"`
	NewznabAttr []znabAttribute `xml:"http://www.newznab.com/DTD/2010/feeds/attributes/ attr"`
	PlainAttr   []znabAttribute `xml:"attr"`
}

type rssEnclosure struct {
	URL    string `xml:"url,attr"`
	Length int64  `xml:"length,attr"`
	Type   string `xml:"type,attr"`
}

type znabAttribute struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type znabError struct {
	XMLName     xml.Name `xml:"error"`
	Code        string   `xml:"code,attr"`
	Description string   `xml:"description,attr"`
}

type znabCaps struct {
	XMLName xml.Name `xml:"caps"`
}

// Test verifies connectivity and API key validity via `t=caps`.
func (t *TorznabClient) Test(ctx context.Context) error {
	endpoint, err := t.buildURL("caps", "", nil, 0)
	if err != nil {
		return err
	}

	body, err := t.fetchXML(ctx, endpoint)
	if err != nil {
		return err
	}

	if err := checkZnabError(body); err != nil {
		return err
	}

	var caps znabCaps
	if err := xml.Unmarshal(body, &caps); err != nil {
		return fmt.Errorf("invalid torznab/newznab caps XML: %w", err)
	}

	return nil
}

// Search queries the Torznab/Newznab API for releases matching q (supporting t=book and t=search).
func (t *TorznabClient) Search(ctx context.Context, q SearchQuery) ([]Release, error) {
	queryText := buildTorznabQueryString(q)
	cats := q.Categories
	if len(cats) == 0 {
		cats = t.Categories
	}

	if t.UseBookSearch {
		if bookURL, err := t.buildURL("book", queryText, cats, q.Limit); err == nil {
			if hits, bErr := t.fetchReleases(ctx, bookURL); bErr == nil && len(hits) > 0 {
				return hits, nil
			}
		}
	}

	endpoint, err := t.buildURL("search", queryText, cats, q.Limit)
	if err != nil {
		return nil, err
	}

	return t.fetchReleases(ctx, endpoint)
}

// RSS fetches the latest feed items without a query string.
func (t *TorznabClient) RSS(ctx context.Context, categories []int, limit int) ([]Release, error) {
	cats := categories
	if len(cats) == 0 {
		cats = t.Categories
	}

	endpoint, err := t.buildURL("search", "", cats, limit)
	if err != nil {
		return nil, err
	}

	return t.fetchReleases(ctx, endpoint)
}

func (t *TorznabClient) fetchReleases(ctx context.Context, endpoint string) ([]Release, error) {
	body, err := t.fetchXML(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if err := checkZnabError(body); err != nil {
		return nil, err
	}

	var doc rssDocument
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("parse torznab/newznab rss: %w", err)
	}

	proto := t.Protocol
	if proto == "" {
		proto = domain.ProtocolTorrent
	}

	out := make([]Release, 0, len(doc.Channel.Items))
	for _, it := range doc.Channel.Items {
		rel := t.mapRSSItem(it, proto)
		if rel.Title != "" && rel.DownloadURL != "" {
			out = append(out, rel)
		}
	}

	return out, nil
}

func (t *TorznabClient) mapRSSItem(it rssItem, proto domain.Protocol) Release {
	attrs := collectZnabAttrs(it)

	dlURL := strings.TrimSpace(it.Enclosure.URL)
	if dlURL == "" {
		dlURL = strings.TrimSpace(it.Link)
	}
	if magnet := attrs["magneturl"]; dlURL == "" && magnet != "" {
		dlURL = magnet
	}

	infoURL := strings.TrimSpace(it.Comments)
	if infoURL == "" {
		infoURL = strings.TrimSpace(it.GUID)
	}

	size := it.Enclosure.Length
	if size <= 0 {
		size = it.Size
	}
	if sAttr, err := strconv.ParseInt(attrs["size"], 10, 64); err == nil && sAttr > 0 {
		size = sAttr
	}

	seeders, _ := strconv.Atoi(attrs["seeders"])
	peers, _ := strconv.Atoi(attrs["peers"])

	var pubAt *time.Time
	if parsed, ok := parseRSSDate(it.PubDate); ok {
		pubAt = &parsed
	}

	guid := strings.TrimSpace(it.GUID)
	if guid == "" {
		guid = dlURL
	}

	return Release{
		GUID:        guid,
		Title:       strings.TrimSpace(it.Title),
		IndexerID:   t.ID,
		IndexerName: t.Name,
		Protocol:    proto,
		DownloadURL: dlURL,
		InfoURL:     infoURL,
		SizeBytes:   size,
		Seeders:     seeders,
		Peers:       peers,
		PublishedAt: pubAt,
	}
}

func collectZnabAttrs(it rssItem) map[string]string {
	out := make(map[string]string, len(it.TorznabAttr)+len(it.NewznabAttr)+len(it.PlainAttr))
	for _, a := range it.PlainAttr {
		out[strings.ToLower(strings.TrimSpace(a.Name))] = strings.TrimSpace(a.Value)
	}
	for _, a := range it.NewznabAttr {
		out[strings.ToLower(strings.TrimSpace(a.Name))] = strings.TrimSpace(a.Value)
	}
	for _, a := range it.TorznabAttr {
		out[strings.ToLower(strings.TrimSpace(a.Name))] = strings.TrimSpace(a.Value)
	}

	return out
}

func (t *TorznabClient) buildURL(action, query string, categories []int, limit int) (string, error) {
	rawBase := strings.TrimSpace(t.BaseURL)
	if err := domain.ValidateHTTPURL(rawBase); err != nil {
		return "", err
	}

	u, err := url.Parse(rawBase)
	if err != nil {
		return "", fmt.Errorf("%w: invalid indexer base URL", domain.ErrInvalidInput)
	}

	params := u.Query()
	params.Set("t", action)
	if strings.TrimSpace(t.APIKey) != "" {
		params.Set("apikey", strings.TrimSpace(t.APIKey))
	}
	if strings.TrimSpace(query) != "" {
		if action == "book" {
			params.Set("title", strings.TrimSpace(query))
		} else {
			params.Set("q", strings.TrimSpace(query))
		}
	}
	if len(categories) > 0 {
		parts := make([]string, 0, len(categories))
		for _, c := range categories {
			if c > 0 {
				parts = append(parts, strconv.Itoa(c))
			}
		}
		if len(parts) > 0 {
			params.Set("cat", strings.Join(parts, ","))
		}
	}
	if limit > 0 {
		params.Set("limit", strconv.Itoa(limit))
	}
	u.RawQuery = params.Encode()

	return u.String(), nil
}

func (t *TorznabClient) fetchXML(ctx context.Context, endpoint string) ([]byte, error) {
	client := t.HTTPClient
	if client == nil {
		client = netutil.NewLocalIntegrationHTTPClient(20 * time.Second)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create torznab request: %w", RedactURLError(err))
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "application/rss+xml, application/xml, text/xml")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch torznab/newznab feed: %w", RedactURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxHTTPResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read torznab/newznab response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("torznab/newznab HTTP %d", resp.StatusCode)
	}

	return body, nil
}

func checkZnabError(body []byte) error {
	var zErr znabError
	if err := xml.Unmarshal(body, &zErr); err == nil && zErr.XMLName.Local == "error" && (zErr.Code != "" || zErr.Description != "") {
		return fmt.Errorf("indexer error %s: %s", zErr.Code, zErr.Description)
	}

	return nil
}

func buildTorznabQueryString(q SearchQuery) string {
	title := strings.TrimSpace(q.SeriesTitle)
	if title == "" {
		return ""
	}
	if q.ChapterNumber != nil {
		return fmt.Sprintf("%s %s", title, domain.FormatChapterNumber(*q.ChapterNumber))
	}
	if q.VolumeNumber != nil {
		return fmt.Sprintf("%s Vol %s", title, domain.FormatChapterNumber(*q.VolumeNumber))
	}

	return title
}

func parseRSSDate(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
		time.RFC3339,
		"Mon, 2 Jan 2006 15:04:05 -0700",
		"Mon, 2 Jan 2006 15:04:05 MST",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts.UTC(), true
		}
	}

	return time.Time{}, false
}
