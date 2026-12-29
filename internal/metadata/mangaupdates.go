package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	defaultMangaUpdatesBaseURL = "https://api.mangaupdates.com/v1"
	maxMangaUpdatesBodyBytes   = 2 << 20
	maxSynthesizedMUChapters   = 2500
)

// MangaUpdatesSeries holds series metadata and latest chapter/volume progress from MangaUpdates v1 API.
type MangaUpdatesSeries struct {
	ID            int64
	Title         string
	Associated    []string
	Type          string // Manga, Manhwa, Manhua, Doujinshi, etc.
	Year          *int
	Description   string
	CoverURL      string
	StatusText    string
	Completed     bool
	IsAdult       bool
	LatestChapter int
	TotalVolumes  int
	SeasonOffsets map[int]int
	Genres        []string
	Authors       []string
	Artists       []string
}

// MediaType maps MangaUpdates type to domain.MediaType.
func (s MangaUpdatesSeries) MediaType() domain.MediaType {
	switch strings.ToLower(strings.TrimSpace(s.Type)) {
	case "manhwa":
		return domain.MediaTypeManhwa
	case "manhua":
		return domain.MediaTypeManhua
	case "webtoon":
		return domain.MediaTypeWebtoon
	default:
		return domain.MediaTypeManga
	}
}

// PublicationStatus infers domain.PublicationStatus from MangaUpdates status flags.
func (s MangaUpdatesSeries) PublicationStatus() domain.PublicationStatus {
	if s.Completed {
		return domain.PublicationStatusFinished
	}
	lower := strings.ToLower(s.StatusText)
	switch {
	case strings.Contains(lower, "complete"):
		return domain.PublicationStatusFinished
	case strings.Contains(lower, "hiatus"):
		return domain.PublicationStatusHiatus
	case strings.Contains(lower, "cancel") || strings.Contains(lower, "discontinu"):
		return domain.PublicationStatusCancelled
	default:
		return domain.PublicationStatusReleasing
	}
}

// MangaUpdatesClient queries MangaUpdates v1 REST API for release counts and series metadata.
type MangaUpdatesClient struct {
	baseURL    string
	httpClient *http.Client
	limiter    *rate.Limiter
}

// NewMangaUpdatesClient constructs a polite rate-limited MangaUpdates v1 client.
func NewMangaUpdatesClient(baseURL string, httpClient *http.Client) *MangaUpdatesClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultMangaUpdatesBaseURL
	}
	if httpClient == nil {
		httpClient = netutil.NewPublicHTTPClient(20 * time.Second)
	}

	return &MangaUpdatesClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: httpClient,
		limiter:    rate.NewLimiter(rate.Every(350*time.Millisecond), 3),
	}
}

type muRecord struct {
	SeriesID    int64  `json:"series_id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Year        string `json:"year"`
	Status      string `json:"status"`
	Completed   bool   `json:"completed"`
	LatestCh    int    `json:"latest_chapter"`
	Image       struct {
		URL struct {
			Original string `json:"original"`
			Thumb    string `json:"thumb"`
		} `json:"url"`
	} `json:"image"`
	Genres []struct {
		Genre string `json:"genre"`
	} `json:"genres"`
	Associated []struct {
		Title string `json:"title"`
	} `json:"associated"`
	Authors []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"authors"`
}

// Search queries POST /v1/series/search respecting opt-in NSFW filtering.
func (c *MangaUpdatesClient) Search(ctx context.Context, query string, opts SearchOptions) ([]MangaUpdatesSeries, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("%w: empty search query", domain.ErrInvalidInput)
	}

	limit := opts.Limit
	if limit <= 0 || limit > 20 {
		limit = 10
	}

	payload := map[string]any{
		"search":  q,
		"perpage": limit,
		"page":    1,
	}
	if !opts.AllowNSFW {
		payload["exclude_genre"] = []string{"Hentai", "Adult", "Smut"}
	}

	var resp struct {
		Results []struct {
			Record muRecord `json:"record"`
		} `json:"results"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/series/search", payload, &resp); err != nil {
		return nil, err
	}

	out := make([]MangaUpdatesSeries, 0, len(resp.Results))
	for _, r := range resp.Results {
		item := r.Record.toDomain()
		if item.IsAdult && !opts.AllowNSFW {
			continue
		}
		out = append(out, item)
	}

	return out, nil
}

// FetchByID retrieves detailed series metadata (including latest chapter & status) from GET /v1/series/{id}.
func (c *MangaUpdatesClient) FetchByID(ctx context.Context, seriesID int64) (*MangaUpdatesSeries, error) {
	if seriesID <= 0 {
		return nil, fmt.Errorf("%w: mangaupdates id must be positive", domain.ErrInvalidInput)
	}

	var rec muRecord
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/series/%d", seriesID), nil, &rec); err != nil {
		return nil, err
	}
	if rec.SeriesID == 0 {
		return nil, fmt.Errorf("%w: mangaupdates id %d", domain.ErrNotFound, seriesID)
	}

	item := rec.toDomain()
	return &item, nil
}

// FetchReleaseDates queries POST /v1/releases/search to retrieve scanlator release dates
// keyed by canonical numeric chapter number for series absent from or ahead of MangaDex.
func (c *MangaUpdatesClient) FetchReleaseDates(ctx context.Context, title string, seriesID int64) (map[float64]time.Time, error) {
	q := strings.TrimSpace(title)
	if q == "" {
		return nil, nil
	}

	payload := map[string]any{
		"search":      q,
		"search_type": "series",
		"perpage":     100,
		"page":        1,
	}

	var resp struct {
		Results []struct {
			Record struct {
				Chapter     string `json:"chapter"`
				ReleaseDate string `json:"release_date"`
			} `json:"record"`
			Metadata struct {
				Series struct {
					SeriesID int64 `json:"series_id"`
				} `json:"series"`
			} `json:"metadata"`
		} `json:"results"`
	}

	if err := c.doJSON(ctx, http.MethodPost, "/releases/search", payload, &resp); err != nil {
		return nil, err
	}

	dates := make(map[float64]time.Time)
	for _, item := range resp.Results {
		if seriesID > 0 && item.Metadata.Series.SeriesID > 0 && item.Metadata.Series.SeriesID != seriesID {
			continue
		}
		parsedDate, err := time.Parse("2006-01-02", strings.TrimSpace(item.Record.ReleaseDate))
		if err != nil {
			continue
		}
		parsedCh, err := domain.ParseChapterLabel(item.Record.Chapter, 0)
		if err != nil || parsedCh.Kind != domain.ChapterKindMain {
			continue
		}
		utc := parsedDate.UTC()
		if existing, ok := dates[parsedCh.NumberNumeric]; !ok || utc.Before(existing) {
			dates[parsedCh.NumberNumeric] = utc
		}
	}

	return dates, nil
}

// SynthesizeChapters produces canonical numbered chapter placeholders (1..latest_chapter) from MangaUpdates
// enriched with scanlator release dates when provided.
func (s MangaUpdatesSeries) SynthesizeChapters(releaseDates map[float64]time.Time) []CanonicalChapter {
	if s.LatestChapter <= 0 {
		return nil
	}

	return synthesizeContiguousChapters(min(s.LatestChapter, maxSynthesizedMUChapters), releaseDates)
}

func (c *MangaUpdatesClient) doJSON(ctx context.Context, method, path string, reqBody, dst any) error {
	if err := c.limiter.Wait(ctx); err != nil {
		return fmt.Errorf("mangaupdates rate limit wait: %w", err)
	}

	var bodyReader io.Reader = http.NoBody
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal mangaupdates request: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("build mangaupdates request: %w", err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", domain.BotUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("call mangaupdates api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: mangaupdates resource not found", domain.ErrNotFound)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mangaupdates unexpected status %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMangaUpdatesBodyBytes))
	if err != nil {
		return fmt.Errorf("read mangaupdates response: %w", err)
	}

	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("decode mangaupdates response: %w", err)
	}

	return nil
}

func (r muRecord) toDomain() MangaUpdatesSeries {
	var year *int
	if y, err := strconv.Atoi(strings.TrimSpace(r.Year)); err == nil && y > 1900 && y < 2200 {
		year = &y
	}

	cover := strings.TrimSpace(r.Image.URL.Original)
	if cover == "" {
		cover = strings.TrimSpace(r.Image.URL.Thumb)
	}

	genres := make([]string, 0, len(r.Genres))
	isAdult := false
	for _, g := range r.Genres {
		name := strings.TrimSpace(g.Genre)
		if name == "" {
			continue
		}
		genres = append(genres, name)
		switch strings.ToLower(name) {
		case "hentai", "adult", "smut":
			isAdult = true
		}
	}

	assoc := make([]string, 0, len(r.Associated))
	for _, a := range r.Associated {
		if t := strings.TrimSpace(a.Title); t != "" {
			assoc = append(assoc, t)
		}
	}

	var authors, artists []string
	for _, a := range r.Authors {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			continue
		}
		if strings.EqualFold(a.Type, "Artist") {
			artists = append(artists, name)
		} else {
			authors = append(authors, name)
		}
	}

	return MangaUpdatesSeries{
		ID:            r.SeriesID,
		Title:         strings.TrimSpace(r.Title),
		Associated:    assoc,
		Type:          strings.TrimSpace(r.Type),
		Year:          year,
		Description:   SanitizeSynopsisHTML(r.Description),
		CoverURL:      cover,
		StatusText:    strings.TrimSpace(r.Status),
		Completed:     r.Completed,
		IsAdult:       isAdult,
		LatestChapter: max(0, r.LatestCh),
		TotalVolumes:  parseMUVolumeCount(r.Status),
		SeasonOffsets: parseMUSeasonOffsets(r.Status),
		Genres:        genres,
		Authors:       authors,
		Artists:       artists,
	}
}

var (
	muSeasonLineRE   = regexp.MustCompile(`(?i)^\s*(?:season|s)\s*(\d+)\s*[:\-–—]\s*(.+)$`)
	muRangeStartRE   = regexp.MustCompile(`\(\s*(\d+)\s*[~\-–—]`)
	muChapterCountRE = regexp.MustCompile(`(?i)\b(\d+)\+?\s*(?:chapters?|episodes?|ch\.?|ep\.?)\b`)
)

type muSeasonLine struct {
	num        int
	rangeStart int
	count      int
}

// parseMUSeasonOffsets extracts season -> absolute chapter offset mappings from MangaUpdates
// StatusText blocks such as:
//
//	S1: 206 Chapters (1~206) + Afterword
//	S2: 85+ Chapters + S2 Preview (207~??)
//
// producing {2: 206} so S2 Ep 1 maps to Ch. 207.
func parseMUSeasonOffsets(status string) map[int]int {
	bySeason := collectMUSeasonLines(status)
	if len(bySeason) < 2 {
		return nil
	}
	return computeMUSeasonOffsets(bySeason)
}

func collectMUSeasonLines(status string) map[int]muSeasonLine {
	bySeason := make(map[int]muSeasonLine)
	for rawLine := range strings.SplitSeq(status, "\n") {
		if info, ok := parseSingleMUSeasonLine(rawLine); ok {
			bySeason[info.num] = info
		}
	}
	return bySeason
}

func parseSingleMUSeasonLine(rawLine string) (muSeasonLine, bool) {
	m := muSeasonLineRE.FindStringSubmatch(strings.TrimSpace(rawLine))
	if len(m) < 3 {
		return muSeasonLine{}, false
	}
	sNum, err := strconv.Atoi(m[1])
	if err != nil || sNum < 1 || sNum > 50 {
		return muSeasonLine{}, false
	}
	info := muSeasonLine{num: sNum}
	if rm := muRangeStartRE.FindStringSubmatch(m[2]); len(rm) > 1 {
		if start, sErr := strconv.Atoi(rm[1]); sErr == nil && start > 0 {
			info.rangeStart = start
		}
	}
	if cm := muChapterCountRE.FindStringSubmatch(m[2]); len(cm) > 1 {
		if cnt, cErr := strconv.Atoi(cm[1]); cErr == nil && cnt > 0 {
			info.count = cnt
		}
	}
	return info, true
}

func computeMUSeasonOffsets(bySeason map[int]muSeasonLine) map[int]int {
	seasons := make([]int, 0, len(bySeason))
	for s := range bySeason {
		seasons = append(seasons, s)
	}
	slices.Sort(seasons)

	offsets := make(map[int]int)
	running := 0
	for _, s := range seasons {
		info := bySeason[s]
		if s == 1 {
			if info.count > 0 {
				running = info.count
			}
			continue
		}
		offset := running
		if info.rangeStart > 1 {
			offset = info.rangeStart - 1
		}
		if offset > 0 {
			offsets[s] = offset
			if info.count > 0 {
				running = offset + info.count
			}
		}
	}
	if len(offsets) == 0 {
		return nil
	}
	return offsets
}

func parseMUVolumeCount(status string) int {
	// MangaUpdates status strings typically begin with e.g. "14 Volumes (Ongoing)" or "28 Volumes (Complete)".
	fields := strings.Fields(status)
	for i := 0; i+1 < len(fields); i++ {
		if strings.HasPrefix(strings.ToLower(fields[i+1]), "volume") {
			if n, err := strconv.Atoi(fields[i]); err == nil && n > 0 && n < math.MaxInt16 {
				return n
			}
		}
	}

	return 0
}
