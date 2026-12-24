package indexer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const defaultMangaDexAPI = "https://api.mangadex.org"

// MangaDexClient is the native Go direct source adapter for the official MangaDex v5 API
// (handles multi-step /manga/{id}/feed and /at-home/server/{chapterID} image token resolution).
type MangaDexClient struct {
	ID         string
	Name       string
	BaseURL    string
	HTTPClient *http.Client
	limiter    *rate.Limiter
}

// NewMangaDexClient constructs a polite rate-limited MangaDex direct source client.
func NewMangaDexClient(id, name, baseURL string, httpClient *http.Client) *MangaDexClient {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultMangaDexAPI
	}
	if name == "" {
		name = "MangaDex"
	}

	return &MangaDexClient{
		ID:         id,
		Name:       name,
		BaseURL:    base,
		HTTPClient: httpClient,
		limiter:    rate.NewLimiter(rate.Every(250*time.Millisecond), 3),
	}
}

type mdFeedResponse struct {
	Result string          `json:"result"`
	Total  int             `json:"total"`
	Data   []mdChapterItem `json:"data"`
}

type mdChapterItem struct {
	ID         string `json:"id"`
	Attributes struct {
		Volume             string `json:"volume"`
		Chapter            string `json:"chapter"`
		Title              string `json:"title"`
		TranslatedLanguage string `json:"translatedLanguage"`
		Pages              int    `json:"pages"`
		ExternalURL        string `json:"externalUrl"`
		PublishAt          string `json:"publishAt"`
	} `json:"attributes"`
	Relationships []struct {
		Type       string `json:"type"`
		Attributes struct {
			Name string `json:"name"`
		} `json:"attributes"`
	} `json:"relationships"`
}

type mdMangaSearchResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

type mdAtHomeResponse struct {
	Result  string `json:"result"`
	BaseURL string `json:"baseUrl"`
	Chapter struct {
		Hash string   `json:"hash"`
		Data []string `json:"data"`
	} `json:"chapter"`
}

// Test verifies reachability against MangaDex `/ping`.
func (m *MangaDexClient) Test(ctx context.Context) error {
	body, err := m.getBytes(ctx, m.BaseURL+"/ping")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(body)) != "pong" {
		return errors.New("unexpected mangadex ping response")
	}

	return nil
}

// Search queries MangaDex chapter releases for a series (preferring explicit MangaDexID, falling back to title lookup).
// When searching a specific chapter or volume, paginates up to 300 entries and filters strictly to matching releases.
func (m *MangaDexClient) Search(ctx context.Context, q SearchQuery) ([]Release, error) {
	mangaID := strings.TrimSpace(q.MangaDexID)
	if mangaID == "" && strings.TrimSpace(q.SeriesTitle) != "" {
		resolved, err := m.lookupMangaID(ctx, q.SeriesTitle)
		if err != nil {
			return nil, err
		}
		mangaID = resolved
	}
	if mangaID == "" {
		return nil, nil
	}

	maxPages := 1
	if q.ChapterNumber != nil || q.VolumeNumber != nil {
		maxPages = 4
	}

	var all []Release
	offset := 0
	for range maxPages {
		feed, err := m.fetchFeedPage(ctx, mangaID, offset)
		if err != nil {
			return nil, err
		}
		batch := m.mapChapters(q.SeriesTitle, feed.Data)
		all = append(all, filterMangaDexReleases(batch, q.VolumeNumber, q.ChapterNumber)...)
		offset += len(feed.Data)
		if len(feed.Data) == 0 || offset >= feed.Total || (q.ChapterNumber != nil && len(all) > 0) {
			break
		}
	}

	return all, nil
}

func (m *MangaDexClient) fetchFeedPage(ctx context.Context, mangaID string, offset int) (mdFeedResponse, error) {
	params := url.Values{}
	params.Set("limit", "100")
	params.Set("offset", strconv.Itoa(offset))
	params.Set("order[chapter]", "desc")
	params.Add("includes[]", "scanlation_group")
	params.Add("contentRating[]", "safe")
	params.Add("contentRating[]", "suggestive")
	params.Add("contentRating[]", "erotica")

	endpoint := fmt.Sprintf("%s/manga/%s/feed?%s", m.BaseURL, url.PathEscape(mangaID), params.Encode())
	var feed mdFeedResponse
	err := m.getJSON(ctx, endpoint, &feed)
	return feed, err
}

func filterMangaDexReleases(in []Release, targetVol, targetCh *float64) []Release {
	if targetVol == nil && targetCh == nil {
		return in
	}
	out := make([]Release, 0, len(in))
	for _, r := range in {
		if targetCh != nil && (r.ChapterNumber == nil || *r.ChapterNumber != *targetCh) {
			continue
		}
		if targetVol != nil && (r.VolumeNumber == nil || *r.VolumeNumber != *targetVol) {
			continue
		}
		out = append(out, r)
	}

	return out
}

// RSS fetches the latest chapter uploads from MangaDex `/chapter`.
func (m *MangaDexClient) RSS(ctx context.Context, _ []int, limit int) ([]Release, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	params := url.Values{}
	params.Set("limit", strconv.Itoa(limit))
	params.Set("order[publishAt]", "desc")
	params.Add("includes[]", "scanlation_group")

	endpoint := fmt.Sprintf("%s/chapter?%s", m.BaseURL, params.Encode())
	var feed mdFeedResponse
	if err := m.getJSON(ctx, endpoint, &feed); err != nil {
		return nil, err
	}

	return m.mapChapters("", feed.Data), nil
}

// FetchChapterPages resolves ordered image URLs for a MangaDex chapter UUID via `/at-home/server/{id}`.
func (m *MangaDexClient) FetchChapterPages(ctx context.Context, chapterID string) ([]ChapterPage, error) {
	cleanID := strings.TrimSpace(chapterID)
	if cleanID == "" {
		return nil, fmt.Errorf("%w: mangadex chapter ID required", domain.ErrInvalidInput)
	}

	endpoint := fmt.Sprintf("%s/at-home/server/%s", m.BaseURL, url.PathEscape(cleanID))
	var resp mdAtHomeResponse
	if err := m.getJSON(ctx, endpoint, &resp); err != nil {
		return nil, err
	}

	base := strings.TrimRight(strings.TrimSpace(resp.BaseURL), "/")
	if base == "" || resp.Chapter.Hash == "" {
		return nil, errors.New("mangadex at-home returned empty baseUrl or hash")
	}

	pages := make([]ChapterPage, 0, len(resp.Chapter.Data))
	for i, file := range resp.Chapter.Data {
		pages = append(pages, ChapterPage{
			Index: i + 1,
			URL:   fmt.Sprintf("%s/data/%s/%s", base, resp.Chapter.Hash, file),
		})
	}

	return pages, nil
}

func (m *MangaDexClient) lookupMangaID(ctx context.Context, title string) (string, error) {
	params := url.Values{}
	params.Set("title", strings.TrimSpace(title))
	params.Set("limit", "1")

	var resp mdMangaSearchResponse
	if err := m.getJSON(ctx, m.BaseURL+"/manga?"+params.Encode(), &resp); err != nil {
		return "", err
	}
	if len(resp.Data) == 0 {
		return "", nil
	}

	return resp.Data[0].ID, nil
}

func (m *MangaDexClient) mapChapters(seriesTitle string, items []mdChapterItem) []Release {
	out := make([]Release, 0, len(items))
	for _, ch := range items {
		// Skip externally hosted redirect-only chapters (0 downloadable pages on MangaDex).
		if strings.TrimSpace(ch.Attributes.ExternalURL) != "" || ch.Attributes.Pages <= 0 {
			continue
		}

		group := ""
		for _, rel := range ch.Relationships {
			if rel.Type == "scanlation_group" && rel.Attributes.Name != "" {
				group = strings.TrimSpace(rel.Attributes.Name)
				break
			}
		}

		var chNum *float64
		if v, err := strconv.ParseFloat(strings.TrimSpace(ch.Attributes.Chapter), 64); err == nil {
			chNum = &v
		}
		var volNum *float64
		if v, err := strconv.ParseFloat(strings.TrimSpace(ch.Attributes.Volume), 64); err == nil {
			volNum = &v
		}

		var pubAt *time.Time
		if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(ch.Attributes.PublishAt)); err == nil {
			utc := ts.UTC()
			pubAt = &utc
		}

		lang := domain.NormalizeLanguage(ch.Attributes.TranslatedLanguage)
		title := FormatDirectReleaseTitle(seriesTitle, volNum, chNum, "", ch.Attributes.Title, group, lang)

		out = append(out, Release{
			GUID:           "mangadex:" + ch.ID,
			Title:          title,
			IndexerID:      m.ID,
			IndexerName:    m.Name,
			Protocol:       domain.ProtocolDirect,
			DownloadURL:    ch.ID,
			InfoURL:        "https://mangadex.org/chapter/" + ch.ID,
			LanguageCode:   lang,
			ScanlatorGroup: group,
			ChapterNumber:  chNum,
			VolumeNumber:   volNum,
			PublishedAt:    pubAt,
			PageCount:      ch.Attributes.Pages,
		})
	}

	return out
}

func (m *MangaDexClient) getJSON(ctx context.Context, endpoint string, dst any) error {
	body, err := m.getBytes(ctx, endpoint)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("decode mangadex json: %w", err)
	}

	return nil
}

func (m *MangaDexClient) getBytes(ctx context.Context, endpoint string) ([]byte, error) {
	if m.limiter != nil {
		if err := m.limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("mangadex rate limit: %w", err)
		}
	}

	client := m.HTTPClient
	if client == nil {
		client = netutil.NewPublicHTTPClient(20 * time.Second)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create mangadex request: %w", err)
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request mangadex: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxHTTPResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read mangadex response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("mangadex HTTP %d", resp.StatusCode)
	}

	return body, nil
}
