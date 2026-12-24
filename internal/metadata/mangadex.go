package metadata

import (
	"context"
	"encoding/json"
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

const (
	defaultMangaDexBaseURL = "https://api.mangadex.org"
	defaultMangaDexUploads = "https://uploads.mangadex.org"
	maxMangaDexBodyBytes   = 4 << 20
	maxMangaDexFeedPages   = 10
	mangaDexFeedLimit      = 500
)

// MangaDexManga holds canonical series metadata returned by MangaDex REST API v5.
type MangaDexManga struct {
	ID           string
	AniListID    *int
	MALID        *int
	TitleEnglish string
	TitleRomaji  string
	TitleNative  string
	AltTitles    []string
	Description  string
	OriginalLang string
	Status       domain.PublicationStatus
	StartYear    *int
	IsAdult      bool
	Genres       []string
	Authors      []string
	Artists      []string
	CoverURL     string
	LastChapter  string
	LastVolume   string
}

// CanonicalTitle returns the best available title for a MangaDexManga.
func (m MangaDexManga) CanonicalTitle() string {
	for _, t := range []string{m.TitleEnglish, m.TitleRomaji, m.TitleNative} {
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			return trimmed
		}
	}

	return "MangaDex " + m.ID
}

// MangaDexClient queries MangaDex REST API v5 for manga metadata and canonical chapter feeds.
type MangaDexClient struct {
	baseURL    string
	uploadsURL string
	httpClient *http.Client
	limiter    *rate.Limiter
}

// NewMangaDexClient constructs a polite rate-limited MangaDex v5 client (~4 req/sec).
func NewMangaDexClient(baseURL string, httpClient *http.Client) *MangaDexClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultMangaDexBaseURL
	}
	if httpClient == nil {
		httpClient = netutil.NewPublicHTTPClient(20 * time.Second)
	}

	return &MangaDexClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		uploadsURL: defaultMangaDexUploads,
		httpClient: httpClient,
		limiter:    rate.NewLimiter(rate.Every(250*time.Millisecond), 4),
	}
}

type mdMangaItem struct {
	ID         string `json:"id"`
	Attributes struct {
		Title         map[string]string   `json:"title"`
		AltTitles     []map[string]string `json:"altTitles"`
		Description   map[string]string   `json:"description"`
		Links         map[string]string   `json:"links"`
		OriginalLang  string              `json:"originalLanguage"`
		LastVolume    string              `json:"lastVolume"`
		LastChapter   string              `json:"lastChapter"`
		Status        string              `json:"status"`
		Year          *int                `json:"year"`
		ContentRating string              `json:"contentRating"`
		Tags          []struct {
			Attributes struct {
				Name  map[string]string `json:"name"`
				Group string            `json:"group"`
			} `json:"attributes"`
		} `json:"tags"`
	} `json:"attributes"`
	Relationships []struct {
		ID         string `json:"id"`
		Type       string `json:"type"`
		Attributes struct {
			Name     string `json:"name"`
			FileName string `json:"fileName"`
		} `json:"attributes"`
	} `json:"relationships"`
}

// Search queries MangaDex /manga by title respecting opt-in NSFW content ratings.
func (c *MangaDexClient) Search(ctx context.Context, query string, opts SearchOptions) ([]MangaDexManga, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("%w: empty search query", domain.ErrInvalidInput)
	}

	limit := opts.Limit
	if limit <= 0 || limit > 20 {
		limit = 10
	}

	params := url.Values{}
	params.Set("title", q)
	params.Set("limit", strconv.Itoa(limit))
	params.Add("includes[]", "cover_art")
	params.Add("includes[]", "author")
	params.Add("includes[]", "artist")
	params.Add("contentRating[]", "safe")
	params.Add("contentRating[]", "suggestive")
	if opts.AllowNSFW {
		params.Add("contentRating[]", "erotica")
		params.Add("contentRating[]", "pornographic")
	}

	var resp struct {
		Data []mdMangaItem `json:"data"`
	}
	if err := c.doGET(ctx, "/manga?"+params.Encode(), &resp); err != nil {
		return nil, err
	}

	out := make([]MangaDexManga, 0, len(resp.Data))
	for _, item := range resp.Data {
		out = append(out, item.toDomain(c.uploadsURL))
	}

	return out, nil
}

// FetchByID retrieves full MangaDex metadata for a manga UUID.
func (c *MangaDexClient) FetchByID(ctx context.Context, mangaID string) (*MangaDexManga, error) {
	id := strings.TrimSpace(mangaID)
	if id == "" {
		return nil, fmt.Errorf("%w: mangadex id is required", domain.ErrInvalidInput)
	}

	params := url.Values{}
	params.Add("includes[]", "cover_art")
	params.Add("includes[]", "author")
	params.Add("includes[]", "artist")

	var resp struct {
		Data mdMangaItem `json:"data"`
	}
	if err := c.doGET(ctx, "/manga/"+url.PathEscape(id)+"?"+params.Encode(), &resp); err != nil {
		return nil, err
	}
	if resp.Data.ID == "" {
		return nil, fmt.Errorf("%w: mangadex id %q", domain.ErrNotFound, id)
	}

	m := resp.Data.toDomain(c.uploadsURL)
	return &m, nil
}

// FetchChapters fetches and deduplicates canonical chapter entries from MangaDex's /manga/{id}/feed endpoint.
func (c *MangaDexClient) FetchChapters(ctx context.Context, mangaID string, allowNSFW bool) ([]CanonicalChapter, error) {
	id := strings.TrimSpace(mangaID)
	if id == "" {
		return nil, fmt.Errorf("%w: mangadex id is required", domain.ErrInvalidInput)
	}

	type chapterEntry struct {
		ID         string `json:"id"`
		Attributes struct {
			Volume             string `json:"volume"`
			Chapter            string `json:"chapter"`
			Title              string `json:"title"`
			TranslatedLanguage string `json:"translatedLanguage"`
			PublishAt          string `json:"publishAt"`
			CreatedAt          string `json:"createdAt"`
		} `json:"attributes"`
	}

	chapters := make([]CanonicalChapter, 0, 64)
	offset := 0

	for range maxMangaDexFeedPages {
		params := url.Values{}
		params.Set("limit", strconv.Itoa(mangaDexFeedLimit))
		params.Set("offset", strconv.Itoa(offset))
		params.Set("order[chapter]", "asc")
		params.Set("includeEmptyPages", "0")
		params.Add("contentRating[]", "safe")
		params.Add("contentRating[]", "suggestive")
		if allowNSFW {
			params.Add("contentRating[]", "erotica")
			params.Add("contentRating[]", "pornographic")
		}

		var resp struct {
			Data   []chapterEntry `json:"data"`
			Total  int            `json:"total"`
			Limit  int            `json:"limit"`
			Offset int            `json:"offset"`
		}
		if err := c.doGET(ctx, "/manga/"+url.PathEscape(id)+"/feed?"+params.Encode(), &resp); err != nil {
			return nil, err
		}

		for _, raw := range resp.Data {
			ch, ok := parseMangaDexChapter(
				raw.Attributes.Chapter,
				raw.Attributes.Volume,
				raw.Attributes.Title,
				raw.Attributes.TranslatedLanguage,
				raw.Attributes.PublishAt,
				raw.Attributes.CreatedAt,
			)
			if ok {
				chapters = append(chapters, ch)
			}
		}

		offset += len(resp.Data)
		if len(resp.Data) == 0 || offset >= resp.Total {
			break
		}
	}

	return chapters, nil
}

func parseMangaDexChapter(chStr, volStr, title, translatedLang, publishAt, createdAt string) (CanonicalChapter, bool) {
	kind, num, display, ok := parseMangaDexChapterNumber(chStr)
	if !ok {
		return CanonicalChapter{}, false
	}

	volNum, volDisplay := parseMangaDexVolume(volStr)
	releasedAt := parseFirstRFC3339(publishAt, createdAt)
	lang := ""
	if strings.TrimSpace(translatedLang) != "" {
		lang = domain.NormalizeLanguage(translatedLang)
	}

	// Only keep English chapter titles so non-English fan uploads (e.g. Polish/Russian) never
	// pollute canonical chapter titles when English chapters are untitled or absent on MangaDex.
	cleanTitle := ""
	if lang == "" || strings.EqualFold(lang, "en") {
		cleanTitle = strings.TrimSpace(title)
	}

	return CanonicalChapter{
		Kind:          kind,
		NumberNumeric: num,
		NumberDisplay: display,
		VolumeNumber:  volNum,
		VolumeDisplay: volDisplay,
		Title:         cleanTitle,
		Language:      lang,
		ReleasedAt:    releasedAt,
		Source:        domain.MetadataSourceMangaDex,
	}, true
}

func parseMangaDexChapterNumber(chStr string) (domain.ChapterKind, float64, string, bool) {
	trimmed := strings.TrimSpace(chStr)
	if trimmed == "" {
		return domain.ChapterKindOneshot, 0, "Oneshot", true
	}

	if parsed, err := strconv.ParseFloat(trimmed, 64); err == nil {
		return domain.ChapterKindMain, parsed, domain.FormatChapterNumber(parsed), true
	}

	label, err := domain.ParseChapterLabel(trimmed, 0)
	if err != nil {
		return "", 0, "", false
	}

	return label.Kind, label.NumberNumeric, label.NumberDisplay, true
}

func parseMangaDexVolume(volStr string) (*float64, string) {
	trimmed := strings.TrimSpace(volStr)
	if trimmed == "" {
		return nil, ""
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || parsed < 0 {
		return nil, ""
	}

	return &parsed, domain.FormatChapterNumber(parsed)
}

func parseFirstRFC3339(timestamps ...string) *time.Time {
	for _, ts := range timestamps {
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(ts)); err == nil {
			utc := parsed.UTC()
			return &utc
		}
	}

	return nil
}

func (c *MangaDexClient) doGET(ctx context.Context, endpointPath string, dst any) error {
	if err := c.limiter.Wait(ctx); err != nil {
		return fmt.Errorf("mangadex rate limit wait: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+endpointPath, http.NoBody)
	if err != nil {
		return fmt.Errorf("build mangadex request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", domain.BotUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("call mangadex api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: mangadex resource not found", domain.ErrNotFound)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mangadex unexpected status %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMangaDexBodyBytes))
	if err != nil {
		return fmt.Errorf("read mangadex response: %w", err)
	}

	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("decode mangadex response: %w", err)
	}

	return nil
}

func (item mdMangaItem) toDomain(uploadsURL string) MangaDexManga {
	out := MangaDexManga{
		ID:           item.ID,
		TitleEnglish: pickLocalized(item.Attributes.Title, "en"),
		TitleRomaji:  pickLocalized(item.Attributes.Title, "ja-ro", "ko-ro", "zh-ro"),
		TitleNative:  pickLocalized(item.Attributes.Title, "ja", "ko", "zh", "zh-hk"),
		Description:  SanitizeSynopsisHTML(pickLocalized(item.Attributes.Description, "en")),
		OriginalLang: strings.ToLower(strings.TrimSpace(item.Attributes.OriginalLang)),
		Status:       mapMangaDexStatus(item.Attributes.Status),
		StartYear:    item.Attributes.Year,
		IsAdult:      item.Attributes.ContentRating == "erotica" || item.Attributes.ContentRating == "pornographic",
		LastChapter:  strings.TrimSpace(item.Attributes.LastChapter),
		LastVolume:   strings.TrimSpace(item.Attributes.LastVolume),
	}

	if out.TitleEnglish == "" {
		out.TitleEnglish = pickFirstNonEmpty(item.Attributes.Title)
	}

	out.AniListID = parsePositiveIntPtr(item.Attributes.Links["al"])
	out.MALID = parsePositiveIntPtr(item.Attributes.Links["mal"])
	out.AltTitles = collectMangaDexAltTitles(item.Attributes.AltTitles)
	out.Genres = collectMangaDexGenres(item)
	item.applyRelationships(&out, uploadsURL)

	return out
}

func parsePositiveIntPtr(raw string) *int {
	if id, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && id > 0 {
		return &id
	}

	return nil
}

func collectMangaDexAltTitles(altMaps []map[string]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, altMap := range altMaps {
		for _, val := range altMap {
			trimmed := strings.TrimSpace(val)
			if trimmed == "" {
				continue
			}
			key := strings.ToLower(trimmed)
			if _, ok := seen[key]; !ok {
				seen[key] = struct{}{}
				out = append(out, trimmed)
			}
		}
	}

	return out
}

func collectMangaDexGenres(item mdMangaItem) []string {
	var genres []string
	for _, tag := range item.Attributes.Tags {
		if name := strings.TrimSpace(tag.Attributes.Name["en"]); name != "" && tag.Attributes.Group == "genre" {
			genres = append(genres, name)
		}
	}

	return genres
}

func (item mdMangaItem) applyRelationships(out *MangaDexManga, uploadsURL string) {
	for _, rel := range item.Relationships {
		switch rel.Type {
		case "author":
			if name := strings.TrimSpace(rel.Attributes.Name); name != "" {
				out.Authors = append(out.Authors, name)
			}
		case "artist":
			if name := strings.TrimSpace(rel.Attributes.Name); name != "" {
				out.Artists = append(out.Artists, name)
			}
		case "cover_art":
			if fn := strings.TrimSpace(rel.Attributes.FileName); fn != "" && out.CoverURL == "" {
				out.CoverURL = fmt.Sprintf("%s/covers/%s/%s.512.jpg", strings.TrimRight(uploadsURL, "/"), item.ID, fn)
			}
		}
	}
}

func mapMangaDexStatus(raw string) domain.PublicationStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed":
		return domain.PublicationStatusFinished
	case "hiatus":
		return domain.PublicationStatusHiatus
	case "cancelled":
		return domain.PublicationStatusCancelled
	default:
		return domain.PublicationStatusReleasing
	}
}

func pickLocalized(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(m[k]); v != "" {
			return v
		}
	}

	return ""
}

func pickFirstNonEmpty(m map[string]string) string {
	for _, v := range m {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}

	return ""
}
