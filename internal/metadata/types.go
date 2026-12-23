// Package metadata aggregates canonical manga/manhwa/manhua metadata and chapter lists
// across AniList, MangaDex, and MangaUpdates without importing internal/ent or internal/web.
package metadata

import (
	"context"
	"html"
	"regexp"
	"strings"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

// SearchOptions configures a unified multi-source metadata search.
type SearchOptions struct {
	AllowNSFW bool
	Limit     int
}

// SearchResult is a merged, deduplicated candidate returned across AniList, MangaDex, and MangaUpdates.
type SearchResult struct {
	AniListID       *int
	MangaDexID      string
	MangaUpdatesID  *int64
	MALID           *int
	TitleCanonical  string
	TitleEnglish    string
	TitleRomaji     string
	TitleNative     string
	Synonyms        []string
	MediaType       domain.MediaType
	Status          domain.PublicationStatus
	StartYear       *int
	StartDate       string
	IsAdult         bool
	CoverURL        string
	DescriptionHTML string
	Genres          []string
	Authors         []string
	Artists         []string
	AniListScore    *int
	LatestChapter   string
	Sources         []string // e.g. ["anilist", "mangadex", "mangaupdates"]
}

// CanonicalChapter represents one deduplicated canonical chapter entry merged across metadata sources.
type CanonicalChapter struct {
	Kind          domain.ChapterKind
	NumberNumeric float64
	NumberDisplay string
	VolumeNumber  *float64
	VolumeDisplay string
	Title         string
	Language      string
	ReleasedAt    *time.Time
	Source        domain.MetadataSource
}

// CanonicalVolume represents one canonical volume grouping inferred from metadata.
type CanonicalVolume struct {
	VolumeNumber  float64
	VolumeDisplay string
	Title         string
	ReleaseDate   *time.Time
}

// ResolvedSeries holds full merged series metadata plus its deduplicated canonical volumes and chapters.
type ResolvedSeries struct {
	AniListID      *int
	MangaDexID     string
	MangaUpdatesID *int64
	MALID          *int
	TitleCanonical string
	TitleEnglish   string
	TitleRomaji    string
	TitleNative    string
	Aliases        []AliasEntry
	MediaType      domain.MediaType
	ReadingMode    domain.ReadingMode
	Status         domain.PublicationStatus
	IsAdult        bool
	SynopsisHTML   string
	CoverURL       string
	StartYear      *int
	StartDate      string
	Genres         []string
	ExtraMeta      domain.SeriesExtraMeta
	Volumes        []CanonicalVolume
	Chapters       []CanonicalChapter
}

// AliasEntry associates an alternative title with its metadata origin.
type AliasEntry struct {
	Alias  string
	Source string // "anilist" | "mangadex" | "mangaupdates"
}

// ResolveRequest identifies a series to fetch and merge across metadata providers.
type ResolveRequest struct {
	AniListID      *int
	MangaDexID     string
	MangaUpdatesID *int64
	TitleHint      string
	AllowNSFW      bool
}

// Service defines the unified multi-metadata search and resolution contract consumed by internal/library.
type Service interface {
	Search(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error)
	ResolveSeries(ctx context.Context, req ResolveRequest) (*ResolvedSeries, error)
}

var (
	htmlTagRE       = regexp.MustCompile(`(?is)<[^>]*>`)
	brTagRE         = regexp.MustCompile(`(?i)<br\s*/?>`)
	pCloseTagRE     = regexp.MustCompile(`(?i)</p>`)
	multiNewlineRE  = regexp.MustCompile(`\n{3,}`)
	sourceNoteTagRE = regexp.MustCompile(`(?i)\(source:[^)]*\)`)
)

// SanitizeSynopsisHTML converts upstream synopsis HTML/markup into safe, clean plain paragraphs
// with zero raw HTML injection risk.
func SanitizeSynopsisHTML(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}

	s = brTagRE.ReplaceAllString(s, "\n")
	s = pCloseTagRE.ReplaceAllString(s, "\n\n")
	s = htmlTagRE.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = sourceNoteTagRE.ReplaceAllString(s, "")
	s = multiNewlineRE.ReplaceAllString(s, "\n\n")

	return strings.TrimSpace(s)
}
