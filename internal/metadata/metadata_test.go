package metadata_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/metadata"
)

const (
	keyTitle        = "title"
	keyStatus       = "status"
	ch1EnglishTitle = "The First Bell"
)

func newMockMetadataServers(t *testing.T) (alSrv, mdSrv, muSrv *httptest.Server) {
	t.Helper()

	alSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		includeAdult := !strings.Contains(body.Query, "isAdult: false")

		media := []map[string]any{
			{
				"id":              100001,
				"idMal":           200001,
				keyTitle:          map[string]string{"english": "Starlight Almanac: Paper Moon", "romaji": "Hoshikage no Kiroku", "native": "星影の記録"},
				"countryOfOrigin": "JP",
				keyStatus:         "RELEASING",
				"description":     "Across the harbor.<br>A new journey begins.",
				"coverImage":      map[string]string{"extraLarge": "https://cdn.example.com/starlight.jpg"},
				"startDate":       map[string]int{"year": 2020, "month": 4, "day": 28},
				"isAdult":         false,
				"genres":          []string{"Adventure", "Fantasy"},
				"averageScore":    88,
			},
		}
		if includeAdult {
			media = append(media, map[string]any{
				"id":              999999,
				keyTitle:          map[string]string{"english": "Adult Sample Title"},
				"countryOfOrigin": "JP",
				keyStatus:         "FINISHED",
				"isAdult":         true,
			})
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"Page": map[string]any{"media": media}},
		})
	}))
	t.Cleanup(alSrv.Close)

	mdSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id": "md-sample-uuid",
					"attributes": map[string]any{
						keyTitle:           map[string]string{"en": "Starlight Almanac: Paper Moon"},
						"links":            map[string]string{"al": "100001"},
						"originalLanguage": "ja",
						"lastChapter":      "130",
						keyStatus:          "ongoing",
						"contentRating":    "safe",
					},
				},
			},
		})
	}))
	t.Cleanup(mdSrv.Close)

	muSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/search" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{
						"record":   map[string]any{"chapter": "3", "release_date": "2024-06-15"},
						"metadata": map[string]any{"series": map[string]any{"series_id": 300001}},
					},
				},
			})
			return
		}
		record := map[string]any{
			"series_id":      300001,
			keyTitle:         "Hoshikage no Kiroku",
			"type":           "Manga",
			"year":           "2020",
			keyStatus:        "13 Volumes (Ongoing)",
			"latest_chapter": 4,
		}
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"record": record}}})
			return
		}
		_ = json.NewEncoder(w).Encode(record)
	}))
	t.Cleanup(muSrv.Close)

	return alSrv, mdSrv, muSrv
}

func TestAggregatorSearchMergesSourcesAndRespectsNSFW(t *testing.T) {
	t.Parallel()

	alSrv, mdSrv, muSrv := newMockMetadataServers(t)
	agg := metadata.NewAggregator(
		metadata.NewAniListClient(alSrv.URL, 120, alSrv.Client()),
		metadata.NewMangaDexClient(mdSrv.URL, mdSrv.Client()),
		metadata.NewMangaUpdatesClient(muSrv.URL, muSrv.Client()),
		nil,
	)

	sfwResults, err := agg.Search(t.Context(), "Starlight", metadata.SearchOptions{AllowNSFW: false, Limit: 10})
	if err != nil {
		t.Fatalf("Search(SFW): %v", err)
	}
	if len(sfwResults) != 1 {
		t.Fatalf("len(sfwResults) = %d, want 1 merged result", len(sfwResults))
	}
	r := sfwResults[0]
	if r.AniListID == nil || *r.AniListID != 100001 || r.MangaDexID != "md-sample-uuid" || r.MangaUpdatesID == nil || *r.MangaUpdatesID != 300001 {
		t.Fatalf("unexpected merged IDs: %+v", r)
	}

	nsfwResults, err := agg.Search(t.Context(), "Starlight", metadata.SearchOptions{AllowNSFW: true, Limit: 10})
	if err != nil {
		t.Fatalf("Search(NSFW): %v", err)
	}
	if len(nsfwResults) != 2 {
		t.Fatalf("len(nsfwResults) = %d, want 2", len(nsfwResults))
	}
}

func TestMergeCanonicalChaptersDeduplicatesWithPrecedence(t *testing.T) {
	t.Parallel()

	vol1 := 1.0
	t1 := time.Date(2024, 1, 10, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2024, 1, 8, 0, 0, 0, 0, time.UTC)

	mdList := []metadata.CanonicalChapter{
		{
			Kind:          domain.ChapterKindMain,
			NumberNumeric: 1,
			NumberDisplay: "1",
			VolumeNumber:  &vol1,
			VolumeDisplay: "1",
			Title:         ch1EnglishTitle,
			ReleasedAt:    &t1,
			Source:        domain.MetadataSourceMangaDex,
		},
		{
			Kind:          domain.ChapterKindMain,
			NumberNumeric: 2,
			NumberDisplay: "2",
			VolumeNumber:  &vol1,
			VolumeDisplay: "1",
			Source:        domain.MetadataSourceMangaDex,
		},
	}

	muList := []metadata.CanonicalChapter{
		{
			Kind:          domain.ChapterKindMain,
			NumberNumeric: 1,
			NumberDisplay: "1",
			Title:         "Alternate MU Title",
			ReleasedAt:    &t2,
			Source:        domain.MetadataSourceMangaUpdates,
		},
		{
			Kind:          domain.ChapterKindMain,
			NumberNumeric: 3,
			NumberDisplay: "3",
			Source:        domain.MetadataSourceMangaUpdates,
		},
	}

	merged := metadata.MergeCanonicalChapters(mdList, muList)
	if len(merged) != 3 {
		t.Fatalf("len(merged) = %d, want 3", len(merged))
	}
	if merged[0].Title != ch1EnglishTitle || merged[0].Source != domain.MetadataSourceMangaDex {
		t.Fatalf("chapter 1 lost MangaDex precedence: %+v", merged[0])
	}
	if merged[0].ReleasedAt == nil || !merged[0].ReleasedAt.Equal(t2) {
		t.Fatalf("chapter 1 should keep earliest release timestamp %v, got %v", t2, merged[0].ReleasedAt)
	}
	if merged[2].NumberNumeric != 3 || merged[2].Source != domain.MetadataSourceMangaUpdates {
		t.Fatalf("chapter 3 should come from MangaUpdates fallback: %+v", merged[2])
	}

	// Same-source English title beats earlier non-English title.
	multiLang := metadata.MergeCanonicalChapters([]metadata.CanonicalChapter{
		{Kind: domain.ChapterKindMain, NumberNumeric: 1, NumberDisplay: "1", Title: "La Fin du Voyage", Language: "fr", Source: domain.MetadataSourceMangaDex},
		{Kind: domain.ChapterKindMain, NumberNumeric: 1, NumberDisplay: "1", Title: ch1EnglishTitle, Language: "en", Source: domain.MetadataSourceMangaDex},
	})
	if len(multiLang) != 1 || multiLang[0].Title != ch1EnglishTitle || multiLang[0].Language != "en" {
		t.Fatalf("expected English title to win same-source dedup, got %+v", multiLang)
	}
}

func TestMangaUpdatesFetchReleaseDates(t *testing.T) {
	t.Parallel()

	_, _, muSrv := newMockMetadataServers(t)
	client := metadata.NewMangaUpdatesClient(muSrv.URL, muSrv.Client())

	dates, err := client.FetchReleaseDates(t.Context(), "Hoshikage no Kiroku", 300001)
	if err != nil {
		t.Fatalf("FetchReleaseDates: %v", err)
	}
	got, ok := dates[3]
	if !ok || got.Format("2006-01-02") != "2024-06-15" {
		t.Fatalf("chapter 3 release date = %v (ok=%v), want 2024-06-15", got, ok)
	}

	muSeries := metadata.MangaUpdatesSeries{ID: 300001, Title: "Hoshikage no Kiroku", LatestChapter: 3}
	chs := muSeries.SynthesizeChapters(dates)
	if len(chs) != 3 || chs[2].ReleasedAt == nil || chs[2].ReleasedAt.Format("2006-01-02") != "2024-06-15" {
		t.Fatalf("SynthesizeChapters(dates) ch3 = %+v", chs)
	}
}

func TestBuildCanonicalChapterListContiguousWithSparseMangaDexEnrichment(t *testing.T) {
	t.Parallel()

	alChapters := 10
	alVolumes := 2
	vol1 := 1.0
	vol2 := 2.0
	d1 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	al := &metadata.AniListMedia{ID: 1, Chapters: &alChapters, Volumes: &alVolumes}
	md := &metadata.MangaDexManga{ID: "md-1", LastChapter: "8"}
	mu := &metadata.MangaUpdatesSeries{ID: 100, LatestChapter: 9, TotalVolumes: 2}

	// Sparse MangaDex feed missing chapters 2..7, plus decimal 8.5 and Prologue.
	mdFeed := []metadata.CanonicalChapter{
		{Kind: domain.ChapterKindPrologue, NumberNumeric: 0, NumberDisplay: "Prologue", Title: "Intro", Language: "en", Source: domain.MetadataSourceMangaDex},
		{Kind: domain.ChapterKindMain, NumberNumeric: 1, NumberDisplay: "1", VolumeNumber: &vol1, VolumeDisplay: "1", Title: ch1EnglishTitle, Language: "en", ReleasedAt: &d1, Source: domain.MetadataSourceMangaDex},
		{Kind: domain.ChapterKindMain, NumberNumeric: 8, NumberDisplay: "8", VolumeNumber: &vol2, VolumeDisplay: "2", Title: "Midpoint", Language: "en", Source: domain.MetadataSourceMangaDex},
		{Kind: domain.ChapterKindMain, NumberNumeric: 8.5, NumberDisplay: "8.5", VolumeNumber: &vol2, VolumeDisplay: "2", Title: "Bonus", Language: "en", Source: domain.MetadataSourceMangaDex},
	}

	got := metadata.BuildCanonicalChapterList(al, md, mu, nil, mdFeed)
	// Expect Prologue + contiguous 1..10 + 8.5 = 12 total chapters with zero gaps.
	if len(got) != 12 {
		t.Fatalf("len(BuildCanonicalChapterList) = %d, want 12 (Prologue + 1..10 + 8.5)", len(got))
	}

	byNum := make(map[float64]metadata.CanonicalChapter, len(got))
	for _, ch := range got {
		if ch.Kind == domain.ChapterKindMain {
			byNum[ch.NumberNumeric] = ch
		}
	}
	for i := 1; i <= 10; i++ {
		if _, ok := byNum[float64(i)]; !ok {
			t.Fatalf("missing contiguous chapter %d in canonical list", i)
		}
	}
	if byNum[1].Title != ch1EnglishTitle || byNum[1].VolumeDisplay != "1" {
		t.Fatalf("chapter 1 lost MangaDex enrichment: %+v", byNum[1])
	}
	if byNum[8.5].Title != "Bonus" {
		t.Fatalf("chapter 8.5 missing: %+v", byNum[8.5])
	}
}

func TestMangaDexDiscardsNonEnglishChapterTitles(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{
			"data": [
				{"id": "c-pl", "attributes": {"volume": "1", "chapter": "1", "title": "Rozdzial Pierwszy", "translatedLanguage": "pl", "publishAt": "2025-09-30T10:00:00+00:00"}},
				{"id": "c-en", "attributes": {"volume": "1", "chapter": "2", "title": "Harbor Dawn", "translatedLanguage": "en", "publishAt": "2025-10-01T10:00:00+00:00"}}
			],
			"total": 2, "limit": 500, "offset": 0
		}`))
	}))
	t.Cleanup(srv.Close)

	md := metadata.NewMangaDexClient(srv.URL, srv.Client())
	chs, err := md.FetchChapters(t.Context(), "md-123", false)
	if err != nil || len(chs) != 2 {
		t.Fatalf("FetchChapters = %+v, err=%v", chs, err)
	}
	if chs[0].Title != "" || chs[0].VolumeNumber != nil || chs[0].VolumeDisplay != "" || chs[0].ReleasedAt == nil {
		t.Fatalf("expected Polish chapter to discard Title & MangaDex volume tag while keeping date, got %+v", chs[0])
	}
	if chs[1].Title != "Harbor Dawn" || chs[1].VolumeNumber != nil {
		t.Fatalf("expected English chapter to preserve Title and drop MangaDex volume tag, got %+v", chs[1])
	}
}

func TestSanitizeSynopsisHTMLMarkdownAndFooterCleanup(t *testing.T) {
	t.Parallel()

	raw := `A quiet archivist discovers **Starlight Almanac**, an *ancient* ledger from [Harbor Press](https://example.invalid/press).

Her journey across the coast reshapes every guild.

---

**Original Webcomic:**
- [Digital](https://example.invalid/digital)
**Official Translations:**
- [Japanese](https://example.invalid/jp)`

	got := metadata.SanitizeSynopsisHTML(raw)
	want := "A quiet archivist discovers Starlight Almanac, an ancient ledger from Harbor Press.\n\nHer journey across the coast reshapes every guild."
	if got != want {
		t.Fatalf("SanitizeSynopsisHTML =\n%q\nwant:\n%q", got, want)
	}

	// Normal story prose after a horizontal rule without link dumps is preserved cleanly.
	story := "First act in the lighthouse.\n\n---\n\nSecond act across the lantern sea."
	gotStory := metadata.SanitizeSynopsisHTML(story)
	if gotStory != "First act in the lighthouse.\n\nSecond act across the lantern sea." {
		t.Fatalf("SanitizeSynopsisHTML(story) = %q", gotStory)
	}
}

func TestMangaUpdatesSeasonOffsetsParsing(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/series/47043095526":
			_, _ = w.Write([]byte(`{
				"series_id": 47043095526,
				"title": "Iron Lantern",
				"type": "Manhwa",
				"status": "291+ Chapters + 1 Afterword + 1 Preview (Ongoing)\n\n**S1**: 206 Chapters (1\\~206) + Afterword  \n**S2**: 85+ Chapters + S2 Preview (207\\~??)",
				"latest_chapter": 72
			}`))
		case "/series/12345":
			_, _ = w.Write([]byte(`{
				"series_id": 12345,
				"title": "Harbor Tales",
				"type": "Manhwa",
				"status": "S1: 100 Chapters\nS2: 50 Chapters\nS3: 20 Chapters",
				"latest_chapter": 170
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	mu := metadata.NewMangaUpdatesClient(srv.URL, srv.Client())

	s1, err := mu.FetchByID(t.Context(), 47043095526)
	if err != nil {
		t.Fatalf("FetchByID(range): %v", err)
	}
	if s1.SeasonOffsets[2] != 206 {
		t.Fatalf("SeasonOffsets(range) = %v, want map[2:206]", s1.SeasonOffsets)
	}
	if s1.OriginChapters != 291 {
		t.Fatalf("OriginChapters(range) = %d, want 291", s1.OriginChapters)
	}
	if got := s1.EffectiveLatestChapter(); got != 278 {
		t.Fatalf("EffectiveLatestChapter(72, {2:206}) = %d, want 278", got)
	}

	s2, err := mu.FetchByID(t.Context(), 12345)
	if err != nil {
		t.Fatalf("FetchByID(counts): %v", err)
	}
	if s2.SeasonOffsets[2] != 100 || s2.SeasonOffsets[3] != 150 {
		t.Fatalf("SeasonOffsets(counts) = %v, want map[2:100 3:150]", s2.SeasonOffsets)
	}
	if got := s2.EffectiveLatestChapter(); got != 170 {
		t.Fatalf("EffectiveLatestChapter(170, {2:100,3:150}) = %d, want 170", got)
	}
}

func TestMangaUpdatesSeasonalReleasesAndCanonicalCount(t *testing.T) {
	t.Parallel()

	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/search" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&captured)
		_, _ = w.Write([]byte(`{
			"results": [
				{"record": {"volume": "2", "chapter": "72", "release_date": "2026-12-24"}, "metadata": {"series": {"series_id": 47043095526}}},
				{"record": {"volume": null, "chapter": "285", "release_date": "2026-12-20"}, "metadata": {"series": {"series_id": 47043095526}}},
				{"record": {"volume": null, "chapter": "283-284", "release_date": "2026-12-14"}, "metadata": {"series": {"series_id": 47043095526}}}
			]
		}`))
	}))
	t.Cleanup(srv.Close)

	client := metadata.NewMangaUpdatesClient(srv.URL, srv.Client())
	offsets := map[int]int{2: 206}

	dates, err := client.FetchReleaseDatesWithOffsets(t.Context(), "Iron Lantern", 47043095526, offsets)
	if err != nil {
		t.Fatalf("FetchReleaseDatesWithOffsets: %v", err)
	}
	if captured["search"] != "47043095526" || captured["search_type"] != "series" || captured["include_metadata"] != true {
		t.Fatalf("unexpected MU releases payload: %+v", captured)
	}
	for _, wantCh := range []float64{278, 283, 284, 285} {
		if _, ok := dates[wantCh]; !ok {
			t.Fatalf("expected mapped release date for ch %v, got keys %+v", wantCh, dates)
		}
	}
	if _, wrong := dates[72]; wrong {
		t.Fatalf("v.2 c.72 should map to 278, not raw ch 72: %+v", dates)
	}

	// Regular manga (nil SeasonOffsets) must keep v.2 c.72 at ch 72 without offsetting.
	plainDates, err := client.FetchReleaseDatesWithOffsets(t.Context(), "Iron Lantern", 47043095526, nil)
	if err != nil {
		t.Fatalf("FetchReleaseDatesWithOffsets(nil): %v", err)
	}
	if _, ok := plainDates[72]; !ok {
		t.Fatalf("expected non-seasonal v.2 c.72 to remain ch 72, got %+v", plainDates)
	}

	// BuildCanonicalChapterList should produce 1..285 (max translated release), not 72 or raw-only 291.
	muSeries := &metadata.MangaUpdatesSeries{
		ID:             47043095526,
		Title:          "Iron Lantern",
		LatestChapter:  72,
		OriginChapters: 291,
		SeasonOffsets:  offsets,
	}
	chs := metadata.BuildCanonicalChapterList(nil, nil, muSeries, dates, nil)
	if len(chs) != 285 {
		t.Fatalf("len(BuildCanonicalChapterList) = %d, want 285", len(chs))
	}

	// OriginChapters is used as fallback only when no translated chapters/releases exist.
	rawOnly := &metadata.MangaUpdatesSeries{ID: 99, OriginChapters: 45}
	fallback := metadata.BuildCanonicalChapterList(nil, nil, rawOnly, nil, nil)
	if len(fallback) != 45 {
		t.Fatalf("len(fallback BuildCanonicalChapterList) = %d, want 45", len(fallback))
	}
}
