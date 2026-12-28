package acquisition_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	ccrypto "github.com/ddervisis/ChapterCity/internal/crypto"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	entindexer "github.com/ddervisis/ChapterCity/internal/ent/indexer"
	"github.com/ddervisis/ChapterCity/internal/library"
)

func newTestAcquisitionServers(t *testing.T) (torznabSrv, scanSrv *httptest.Server) {
	t.Helper()

	torznabSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("t") {
		case "caps":
			_, _ = w.Write([]byte(`<caps/>`))
		default:
			_, _ = w.Write([]byte(`<?xml version="1.0"?><rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><item>
				<title>Starlight Almanac Vol. 01 (Digital) [SampleGroup]</title>
				<guid>tz-1</guid>
				<enclosure url="https://tracker.example/v1.torrent" length="104857600"/>
				<torznab:attr name="seeders" value="15"/>
			</item></channel></rss>`))
		}
	}))
	t.Cleanup(torznabSrv.Close)

	scanSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<div class="listupd"><div class="bs"><div class="bsx"><a href="/s/starlight" title="Starlight Almanac"></a></div></div></div>`))
		case "/s/starlight":
			_, _ = w.Write([]byte(`<ul id="chapterlist"><li data-num="1"><a href="/c/1"><span class="chapternum">Chapter 1</span></a></li></ul>`))
		case "/c/1":
			_, _ = w.Write([]byte(`<div id="readerarea"><img data-src="/p1.webp"/></div>`))
		}
	}))
	t.Cleanup(scanSrv.Close)

	return torznabSrv, scanSrv
}

func TestAcquisitionIndexersYAMLSearchAndGrab(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	tmpDir := t.TempDir()

	store, err := db.Open(ctx, filepath.Join(tmpDir, "acq.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	key, err := ccrypto.LoadOrGenerateKey(tmpDir, "")
	if err != nil {
		t.Fatalf("LoadOrGenerateKey: %v", err)
	}
	cipher, err := ccrypto.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}

	torznabSrv, scanSrv := newTestAcquisitionServers(t)

	acqSvc, err := acquisition.NewService(store, cipher, tmpDir, scanSrv.Client(), torznabSrv.Client(), nil, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Save a custom YAML definition pointing to our mock scanlator server.
	customYAML := []byte("schema_version: 1\nid: sample-scans\nname: Sample Scans\nbase_url: " + scanSrv.URL + "\npreset: mangastream\nrate_limit_ms: 1\n")
	if _, err := acqSvc.SaveCustomDefinition(customYAML); err != nil {
		t.Fatalf("SaveCustomDefinition: %v", err)
	}

	// Create Torznab + Direct YAML indexers and test both.
	tzIdx, err := acqSvc.CreateIndexer(ctx, acquisition.IndexerInput{
		Name:                    "Prowlarr Test",
		Kind:                    entindexer.KindTorznab,
		BaseURL:                 torznabSrv.URL + "/api",
		APIKey:                  "plain-secret",
		Enabled:                 true,
		EnableRSS:               true,
		EnableInteractiveSearch: true,
		EnableAutoSearch:        true,
		Priority:                10,
	})
	if err != nil {
		t.Fatalf("CreateIndexer torznab: %v", err)
	}
	if tzIdx.APIKeyEnc == "" || tzIdx.APIKeyEnc == "plain-secret" {
		t.Fatal("expected API key encrypted at rest via AES-256-GCM")
	}
	if err := acqSvc.TestIndexer(ctx, tzIdx.ID); err != nil {
		t.Fatalf("TestIndexer torznab: %v", err)
	}

	yamlIdx, err := acqSvc.CreateIndexer(ctx, acquisition.IndexerInput{
		Name:                    "Sample Scans",
		Kind:                    entindexer.KindDirectYaml,
		DefinitionID:            "sample-scans",
		Enabled:                 true,
		EnableRSS:               true,
		EnableInteractiveSearch: true,
		EnableAutoSearch:        true,
		Priority:                20,
	})
	if err != nil {
		t.Fatalf("CreateIndexer direct_yaml: %v", err)
	}
	if err := acqSvc.TestIndexer(ctx, yamlIdx.ID); err != nil {
		t.Fatalf("TestIndexer direct_yaml: %v", err)
	}
	if _, dupErr := acqSvc.CreateIndexer(ctx, acquisition.IndexerInput{
		Name:         "Duplicate Test",
		Kind:         entindexer.KindDirectYaml,
		DefinitionID: "sample-scans",
		Enabled:      true,
		Priority:     25,
	}); !errors.Is(dupErr, domain.ErrConflict) {
		t.Fatalf("duplicate direct_yaml CreateIndexer err = %v, want domain.ErrConflict", dupErr)
	}

	assertSearchAndGrabSeries(t, store, acqSvc)
}

func assertSearchAndGrabSeries(t *testing.T, store *db.Store, acqSvc *acquisition.Service) {
	t.Helper()
	ctx := t.Context()

	libSvc, err := library.NewService(ctx, store, nil, nil, nil)
	if err != nil {
		t.Fatalf("library.NewService: %v", err)
	}
	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manga",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, err := store.WriteClient().Series.Create().
		SetLibraryID(lib.ID).
		SetQualityProfileID(qps[0].ID).
		SetSlug("starlight-almanac").
		SetFolderName("Starlight Almanac").
		SetTitleCanonical("Starlight Almanac").
		SetGenresJSON([]string{}).
		SetExtraMetaJSON(domain.SeriesExtraMeta{}).
		Save(ctx)
	if err != nil {
		t.Fatalf("create series: %v", err)
	}
	ch1, err := store.WriteClient().Chapter.Create().
		SetSeriesID(ser.ID).
		SetNumberNumeric(1).
		SetNumberDisplay("1").
		SetTitle("Dawn").
		SetMonitored(true).
		Save(ctx)
	if err != nil {
		t.Fatalf("create chapter 1: %v", err)
	}
	if _, err := store.WriteClient().Chapter.Create().
		SetSeriesID(ser.ID).
		SetNumberNumeric(2).
		SetNumberDisplay("2").
		SetTitle("Dusk").
		SetMonitored(true).
		Save(ctx); err != nil {
		t.Fatalf("create chapter 2: %v", err)
	}

	resp, err := acqSvc.InteractiveSearch(ctx, acquisition.SearchRequest{SeriesID: ser.ID})
	if err != nil {
		t.Fatalf("InteractiveSearch: %v", err)
	}
	if len(resp.Candidates) != 2 || !resp.Candidates[0].Score.Accepted {
		t.Fatalf("expected 2 ranked candidates with #1 accepted, got %+v (warnings=%v)", resp.Candidates, resp.Warnings)
	}

	// Grabbing a torrent without any enabled torrent DownloadClient must fail cleanly instead of silent no-op.
	if err := acqSvc.GrabRelease(ctx, acquisition.GrabInput{
		SeriesID:     ser.ID,
		ReleaseTitle: resp.Candidates[0].Release.Title,
		IndexerName:  resp.Candidates[0].Release.IndexerName,
		Protocol:     domain.ProtocolTorrent,
		DownloadURL:  resp.Candidates[0].Release.DownloadURL,
		QualityTier:  string(resp.Candidates[0].Parsed.QualityTier),
		LanguageCode: domain.NormalizeLanguage(resp.Candidates[0].Parsed.LanguageCode),
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("GrabRelease without torrent client = %v, want ErrInvalidInput", err)
	}

	// Seeding Built-in CBZ client enables direct grabs cleanly.
	if err := acqSvc.EnsureDefaultCBZClient(ctx); err != nil {
		t.Fatalf("EnsureDefaultCBZClient: %v", err)
	}
	directCand := resp.Candidates[len(resp.Candidates)-1]
	if err := acqSvc.GrabRelease(ctx, acquisition.GrabInput{
		SeriesID:     ser.ID,
		ReleaseTitle: directCand.Release.Title,
		IndexerName:  directCand.Release.IndexerName,
		Protocol:     domain.ProtocolDirect,
		DownloadURL:  directCand.Release.DownloadURL,
		QualityTier:  string(directCand.Parsed.QualityTier),
		LanguageCode: domain.NormalizeLanguage(directCand.Parsed.LanguageCode),
	}); err != nil {
		t.Fatalf("GrabRelease direct: %v", err)
	}

	assertGrabLinkedAndRSSSync(t, acqSvc, ch1.ID.String())
}

func assertGrabLinkedAndRSSSync(t *testing.T, acqSvc *acquisition.Service, wantChapterID string) {
	t.Helper()

	queueItems, err := acqSvc.ListQueue(t.Context())
	if err != nil || len(queueItems) != 1 || queueItems[0].Entity.ChapterID == nil || queueItems[0].Entity.ChapterID.String() != wantChapterID {
		t.Fatalf("expected grabbed TrackedDownload linked to chapter (%s), got %+v (err=%v)", wantChapterID, queueItems, err)
	}

	rssRes, err := acqSvc.RunRSSSync(t.Context())
	if err != nil {
		t.Fatalf("RunRSSSync: %v", err)
	}
	if rssRes.SeriesChecked == 0 || rssRes.IndexersPolled == 0 {
		t.Fatalf("RunRSSSync unexpected stats: %+v", rssRes)
	}
}
