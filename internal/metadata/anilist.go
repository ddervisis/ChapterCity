package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	defaultAniListEndpoint = "https://graphql.anilist.co"
	maxAniListBodyBytes    = 2 << 20
)

// AniListMedia holds canonical fields returned by AniList GraphQL.
type AniListMedia struct {
	ID              int
	IDMal           *int
	TitleEnglish    string
	TitleRomaji     string
	TitleNative     string
	Synonyms        []string
	CountryOfOrigin string
	Status          string
	DescriptionHTML string
	CoverURL        string
	StartYear       *int
	StartDate       string
	IsAdult         bool
	Genres          []string
	Authors         []string
	Artists         []string
	Themes          []string
	FormatTags      []string
	ExternalLinks   []domain.ExternalLink
	AverageScore    *int
	Chapters        *int
	Volumes         *int
}

// CanonicalTitle picks English when present, falling back to Romaji then Native.
func (m AniListMedia) CanonicalTitle() string {
	for _, candidate := range []string{m.TitleEnglish, m.TitleRomaji, m.TitleNative} {
		if t := strings.TrimSpace(candidate); t != "" {
			return t
		}
	}

	return fmt.Sprintf("AniList #%d", m.ID)
}

// PublicationStatus maps AniList status to domain.PublicationStatus.
func (m AniListMedia) PublicationStatus() domain.PublicationStatus {
	switch strings.ToUpper(strings.TrimSpace(m.Status)) {
	case "FINISHED":
		return domain.PublicationStatusFinished
	case "HIATUS":
		return domain.PublicationStatusHiatus
	case "CANCELLED":
		return domain.PublicationStatusCancelled
	case "NOT_YET_RELEASED":
		return domain.PublicationStatusNotYetReleased
	default:
		return domain.PublicationStatusReleasing
	}
}

// AniListClient queries AniList's GraphQL API with polite rate limiting and opt-in NSFW filtering.
type AniListClient struct {
	endpoint   string
	httpClient *http.Client
	limiter    *rate.Limiter
}

// NewAniListClient constructs an AniList GraphQL client.
func NewAniListClient(endpoint string, rpm int, httpClient *http.Client) *AniListClient {
	if strings.TrimSpace(endpoint) == "" {
		endpoint = defaultAniListEndpoint
	}
	if rpm <= 0 {
		rpm = 60
	}
	if httpClient == nil {
		httpClient = netutil.NewPublicHTTPClient(15 * time.Second)
	}

	return &AniListClient{
		endpoint:   endpoint,
		httpClient: httpClient,
		limiter:    rate.NewLimiter(rate.Every(time.Minute/time.Duration(rpm)), 5),
	}
}

const aniListBaseFields = `
	id
	idMal
	title { english romaji native }
	synonyms
	countryOfOrigin
	status
	description(asHtml: true)
	coverImage { extraLarge large }
	startDate { year month day }
	isAdult
	genres
	averageScore
	meanScore
	chapters
	volumes
	staff(perPage: 10) {
		edges {
			role
			node { name { full native } }
		}
	}
`

const aniListDetailFields = `
	tags {
		name
		category
		rank
		isMediaSpoiler
		isGeneralSpoiler
		isAdult
	}
	externalLinks { site url type }
`

const (
	aniListFetchByIDQuery = `query ($id: Int!) {
		Media(id: $id, type: MANGA) {` + aniListBaseFields + aniListDetailFields + `}
	}`
	aniListSearchSFWQuery = `query ($search: String!, $perPage: Int!) {
		Page(page: 1, perPage: $perPage) {
			media(search: $search, type: MANGA, isAdult: false) {` + aniListBaseFields + `}
		}
	}`
	aniListSearchAllQuery = `query ($search: String!, $perPage: Int!) {
		Page(page: 1, perPage: $perPage) {
			media(search: $search, type: MANGA) {` + aniListBaseFields + `}
		}
	}`
)

type aniListRawMedia struct {
	ID    int  `json:"id"`
	IDMal *int `json:"idMal"`
	Title struct {
		English string `json:"english"`
		Romaji  string `json:"romaji"`
		Native  string `json:"native"`
	} `json:"title"`
	Synonyms        []string `json:"synonyms"`
	CountryOfOrigin string   `json:"countryOfOrigin"`
	Status          string   `json:"status"`
	Description     string   `json:"description"`
	CoverImage      struct {
		ExtraLarge string `json:"extraLarge"`
		Large      string `json:"large"`
	} `json:"coverImage"`
	StartDate struct {
		Year  *int `json:"year"`
		Month *int `json:"month"`
		Day   *int `json:"day"`
	} `json:"startDate"`
	IsAdult      bool     `json:"isAdult"`
	Genres       []string `json:"genres"`
	AverageScore *int     `json:"averageScore"`
	MeanScore    *int     `json:"meanScore"`
	Chapters     *int     `json:"chapters"`
	Volumes      *int     `json:"volumes"`
	Staff        struct {
		Edges []struct {
			Role string `json:"role"`
			Node struct {
				Name struct {
					Full   string `json:"full"`
					Native string `json:"native"`
				} `json:"name"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"staff"`
	Tags []struct {
		Name             string `json:"name"`
		Category         string `json:"category"`
		Rank             int    `json:"rank"`
		IsMediaSpoiler   bool   `json:"isMediaSpoiler"`
		IsGeneralSpoiler bool   `json:"isGeneralSpoiler"`
		IsAdult          bool   `json:"isAdult"`
	} `json:"tags"`
	ExternalLinks []struct {
		Site string `json:"site"`
		URL  string `json:"url"`
		Type string `json:"type"`
	} `json:"externalLinks"`
}

// FetchByID retrieves full AniList metadata for a MANGA entry.
func (c *AniListClient) FetchByID(ctx context.Context, id int, allowNSFW bool) (*AniListMedia, error) {
	if id <= 0 {
		return nil, fmt.Errorf("%w: anilist id must be positive", domain.ErrInvalidInput)
	}

	var resp struct {
		Data struct {
			Media *aniListRawMedia `json:"Media"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Status  int    `json:"status"`
		} `json:"errors"`
	}

	if err := c.doQuery(ctx, aniListFetchByIDQuery, map[string]any{"id": id}, &resp); err != nil {
		return nil, err
	}

	if len(resp.Errors) > 0 {
		if resp.Errors[0].Status == http.StatusNotFound {
			return nil, fmt.Errorf("%w: anilist id %d", domain.ErrNotFound, id)
		}

		return nil, fmt.Errorf("anilist graphql error: %s", resp.Errors[0].Message)
	}

	if resp.Data.Media == nil || resp.Data.Media.ID == 0 {
		return nil, fmt.Errorf("%w: anilist id %d", domain.ErrNotFound, id)
	}

	m := resp.Data.Media.toDomain(allowNSFW)
	if m.IsAdult && !allowNSFW {
		return nil, fmt.Errorf("%w: adult content is disabled in settings", domain.ErrForbidden)
	}

	return &m, nil
}

// Search searches AniList MANGA titles respecting opt-in NSFW filtering.
func (c *AniListClient) Search(ctx context.Context, query string, opts SearchOptions) ([]AniListMedia, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("%w: empty search query", domain.ErrInvalidInput)
	}

	limit := opts.Limit
	if limit <= 0 || limit > 20 {
		limit = 10
	}

	gql := aniListSearchSFWQuery
	if opts.AllowNSFW {
		gql = aniListSearchAllQuery
	}

	var resp struct {
		Data struct {
			Page struct {
				Media []aniListRawMedia `json:"media"`
			} `json:"Page"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}

	if err := c.doQuery(ctx, gql, map[string]any{"search": q, "perPage": limit}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Errors) > 0 {
		return nil, fmt.Errorf("anilist search error: %s", resp.Errors[0].Message)
	}

	out := make([]AniListMedia, 0, len(resp.Data.Page.Media))
	for _, raw := range resp.Data.Page.Media {
		item := raw.toDomain(opts.AllowNSFW)
		if item.IsAdult && !opts.AllowNSFW {
			continue
		}
		out = append(out, item)
	}

	return out, nil
}

func (c *AniListClient) doQuery(ctx context.Context, query string, vars map[string]any, dst any) error {
	if err := c.limiter.Wait(ctx); err != nil {
		return fmt.Errorf("anilist rate limit wait: %w", err)
	}

	body, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": vars,
	})
	if err != nil {
		return fmt.Errorf("marshal anilist query: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build anilist request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", domain.BotUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("call anilist api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests {
		return errors.New("anilist rate limited (HTTP 429)")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("anilist unexpected status %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAniListBodyBytes))
	if err != nil {
		return fmt.Errorf("read anilist response: %w", err)
	}

	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("decode anilist response: %w", err)
	}

	return nil
}

func (r aniListRawMedia) toDomain(allowNSFW bool) AniListMedia {
	cover := strings.TrimSpace(r.CoverImage.ExtraLarge)
	if cover == "" {
		cover = strings.TrimSpace(r.CoverImage.Large)
	}

	score := r.AverageScore
	if score == nil || *score <= 0 {
		score = r.MeanScore
	}

	authors, artists := extractAniListStaff(r)
	themes, formatTags := extractAniListTags(r, allowNSFW)
	links := extractAniListLinks(r)

	return AniListMedia{
		ID:              r.ID,
		IDMal:           r.IDMal,
		TitleEnglish:    strings.TrimSpace(r.Title.English),
		TitleRomaji:     strings.TrimSpace(r.Title.Romaji),
		TitleNative:     strings.TrimSpace(r.Title.Native),
		Synonyms:        r.Synonyms,
		CountryOfOrigin: strings.ToUpper(strings.TrimSpace(r.CountryOfOrigin)),
		Status:          r.Status,
		DescriptionHTML: SanitizeSynopsisHTML(r.Description),
		CoverURL:        cover,
		StartYear:       r.StartDate.Year,
		StartDate:       formatFuzzyDate(r.StartDate.Year, r.StartDate.Month, r.StartDate.Day),
		IsAdult:         r.IsAdult,
		Genres:          r.Genres,
		Authors:         authors,
		Artists:         artists,
		Themes:          themes,
		FormatTags:      formatTags,
		ExternalLinks:   links,
		AverageScore:    score,
		Chapters:        r.Chapters,
		Volumes:         r.Volumes,
	}
}

func extractAniListStaff(r aniListRawMedia) (authors, artists []string) {
	seenAuthor := make(map[string]struct{})
	seenArtist := make(map[string]struct{})

	for _, edge := range r.Staff.Edges {
		name := strings.TrimSpace(edge.Node.Name.Full)
		if name == "" {
			name = strings.TrimSpace(edge.Node.Name.Native)
		}
		if name == "" {
			continue
		}

		role := strings.ToLower(strings.TrimSpace(edge.Role))
		isAuthor := strings.Contains(role, "story") || strings.Contains(role, "original") || strings.Contains(role, "author") || strings.Contains(role, "scenario")
		isArtist := strings.Contains(role, "art") || strings.Contains(role, "illustrat") || strings.Contains(role, "character design")

		if isAuthor {
			authors = appendUniqueFolded(authors, seenAuthor, name)
		}
		if isArtist {
			artists = appendUniqueFolded(artists, seenArtist, name)
		}
	}

	return authors, artists
}

func extractAniListTags(r aniListRawMedia, allowNSFW bool) (themes, formatTags []string) {
	const maxThemes = 12
	seenTheme := make(map[string]struct{})
	seenFormat := make(map[string]struct{})

	for _, tag := range r.Tags {
		name := strings.TrimSpace(tag.Name)
		if name == "" || tag.IsMediaSpoiler || tag.IsGeneralSpoiler || (tag.IsAdult && !allowNSFW) {
			continue
		}

		if strings.EqualFold(strings.TrimSpace(tag.Category), "Technical") || isFormatTagName(name) {
			if tag.Rank >= 40 {
				formatTags = appendUniqueFolded(formatTags, seenFormat, name)
			}
			continue
		}

		if tag.Rank >= 55 && len(themes) < maxThemes {
			themes = appendUniqueFolded(themes, seenTheme, name)
		}
	}

	return themes, formatTags
}

func appendUniqueFolded(dst []string, seen map[string]struct{}, name string) []string {
	key := strings.ToLower(name)
	if _, ok := seen[key]; ok {
		return dst
	}
	seen[key] = struct{}{}

	return append(dst, name)
}

func isFormatTagName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "full color", "long strip", "web comic", "adaptation", "4-koma", "anthology", "award winning", "one-shot", "official colored", "doujinshi":
		return true
	default:
		return false
	}
}

func extractAniListLinks(r aniListRawMedia) []domain.ExternalLink {
	seen := make(map[string]struct{})
	out := make([]domain.ExternalLink, 0, len(r.ExternalLinks))

	for _, link := range r.ExternalLinks {
		site := strings.TrimSpace(link.Site)
		rawURL := strings.TrimSpace(link.URL)
		if site == "" || domain.ValidateHTTPURL(rawURL) != nil {
			continue
		}
		if _, dup := seen[rawURL]; dup {
			continue
		}
		seen[rawURL] = struct{}{}
		out = append(out, domain.ExternalLink{
			Site: site,
			URL:  rawURL,
			Type: strings.ToUpper(strings.TrimSpace(link.Type)),
		})
	}

	return out
}

func formatFuzzyDate(year, month, day *int) string {
	if year == nil || *year <= 0 {
		return ""
	}
	if month != nil && *month >= 1 && *month <= 12 {
		if day != nil && *day >= 1 && *day <= 31 {
			return fmt.Sprintf("%04d-%02d-%02d", *year, *month, *day)
		}
		return fmt.Sprintf("%04d-%02d", *year, *month)
	}

	return strconv.Itoa(*year)
}
