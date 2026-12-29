package metadata

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

var _ Service = (*Aggregator)(nil)

// Aggregator unifies AniList, MangaDex, and MangaUpdates search results and builds
// deduplicated canonical chapter & volume lists.
type Aggregator struct {
	anilist *AniListClient
	md      *MangaDexClient
	mu      *MangaUpdatesClient
	logger  *slog.Logger
}

// NewAggregator creates a unified metadata Aggregator over AniList, MangaDex, and MangaUpdates.
func NewAggregator(anilist *AniListClient, md *MangaDexClient, mu *MangaUpdatesClient, logger *slog.Logger) *Aggregator {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Aggregator{
		anilist: anilist,
		md:      md,
		mu:      mu,
		logger:  logger,
	}
}

// Search fans out across AniList, MangaDex, and MangaUpdates concurrently and merges duplicate hits.
// If one upstream is temporarily unavailable, remaining sources still return results cleanly.
func (a *Aggregator) Search(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("%w: search query cannot be empty", domain.ErrInvalidInput)
	}
	if opts.Limit <= 0 || opts.Limit > 20 {
		opts.Limit = 10
	}

	alItems, mdItems, muItems, allErr := a.fanOutSearch(ctx, q, opts)
	if allErr != nil {
		return nil, allErr
	}

	return mergeSearchResults(alItems, mdItems, muItems, opts.Limit), nil
}

func (a *Aggregator) fanOutSearch(ctx context.Context, q string, opts SearchOptions) ([]AniListMedia, []MangaDexManga, []MangaUpdatesSeries, error) {
	var (
		alItems []AniListMedia
		mdItems []MangaDexManga
		muItems []MangaUpdatesSeries
		alErr   error
		mdErr   error
		muErr   error
		wg      sync.WaitGroup
	)

	if a.anilist != nil {
		wg.Go(func() { alItems, alErr = a.anilist.Search(ctx, q, opts) })
	}
	if a.md != nil {
		wg.Go(func() { mdItems, mdErr = a.md.Search(ctx, q, opts) })
	}
	if a.mu != nil {
		wg.Go(func() { muItems, muErr = a.mu.Search(ctx, q, opts) })
	}
	wg.Wait()

	a.logSearchErr("anilist", alErr)
	a.logSearchErr("mangadex", mdErr)
	a.logSearchErr("mangaupdates", muErr)

	if len(alItems) == 0 && len(mdItems) == 0 && len(muItems) == 0 && alErr != nil && mdErr != nil && muErr != nil {
		return nil, nil, nil, fmt.Errorf("all metadata sources failed: anilist=%w", alErr)
	}

	return alItems, mdItems, muItems, nil
}

func (a *Aggregator) logSearchErr(source string, err error) {
	if err != nil {
		a.logger.Warn("metadata search failed", slog.String("source", source), slog.String("error", err.Error()))
	}
}

// ResolveSeries fetches rich metadata from AniList, MangaDex, and MangaUpdates, then merges
// their canonical chapter lists (MangaDex -> MangaUpdates) deduplicated by (kind, number_numeric).
func (a *Aggregator) ResolveSeries(ctx context.Context, req ResolveRequest) (*ResolvedSeries, error) {
	alMedia, mdManga, muSeries := a.fetchExplicitSources(ctx, req)
	alMedia, mdManga, muSeries = a.crossLinkSources(ctx, req, alMedia, mdManga, muSeries)

	if alMedia == nil && mdManga == nil && muSeries == nil {
		return nil, fmt.Errorf("%w: could not resolve series metadata from any source", domain.ErrNotFound)
	}

	mdChapters := a.fetchMangaDexChapters(ctx, mdManga, req.AllowNSFW)
	muDates := a.fetchMangaUpdatesReleaseDates(ctx, muSeries)

	mergedChapters := BuildCanonicalChapterList(alMedia, mdManga, muSeries, muDates, mdChapters)
	volumes := buildCanonicalVolumes(alMedia, mdManga, muSeries, mergedChapters)

	return buildResolvedSeries(alMedia, mdManga, muSeries, volumes, mergedChapters), nil
}

func (a *Aggregator) fetchExplicitSources(ctx context.Context, req ResolveRequest) (*AniListMedia, *MangaDexManga, *MangaUpdatesSeries) {
	var (
		alMedia  *AniListMedia
		mdManga  *MangaDexManga
		muSeries *MangaUpdatesSeries
		err      error
	)

	if req.AniListID != nil && *req.AniListID > 0 && a.anilist != nil {
		alMedia, err = a.anilist.FetchByID(ctx, *req.AniListID, req.AllowNSFW)
		a.logSearchErr("anilist", err)
	}
	if strings.TrimSpace(req.MangaDexID) != "" && a.md != nil {
		mdManga, err = a.md.FetchByID(ctx, req.MangaDexID)
		a.logSearchErr("mangadex", err)
	}
	if req.MangaUpdatesID != nil && *req.MangaUpdatesID > 0 && a.mu != nil {
		muSeries, err = a.mu.FetchByID(ctx, *req.MangaUpdatesID)
		a.logSearchErr("mangaupdates", err)
	}

	return alMedia, mdManga, muSeries
}

func (a *Aggregator) crossLinkSources(
	ctx context.Context,
	req ResolveRequest,
	alMedia *AniListMedia,
	mdManga *MangaDexManga,
	muSeries *MangaUpdatesSeries,
) (*AniListMedia, *MangaDexManga, *MangaUpdatesSeries) {
	lookupTitle := pickLookupTitle(req.TitleHint, alMedia, mdManga, muSeries)
	if lookupTitle != "" {
		if mdManga == nil && a.md != nil {
			mdManga = a.findBestMangaDexMatch(ctx, lookupTitle, req.AniListID, req.AllowNSFW)
		}
		if muSeries == nil && a.mu != nil {
			muSeries = a.findBestMangaUpdatesMatch(ctx, lookupTitle, req.AllowNSFW)
		}
	}

	// Cross-link AniList after MangaDex match so MangaUpdates-only adds also enrich from AniList.
	if alMedia == nil && mdManga != nil && mdManga.AniListID != nil && a.anilist != nil {
		alMedia, _ = a.anilist.FetchByID(ctx, *mdManga.AniListID, req.AllowNSFW)
	}

	return alMedia, mdManga, muSeries
}

func pickLookupTitle(hint string, al *AniListMedia, md *MangaDexManga, mu *MangaUpdatesSeries) string {
	if t := strings.TrimSpace(hint); t != "" {
		return t
	}
	if al != nil {
		return al.CanonicalTitle()
	}
	if md != nil {
		return md.CanonicalTitle()
	}
	if mu != nil {
		return mu.Title
	}

	return ""
}

func (a *Aggregator) fetchMangaDexChapters(ctx context.Context, mdManga *MangaDexManga, allowNSFW bool) []CanonicalChapter {
	if mdManga == nil || a.md == nil {
		return nil
	}

	chapters, err := a.md.FetchChapters(ctx, mdManga.ID, allowNSFW)
	a.logSearchErr("mangadex-feed", err)

	return chapters
}

func (a *Aggregator) fetchMangaUpdatesReleaseDates(ctx context.Context, muSeries *MangaUpdatesSeries) map[float64]time.Time {
	if muSeries == nil || a.mu == nil {
		return nil
	}

	dates, err := a.mu.FetchReleaseDatesWithOffsets(ctx, muSeries.Title, muSeries.ID, muSeries.SeasonOffsets)
	a.logSearchErr("mangaupdates-releases", err)

	return dates
}

// BuildCanonicalChapterList constructs a contiguous 1..N main chapter skeleton from authoritative
// counts (AniList.Chapters, MangaUpdates effective latest & translated releases, MangaDex.LastChapter,
// and max feed chapter, falling back to MangaUpdates origin status count when no translated count exists)
// enriched with MangaUpdates scanlator dates and MangaDex titles/volume assignments/decimal specials.
func BuildCanonicalChapterList(
	al *AniListMedia,
	md *MangaDexManga,
	mu *MangaUpdatesSeries,
	muDates map[float64]time.Time,
	mdChapters []CanonicalChapter,
) []CanonicalChapter {
	maxCh := computeAuthoritativeChapterCount(al, md, mu, muDates, mdChapters)
	base := synthesizeContiguousChapters(maxCh, muDates)

	// Merge MangaDex enrichment first so titles/volumes/release dates and .5/specials enrich 1..N without leaving holes.
	return MergeCanonicalChapters(mdChapters, base)
}

func computeAuthoritativeChapterCount(
	al *AniListMedia,
	md *MangaDexManga,
	mu *MangaUpdatesSeries,
	muDates map[float64]time.Time,
	mdChapters []CanonicalChapter,
) int {
	n := 0
	if al != nil && al.Chapters != nil && *al.Chapters > n {
		n = *al.Chapters
	}
	if mu != nil {
		n = max(n, mu.EffectiveLatestChapter())
	}
	n = max(n, maxReleaseDateChapter(muDates))
	if md != nil {
		n = max(n, parseFloorPositiveInt(md.LastChapter))
	}
	for _, ch := range mdChapters {
		if ch.Kind == domain.ChapterKindMain {
			n = max(n, int(math.Floor(ch.NumberNumeric)))
		}
	}
	if n == 0 && mu != nil && mu.OriginChapters > 0 {
		n = mu.OriginChapters
	}

	return min(n, maxSynthesizedMUChapters)
}

func synthesizeContiguousChapters(count int, releaseDates map[float64]time.Time) []CanonicalChapter {
	if count <= 0 {
		return nil
	}

	out := make([]CanonicalChapter, 0, count)
	for i := 1; i <= count; i++ {
		num := float64(i)
		var releasedAt *time.Time
		if ts, ok := releaseDates[num]; ok {
			t := ts
			releasedAt = &t
		}
		out = append(out, CanonicalChapter{
			Kind:          domain.ChapterKindMain,
			NumberNumeric: num,
			NumberDisplay: domain.FormatChapterNumber(num),
			ReleasedAt:    releasedAt,
			Source:        domain.MetadataSourceMangaUpdates,
		})
	}

	return out
}

func parseFloorPositiveInt(raw string) int {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 1 {
		return 0
	}

	return int(math.Floor(v))
}

// MergeCanonicalChapters merges chapter lists in strict authority order (earlier slices take precedence)
// and deduplicates by canonical (chapter_kind, number_numeric), preferring English titles when multiple
// translations exist for the same chapter within the same source.
func MergeCanonicalChapters(lists ...[]CanonicalChapter) []CanonicalChapter {
	type chKey struct {
		kind domain.ChapterKind
		num  float64
	}

	byKey := make(map[chKey]CanonicalChapter)
	for _, list := range lists {
		for _, ch := range list {
			key := chKey{kind: ch.Kind, num: ch.NumberNumeric}
			existing, ok := byKey[key]
			if !ok {
				byKey[key] = ch
				continue
			}

			byKey[key] = mergeChapterEntry(existing, ch)
		}
	}

	out := make([]CanonicalChapter, 0, len(byKey))
	for _, ch := range byKey {
		out = append(out, ch)
	}

	slices.SortFunc(out, func(a, b CanonicalChapter) int {
		if c := cmp.Compare(a.NumberNumeric, b.NumberNumeric); c != 0 {
			return c
		}

		return cmp.Compare(a.Kind, b.Kind)
	})

	return out
}

func mergeChapterEntry(existing, incoming CanonicalChapter) CanonicalChapter {
	preferIncomingTitle := incoming.Title != "" &&
		existing.Source == incoming.Source &&
		strings.EqualFold(incoming.Language, "en") &&
		!strings.EqualFold(existing.Language, "en")

	if existing.Title == "" && incoming.Title != "" {
		existing.Title = incoming.Title
		if existing.Language == "" {
			existing.Language = incoming.Language
		}
	} else if preferIncomingTitle {
		existing.Title = incoming.Title
		existing.Language = incoming.Language
	}

	if existing.VolumeNumber == nil && incoming.VolumeNumber != nil {
		existing.VolumeNumber = incoming.VolumeNumber
		existing.VolumeDisplay = incoming.VolumeDisplay
	}
	if incoming.ReleasedAt != nil && (existing.ReleasedAt == nil || incoming.ReleasedAt.Before(*existing.ReleasedAt)) {
		existing.ReleasedAt = incoming.ReleasedAt
	}

	return existing
}

func (a *Aggregator) findBestMangaDexMatch(ctx context.Context, title string, anilistID *int, allowNSFW bool) *MangaDexManga {
	hits, err := a.md.Search(ctx, title, SearchOptions{AllowNSFW: allowNSFW, Limit: 5})
	if err != nil {
		return nil
	}

	wantNorm := domain.NormalizeTitle(title)
	for i := range hits {
		if anilistID != nil && hits[i].AniListID != nil && *hits[i].AniListID == *anilistID {
			return &hits[i]
		}
	}
	for i := range hits {
		if matchesAnyTitle(wantNorm, hits[i].TitleEnglish, hits[i].TitleRomaji, hits[i].TitleNative, hits[i].AltTitles...) {
			return &hits[i]
		}
	}

	return nil
}

func (a *Aggregator) findBestMangaUpdatesMatch(ctx context.Context, title string, allowNSFW bool) *MangaUpdatesSeries {
	hits, err := a.mu.Search(ctx, title, SearchOptions{AllowNSFW: allowNSFW, Limit: 5})
	if err != nil {
		return nil
	}

	wantNorm := domain.NormalizeTitle(title)
	for i := range hits {
		if matchesAnyTitle(wantNorm, hits[i].Title, "", "", hits[i].Associated...) {
			if full, fErr := a.mu.FetchByID(ctx, hits[i].ID); fErr == nil {
				return full
			}
			return &hits[i]
		}
	}

	return nil
}

func matchesAnyTitle(wantNorm, t1, t2, t3 string, extra ...string) bool {
	if wantNorm == "" {
		return false
	}

	for _, cand := range append([]string{t1, t2, t3}, extra...) {
		if domain.NormalizeTitle(cand) == wantNorm {
			return true
		}
	}

	return false
}

type searchMerger struct {
	results     []SearchResult
	byAniListID map[int]int
	byNormTitle map[string]int
}

func mergeSearchResults(alItems []AniListMedia, mdItems []MangaDexManga, muItems []MangaUpdatesSeries, limit int) []SearchResult {
	m := &searchMerger{
		results:     make([]SearchResult, 0, len(alItems)+len(mdItems)+len(muItems)),
		byAniListID: make(map[int]int),
		byNormTitle: make(map[string]int),
	}

	for _, item := range alItems {
		m.addAniList(item)
	}
	for _, item := range mdItems {
		m.addMangaDex(item)
	}
	for _, item := range muItems {
		m.addMangaUpdates(item)
	}

	if len(m.results) > limit {
		return m.results[:limit]
	}

	return m.results
}

func (m *searchMerger) indexTitles(idx int, titles ...string) {
	for _, t := range titles {
		if n := domain.NormalizeTitle(t); n != "" {
			if _, exists := m.byNormTitle[n]; !exists {
				m.byNormTitle[n] = idx
			}
		}
	}
}

func (m *searchMerger) findByTitles(titles ...string) int {
	for _, t := range titles {
		if n := domain.NormalizeTitle(t); n != "" {
			if idx, ok := m.byNormTitle[n]; ok {
				return idx
			}
		}
	}

	return -1
}

func (m *searchMerger) addAniList(item AniListMedia) {
	id := item.ID
	latest := ""
	if item.Chapters != nil && *item.Chapters > 0 {
		latest = strconv.Itoa(*item.Chapters)
	}
	res := SearchResult{
		AniListID:       &id,
		MALID:           item.IDMal,
		TitleCanonical:  item.CanonicalTitle(),
		TitleEnglish:    item.TitleEnglish,
		TitleRomaji:     item.TitleRomaji,
		TitleNative:     item.TitleNative,
		Synonyms:        item.Synonyms,
		MediaType:       domain.MediaTypeFromCountry(item.CountryOfOrigin),
		Status:          item.PublicationStatus(),
		StartYear:       item.StartYear,
		StartDate:       item.StartDate,
		IsAdult:         item.IsAdult,
		CoverURL:        item.CoverURL,
		DescriptionHTML: item.DescriptionHTML,
		Genres:          item.Genres,
		Authors:         item.Authors,
		Artists:         item.Artists,
		AniListScore:    item.AverageScore,
		LatestChapter:   latest,
		Sources:         []string{"anilist"},
	}

	idx := len(m.results)
	m.results = append(m.results, res)
	m.byAniListID[id] = idx
	m.indexTitles(idx, append([]string{item.TitleEnglish, item.TitleRomaji, item.TitleNative}, item.Synonyms...)...)
}

func (m *searchMerger) addMangaDex(md MangaDexManga) {
	idx := -1
	if md.AniListID != nil {
		if found, ok := m.byAniListID[*md.AniListID]; ok {
			idx = found
		}
	}
	if idx < 0 {
		idx = m.findByTitles(append([]string{md.TitleEnglish, md.TitleRomaji, md.TitleNative}, md.AltTitles...)...)
	}

	if idx >= 0 {
		r := &m.results[idx]
		r.MangaDexID = firstNonEmptyStr(r.MangaDexID, md.ID)
		r.CoverURL = firstNonEmptyStr(r.CoverURL, md.CoverURL)
		r.LatestChapter = firstNonEmptyStr(r.LatestChapter, md.LastChapter)
		r.Sources = appendUnique(r.Sources, "mangadex")
		return
	}

	res := SearchResult{
		AniListID:       md.AniListID,
		MangaDexID:      md.ID,
		MALID:           md.MALID,
		TitleCanonical:  md.CanonicalTitle(),
		TitleEnglish:    md.TitleEnglish,
		TitleRomaji:     md.TitleRomaji,
		TitleNative:     md.TitleNative,
		Synonyms:        md.AltTitles,
		MediaType:       mediaTypeFromOriginalLang(md.OriginalLang),
		Status:          md.Status,
		StartYear:       md.StartYear,
		IsAdult:         md.IsAdult,
		CoverURL:        md.CoverURL,
		DescriptionHTML: md.Description,
		Genres:          md.Genres,
		Authors:         md.Authors,
		Artists:         md.Artists,
		LatestChapter:   md.LastChapter,
		Sources:         []string{"mangadex"},
	}

	newIdx := len(m.results)
	m.results = append(m.results, res)
	m.indexTitles(newIdx, append([]string{md.TitleEnglish, md.TitleRomaji, md.TitleNative}, md.AltTitles...)...)
}

func (m *searchMerger) addMangaUpdates(mu MangaUpdatesSeries) {
	muID := mu.ID
	latest := ""
	if eff := mu.EffectiveLatestChapter(); eff > 0 {
		latest = strconv.Itoa(eff)
	}

	if idx := m.findByTitles(append([]string{mu.Title}, mu.Associated...)...); idx >= 0 {
		r := &m.results[idx]
		if r.MangaUpdatesID == nil {
			r.MangaUpdatesID = &muID
		}
		r.CoverURL = firstNonEmptyStr(r.CoverURL, mu.CoverURL)
		r.LatestChapter = firstNonEmptyStr(r.LatestChapter, latest)
		r.Sources = appendUnique(r.Sources, "mangaupdates")
		return
	}

	res := SearchResult{
		MangaUpdatesID:  &muID,
		TitleCanonical:  mu.Title,
		TitleEnglish:    mu.Title,
		Synonyms:        mu.Associated,
		MediaType:       mu.MediaType(),
		Status:          mu.PublicationStatus(),
		StartYear:       mu.Year,
		IsAdult:         mu.IsAdult,
		CoverURL:        mu.CoverURL,
		DescriptionHTML: mu.Description,
		Genres:          mu.Genres,
		Authors:         mu.Authors,
		Artists:         mu.Artists,
		LatestChapter:   latest,
		Sources:         []string{"mangaupdates"},
	}

	newIdx := len(m.results)
	m.results = append(m.results, res)
	m.indexTitles(newIdx, append([]string{mu.Title}, mu.Associated...)...)
}

func mediaTypeFromOriginalLang(lang string) domain.MediaType {
	switch lang {
	case "ko":
		return domain.MediaTypeManhwa
	case "zh", "zh-hk":
		return domain.MediaTypeManhua
	default:
		return domain.MediaTypeManga
	}
}

func firstNonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}

	return b
}

func appendUnique(slice []string, val string) []string {
	if slices.Contains(slice, val) {
		return slice
	}

	return append(slice, val)
}

func buildCanonicalVolumes(al *AniListMedia, md *MangaDexManga, mu *MangaUpdatesSeries, chapters []CanonicalChapter) []CanonicalVolume {
	volMap := make(map[float64]CanonicalVolume)
	maxVol := computeAuthoritativeVolumeCount(al, md, mu)

	for _, ch := range chapters {
		if ch.VolumeNumber == nil {
			continue
		}
		v := *ch.VolumeNumber
		maxVol = max(maxVol, int(math.Floor(v)))
		volMap[v] = CanonicalVolume{VolumeNumber: v, VolumeDisplay: domain.FormatChapterNumber(v)}
	}

	for i := 1; i <= min(maxVol, 200); i++ {
		v := float64(i)
		if _, ok := volMap[v]; !ok {
			volMap[v] = CanonicalVolume{VolumeNumber: v, VolumeDisplay: domain.FormatChapterNumber(v)}
		}
	}

	out := make([]CanonicalVolume, 0, len(volMap))
	for _, v := range volMap {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b CanonicalVolume) int {
		return cmp.Compare(a.VolumeNumber, b.VolumeNumber)
	})

	return out
}

func computeAuthoritativeVolumeCount(al *AniListMedia, md *MangaDexManga, mu *MangaUpdatesSeries) int {
	n := 0
	if al != nil && al.Volumes != nil {
		n = max(n, *al.Volumes)
	}
	if mu != nil {
		n = max(n, mu.TotalVolumes)
	}
	if md != nil {
		n = max(n, parseFloorPositiveInt(md.LastVolume))
	}

	return n
}

func buildResolvedSeries(al *AniListMedia, md *MangaDexManga, mu *MangaUpdatesSeries, volumes []CanonicalVolume, chapters []CanonicalChapter) *ResolvedSeries {
	out := &ResolvedSeries{
		MediaType:   domain.MediaTypeManga,
		ReadingMode: domain.ReadingModeRTL,
		Status:      domain.PublicationStatusReleasing,
		Volumes:     volumes,
		Chapters:    chapters,
	}

	seenAlias := make(map[string]struct{})
	addAlias := func(alias, source string) {
		trimmed := strings.TrimSpace(alias)
		norm := domain.NormalizeTitle(trimmed)
		if trimmed == "" || norm == "" {
			return
		}
		if _, ok := seenAlias[norm]; ok {
			return
		}
		seenAlias[norm] = struct{}{}
		out.Aliases = append(out.Aliases, AliasEntry{Alias: trimmed, Source: source})
	}

	applyAniListMeta(out, al, addAlias)
	applyMangaDexMeta(out, md, addAlias)
	applyMangaUpdatesMeta(out, mu, addAlias)

	if out.ExtraMeta.TotalVolumes == 0 {
		out.ExtraMeta.TotalVolumes = len(volumes)
	}

	return out
}

func applyAniListMeta(out *ResolvedSeries, al *AniListMedia, addAlias func(string, string)) {
	if al == nil {
		return
	}

	id := al.ID
	out.AniListID = &id
	out.MALID = al.IDMal
	out.TitleCanonical = al.CanonicalTitle()
	out.TitleEnglish = al.TitleEnglish
	out.TitleRomaji = al.TitleRomaji
	out.TitleNative = al.TitleNative
	out.MediaType = domain.MediaTypeFromCountry(al.CountryOfOrigin)
	out.ReadingMode = out.MediaType.DefaultReadingMode()
	out.Status = al.PublicationStatus()
	out.IsAdult = al.IsAdult
	out.SynopsisHTML = al.DescriptionHTML
	out.CoverURL = al.CoverURL
	out.StartYear = al.StartYear
	out.StartDate = al.StartDate
	out.Genres = al.Genres
	out.ExtraMeta.Authors = al.Authors
	out.ExtraMeta.Artists = al.Artists
	out.ExtraMeta.Themes = al.Themes
	out.ExtraMeta.FormatTags = al.FormatTags
	out.ExtraMeta.ExternalLinks = al.ExternalLinks
	out.ExtraMeta.AniListScore = al.AverageScore

	addAlias(al.TitleEnglish, "anilist")
	addAlias(al.TitleRomaji, "anilist")
	addAlias(al.TitleNative, "anilist")
	for _, syn := range al.Synonyms {
		addAlias(syn, "anilist")
	}
}

func applyMangaDexMeta(out *ResolvedSeries, md *MangaDexManga, addAlias func(string, string)) {
	if md == nil {
		return
	}

	out.MangaDexID = md.ID
	if out.MALID == nil {
		out.MALID = md.MALID
	}
	if out.TitleCanonical == "" {
		out.TitleCanonical = md.CanonicalTitle()
		out.TitleEnglish = md.TitleEnglish
		out.TitleRomaji = md.TitleRomaji
		out.TitleNative = md.TitleNative
		out.MediaType = mediaTypeFromOriginalLang(md.OriginalLang)
		out.ReadingMode = out.MediaType.DefaultReadingMode()
		out.Status = md.Status
		out.StartYear = md.StartYear
	}

	fillSharedFallbacks(out, md.Description, md.CoverURL, md.Genres, md.Authors, md.Artists, md.IsAdult, md.LastChapter)
	addAlias(md.TitleEnglish, "mangadex")
	addAlias(md.TitleRomaji, "mangadex")
	addAlias(md.TitleNative, "mangadex")
	for _, alt := range md.AltTitles {
		addAlias(alt, "mangadex")
	}
}

func applyMangaUpdatesMeta(out *ResolvedSeries, mu *MangaUpdatesSeries, addAlias func(string, string)) {
	if mu == nil {
		return
	}

	id := mu.ID
	out.MangaUpdatesID = &id
	if out.TitleCanonical == "" {
		out.TitleCanonical = mu.Title
		out.TitleEnglish = mu.Title
		out.MediaType = mu.MediaType()
		out.ReadingMode = out.MediaType.DefaultReadingMode()
		out.Status = mu.PublicationStatus()
		out.StartYear = mu.Year
	}

	latest := ""
	if eff := mu.EffectiveLatestChapter(); eff > 0 {
		latest = strconv.Itoa(eff)
	}
	fillSharedFallbacks(out, mu.Description, mu.CoverURL, mu.Genres, mu.Authors, mu.Artists, mu.IsAdult, latest)
	if mu.TotalVolumes > 0 {
		out.ExtraMeta.TotalVolumes = mu.TotalVolumes
	}
	if len(mu.SeasonOffsets) > 0 {
		out.ExtraMeta.SeasonOffsets = mu.SeasonOffsets
	}

	addAlias(mu.Title, "mangaupdates")
	for _, a := range mu.Associated {
		addAlias(a, "mangaupdates")
	}
}

func fillSharedFallbacks(out *ResolvedSeries, desc, cover string, genres, authors, artists []string, isAdult bool, latestCh string) {
	out.SynopsisHTML = firstNonEmptyStr(out.SynopsisHTML, desc)
	out.CoverURL = firstNonEmptyStr(out.CoverURL, cover)
	if len(out.Genres) == 0 {
		out.Genres = genres
	}
	if len(out.ExtraMeta.Authors) == 0 {
		out.ExtraMeta.Authors = authors
	}
	if len(out.ExtraMeta.Artists) == 0 {
		out.ExtraMeta.Artists = artists
	}
	if isAdult {
		out.IsAdult = true
	}
	out.ExtraMeta.LatestChapter = firstNonEmptyStr(out.ExtraMeta.LatestChapter, latestCh)
}
