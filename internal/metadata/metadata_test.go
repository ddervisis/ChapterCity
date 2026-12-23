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
	ch1EnglishTitle = "The Journey's End"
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
				"id":              118586,
				"idMal":           126287,
				keyTitle:          map[string]string{"english": "Frieren: Beyond Journey's End", "romaji": "Sousou no Frieren", "native": "葬送のフリーレン"},
				"countryOfOrigin": "JP",
				keyStatus:         "RELEASING",
				"description":     "After defeating the Demon King.<br>A new journey begins.",
				"coverImage":      map[string]string{"extraLarge": "https://cdn.example.com/frieren.jpg"},
				"startDate":       map[string]int{"year": 2020, "month": 4, "day": 28},
				"isAdult":         false,
				"genres":          []string{"Adventure", "Fantasy"},
				"averageScore":    88,
			},
		}
		if includeAdult {
			media = append(media, map[string]any{
				"id":              999999,
				keyTitle:          map[string]string{"english": "Adult Title"},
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
					"id": "md-frieren-uuid",
					"attributes": map[string]any{
						keyTitle:           map[string]string{"en": "Frieren: Beyond Journey's End"},
						"links":            map[string]string{"al": "118586"},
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
						"metadata": map[string]any{"series": map[string]any{"series_id": 165944}},
					},
				},
			})
			return
		}
		record := map[string]any{
			"series_id":      165944,
			keyTitle:         "Sousou no Frieren",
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

	sfwResults, err := agg.Search(t.Context(), "Frieren", metadata.SearchOptions{AllowNSFW: false, Limit: 10})
	if err != nil {
		t.Fatalf("Search(SFW): %v", err)
	}
	if len(sfwResults) != 1 {
		t.Fatalf("len(sfwResults) = %d, want 1 merged result", len(sfwResults))
	}
	r := sfwResults[0]
	if r.AniListID == nil || *r.AniListID != 118586 || r.MangaDexID != "md-frieren-uuid" || r.MangaUpdatesID == nil || *r.MangaUpdatesID != 165944 {
		t.Fatalf("unexpected merged IDs: %+v", r)
	}

	nsfwResults, err := agg.Search(t.Context(), "Frieren", metadata.SearchOptions{AllowNSFW: true, Limit: 10})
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

	dates, err := client.FetchReleaseDates(t.Context(), "Sousou no Frieren", 165944)
	if err != nil {
		t.Fatalf("FetchReleaseDates: %v", err)
	}
	got, ok := dates[3]
	if !ok || got.Format("2006-01-02") != "2024-06-15" {
		t.Fatalf("chapter 3 release date = %v (ok=%v), want 2024-06-15", got, ok)
	}

	muSeries := metadata.MangaUpdatesSeries{ID: 165944, Title: "Sousou no Frieren", LatestChapter: 3}
	chs := muSeries.SynthesizeChapters(dates)
	if len(chs) != 3 || chs[2].ReleasedAt == nil || chs[2].ReleasedAt.Format("2006-01-02") != "2024-06-15" {
		t.Fatalf("SynthesizeChapters(dates) ch3 = %+v", chs)
	}
}
