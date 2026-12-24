package indexer_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/indexer"
)

func TestTorznabClientCapsSearchAndRSS(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != "secret-key" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<error code="100" description="Incorrect user credentials"/>`))
			return
		}
		switch r.URL.Query().Get("t") {
		case "caps":
			_, _ = w.Write([]byte(`<caps><server title="Prowlarr"/></caps>`))
		case "search":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed">
  <channel>
    <title>Sample Tracker</title>
    <item>
      <title>Starlight Almanac Vol. 01-03 (Digital) [SampleGroup]</title>
      <guid>guid-vol-1-3</guid>
      <link>https://tracker.example/dl/1</link>
      <pubDate>Thu, 24 Dec 2026 10:00:00 +0000</pubDate>
      <enclosure url="https://tracker.example/dl/1.torrent" length="157286400" type="application/x-bittorrent"/>
      <torznab:attr name="seeders" value="42"/>
      <torznab:attr name="peers" value="50"/>
      <torznab:attr name="size" value="157286400"/>
    </item>
  </channel>
</rss>`))
		}
	}))
	t.Cleanup(srv.Close)

	client := &indexer.TorznabClient{
		ID:         "idx-1",
		Name:       "Prowlarr Manga",
		BaseURL:    srv.URL + "/api",
		APIKey:     "secret-key",
		Protocol:   domain.ProtocolTorrent,
		Categories: []int{7030},
		HTTPClient: srv.Client(),
	}

	if err := client.Test(t.Context()); err != nil {
		t.Fatalf("Test(caps): %v", err)
	}

	vol := 1.0
	hits, err := client.Search(t.Context(), indexer.SearchQuery{SeriesTitle: "Starlight Almanac", VolumeNumber: &vol})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 1 || hits[0].Seeders != 42 || hits[0].SizeBytes != 157286400 || hits[0].Protocol != domain.ProtocolTorrent {
		t.Fatalf("unexpected torznab search hits: %+v", hits)
	}

	rssHits, err := client.RSS(t.Context(), nil, 10)
	if err != nil || len(rssHits) != 1 {
		t.Fatalf("RSS = %d, %v; want 1, nil", len(rssHits), err)
	}

	badClient := *client
	badClient.APIKey = "wrong"
	if err := badClient.Test(t.Context()); err == nil {
		t.Fatal("expected error for invalid API key")
	}
}

func TestTorznabRedactsAPIKeyOnTransportError(t *testing.T) {
	t.Parallel()

	closedSrv := httptest.NewServer(http.NotFoundHandler())
	closedURL := closedSrv.URL
	closedSrv.Close()

	unreachable := &indexer.TorznabClient{
		ID:         "idx-dead",
		Name:       "Dead Tracker",
		BaseURL:    closedURL + "/api",
		APIKey:     "super-secret-leak-check",
		Protocol:   domain.ProtocolTorrent,
		HTTPClient: closedSrv.Client(),
	}
	err := unreachable.Test(t.Context())
	if err == nil {
		t.Fatal("expected transport error against closed server")
	}
	if strings.Contains(err.Error(), "super-secret-leak-check") {
		t.Fatalf("torznab error leaked plaintext apikey: %v", err)
	}
}

func TestMangaDexDirectClient(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ping":
			_, _ = w.Write([]byte("pong"))
		case "/manga/md-series-1/feed":
			_, _ = w.Write([]byte(`{
				"result": "ok",
				"data": [{
					"id": "ch-uuid-1",
					"attributes": {
						"volume": "1",
						"chapter": "2",
						"title": "Harbor Lights",
						"translatedLanguage": "en",
						"pages": 18,
						"publishAt": "2026-12-20T12:00:00+00:00"
					},
					"relationships": [{
						"type": "scanlation_group",
						"attributes": {"name": "SampleGroup"}
					}]
				}]
			}`))
		case "/at-home/server/ch-uuid-1":
			_, _ = w.Write([]byte(`{
				"result": "ok",
				"baseUrl": "https://uploads.example",
				"chapter": {
					"hash": "abc123",
					"data": ["01.png", "02.png"]
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	md := indexer.NewMangaDexClient("idx-md", "MangaDex", srv.URL, srv.Client())
	if err := md.Test(t.Context()); err != nil {
		t.Fatalf("Test: %v", err)
	}

	hits, err := md.Search(t.Context(), indexer.SearchQuery{SeriesTitle: "Starlight Almanac", MangaDexID: "md-series-1"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("Search = %+v, err=%v", hits, err)
	}
	if hits[0].ScanlatorGroup != "SampleGroup" || hits[0].PageCount != 18 || hits[0].DownloadURL != "ch-uuid-1" {
		t.Fatalf("unexpected mangadex release: %+v", hits[0])
	}

	pages, err := md.FetchChapterPages(t.Context(), "ch-uuid-1")
	if err != nil || len(pages) != 2 || pages[0].URL != "https://uploads.example/data/abc123/01.png" {
		t.Fatalf("FetchChapterPages = %+v, err=%v", pages, err)
	}
}
