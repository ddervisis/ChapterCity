package acquisition_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	ccrypto "github.com/ddervisis/ChapterCity/internal/crypto"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/downloadclient"
	entindexer "github.com/ddervisis/ChapterCity/internal/ent/indexer"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/library"
)

func TestAutoSearchSeriesGrabsAllMonitoredMissingAndPicksHighestScore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	acqSvc, seriesID := setupAutoSearchFixture(t)

	res, err := acqSvc.AutoSearchAndGrab(ctx, acquisition.SearchRequest{SeriesID: seriesID})
	if err != nil {
		t.Fatalf("AutoSearchAndGrab: %v", err)
	}
	assertAutoSearchGrabs(t, acqSvc, res)

	// Re-running Search Monitored skips all 3 chapters because they are already active in Queue.
	res2, err := acqSvc.AutoSearchAndGrab(ctx, acquisition.SearchRequest{SeriesID: seriesID})
	if err != nil {
		t.Fatalf("second AutoSearchAndGrab: %v", err)
	}
	if res2.Grabbed != 0 {
		t.Fatalf("second AutoSearchAndGrab Grabbed = %d, want 0 (already queued)", res2.Grabbed)
	}
}

func setupAutoSearchFixture(t *testing.T) (*acquisition.Service, uuid.UUID) {
	t.Helper()
	ctx := t.Context()

	officialSrv := newAutoSearchMockServer(t, `
		<div class="row"><a class="ch" href="/read/1">Chapter 1</a><a class="grp is-official">Official Digital</a></div>
		<div class="row"><a class="ch" href="/read/2">Chapter 2</a><a class="grp is-official">Official Digital</a></div>
	`)
	fanSrv := newAutoSearchMockServer(t, `
		<div class="row"><a class="ch" href="/read/1">Chapter 1</a><a class="grp">FanGroup</a></div>
		<div class="row"><a class="ch" href="/read/2">Chapter 2</a><a class="grp">FanGroup</a></div>
		<div class="row"><a class="ch" href="/read/3">Chapter 3</a><a class="grp">FanGroup</a></div>
		<div class="row"><a class="ch" href="/read/4">Chapter 4</a><a class="grp">FanGroup</a></div>
		<div class="row"><a class="ch" href="/read/5">Chapter 5</a><a class="grp">FanGroup</a></div>
	`)

	tmpDir := t.TempDir()
	store, err := db.Open(ctx, filepath.Join(tmpDir, "autosearch.db"))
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
	acqSvc, err := acquisition.NewService(store, cipher, tmpDir, officialSrv.Client(), officialSrv.Client(), nil, nil, nil)
	if err != nil {
		t.Fatalf("acquisition.NewService: %v", err)
	}
	if err := acqSvc.EnsureDefaultCBZClient(ctx); err != nil {
		t.Fatalf("EnsureDefaultCBZClient: %v", err)
	}

	registerAutoSearchYAMLIndexer(t, acqSvc, "official-hub", "Official Hub", officialSrv.URL)
	registerAutoSearchYAMLIndexer(t, acqSvc, "fan-scans", "Fan Scans", fanSrv.URL)

	seriesID := seedAutoSearchSeries(t, store)
	return acqSvc, seriesID
}

func newAutoSearchMockServer(t *testing.T, chapterRowsHTML string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			_, _ = w.Write([]byte(`<div class="card"><a class="link" href="/series/iron-lantern">Iron Lantern</a></div>`))
		case "/series/iron-lantern":
			_, _ = w.Write([]byte(chapterRowsHTML))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func registerAutoSearchYAMLIndexer(t *testing.T, acqSvc *acquisition.Service, id, name, baseURL string) {
	t.Helper()
	raw := []byte("schema_version: 1\nid: " + id + "\nname: " + name + "\nbase_url: " + baseURL + "\npreset: generic_html\nrate_limit_ms: 1\n" +
		"search:\n  request:\n    path: \"/search?q={{query}}\"\n  mode: html\n  list_selector: \"div.card\"\n  title:\n    selector: \"a.link\"\n  url:\n    selector: \"a.link\"\n    attr: href\n    filters:\n      - name: url_resolve\n" +
		"chapters:\n  request:\n    path: \"{{series_url}}\"\n  mode: html\n  list_selector: \"div.row\"\n  number:\n    selector: \"a.ch\"\n    filters:\n      - name: parse_chapter_number\n  url:\n    selector: \"a.ch\"\n    attr: href\n    filters:\n      - name: url_resolve\n  group:\n    selector: \"a.grp\"\n  is_official_selector: \"a.grp.is-official\"\n" +
		"pages:\n  request:\n    path: \"{{chapter_url}}\"\n  mode: html\n  image_selector: \"img\"\n  image_attr: src\n")
	if _, err := acqSvc.SaveCustomDefinition(raw); err != nil {
		t.Fatalf("SaveCustomDefinition %s: %v", id, err)
	}
	if _, err := acqSvc.CreateIndexer(t.Context(), acquisition.IndexerInput{
		Name:                    name,
		Kind:                    entindexer.KindDirectYaml,
		DefinitionID:            id,
		Enabled:                 true,
		EnableRSS:               true,
		EnableInteractiveSearch: true,
		EnableAutoSearch:        true,
		Priority:                20,
	}); err != nil {
		t.Fatalf("CreateIndexer %s: %v", id, err)
	}
}

func seedAutoSearchSeries(t *testing.T, store *db.Store) uuid.UUID {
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
		SetSlug("iron-lantern").
		SetFolderName("Iron Lantern").
		SetTitleCanonical("Iron Lantern").
		SetGenresJSON([]string{}).
		SetExtraMetaJSON(domain.SeriesExtraMeta{}).
		SetMonitored(true).
		Save(ctx)
	if err != nil {
		t.Fatalf("create series: %v", err)
	}

	mf5, err := store.WriteClient().MediaFile.Create().
		SetSeriesID(ser.ID).
		SetRelativePath("Ch 5.cbz").
		SetFileFormat(mediafile.FileFormatCbz).
		SetQualityTier(mediafile.QualityTierOfficialDigitalChapter).
		SetSizeBytes(1024).
		Save(ctx)
	if err != nil {
		t.Fatalf("create mediafile: %v", err)
	}
	for _, chSpec := range []struct {
		num float64
		mon bool
		mf  bool
	}{
		{1, true, false},
		{2, true, false},
		{3, true, false},
		{4, false, false},
		{5, true, true},
	} {
		b := store.WriteClient().Chapter.Create().
			SetSeriesID(ser.ID).
			SetNumberNumeric(chSpec.num).
			SetNumberDisplay(domain.FormatChapterNumber(chSpec.num)).
			SetMonitored(chSpec.mon)
		if chSpec.mf {
			b = b.SetMediaFileID(mf5.ID)
		}
		if _, err := b.Save(ctx); err != nil {
			t.Fatalf("create chapter %.0f: %v", chSpec.num, err)
		}
	}
	return ser.ID
}

func assertAutoSearchGrabs(t *testing.T, acqSvc *acquisition.Service, res *acquisition.AutoSearchResult) {
	t.Helper()
	if res.Grabbed != 3 {
		t.Fatalf("AutoSearchAndGrab Grabbed = %d, want 3 (Ch.1, Ch.2, Ch.3); titles=%v", res.Grabbed, res.GrabbedTitles)
	}
	queue, err := acqSvc.ListQueue(t.Context())
	if err != nil {
		t.Fatalf("ListQueue: %v", err)
	}
	if len(queue) != 3 {
		t.Fatalf("queue len = %d, want 3", len(queue))
	}

	officialGrabs, fanGrabs := 0, 0
	for _, label := range res.GrabbedTitles {
		switch {
		case strings.Contains(label, "Ch.1") || strings.Contains(label, "Ch.2"):
			if !strings.Contains(label, "(Official Hub)") {
				t.Fatalf("expected Official Hub (highest score) for %q", label)
			}
			officialGrabs++
		case strings.Contains(label, "Ch.3"):
			if !strings.Contains(label, "(Fan Scans)") {
				t.Fatalf("expected Fan Scans for %q", label)
			}
			fanGrabs++
		default:
			t.Fatalf("unexpected grab %q (Ch.4 unmonitored / Ch.5 owned must be skipped)", label)
		}
	}
	if officialGrabs != 2 || fanGrabs != 1 {
		t.Fatalf("officialGrabs=%d fanGrabs=%d, want 2 and 1", officialGrabs, fanGrabs)
	}
}

func TestAutoSearchScoreAwareUpgrades(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	acqSvc, serID, ch90ID, ch92ID := setupScoreUpgradeFixture(t)

	res, err := acqSvc.AutoSearchAndGrab(ctx, acquisition.SearchRequest{SeriesID: serID})
	if err != nil {
		t.Fatalf("AutoSearchAndGrab: %v", err)
	}
	if res.Grabbed != 2 {
		t.Fatalf("AutoSearchAndGrab Grabbed = %d, want 2 (Ch.90 preferred-group upgrade + Ch.91 missing; Ch.92 equal score skipped); titles=%v", res.Grabbed, res.GrabbedTitles)
	}

	assertScoreAwareChapterChecks(t, acqSvc, serID, ch90ID, ch92ID)
}

func setupScoreUpgradeFixture(t *testing.T) (acqSvc *acquisition.Service, serID, ch90ID, ch92ID uuid.UUID) {
	t.Helper()
	ctx := t.Context()

	preferredSrv := newAutoSearchMockServer(t, `
		<div class="row"><a class="ch" href="/c/90">Chapter 90</a><a class="grp">Preferred Scans</a></div>
		<div class="row"><a class="ch" href="/c/92">Chapter 92</a><a class="grp">Preferred Scans</a></div>
	`)
	otherSrv := newAutoSearchMockServer(t, `
		<div class="row"><a class="ch" href="/c/90">Chapter 90</a><a class="grp">Other Scans</a></div>
		<div class="row"><a class="ch" href="/c/91">Chapter 91</a><a class="grp">Other Scans</a></div>
		<div class="row"><a class="ch" href="/c/92">Chapter 92</a><a class="grp">Other Scans</a></div>
	`)

	store, svc := openAutoSearchTestEnv(t, "score-upgrades.db", preferredSrv.Client())
	registerAutoSearchYAMLIndexer(t, svc, "preferred-scans", "Preferred Scans", preferredSrv.URL)
	registerAutoSearchYAMLIndexer(t, svc, "other-scans", "Other Scans", otherSrv.URL)

	ser := seedScoreUpgradeSeries(t, store)
	mf90 := mustCreateDirectMediaFile(t, store, ser.ID, "Iron Lantern - Ch. 90.cbz", "Other Scans")
	mf92 := mustCreateDirectMediaFile(t, store, ser.ID, "Iron Lantern - Ch. 92.cbz", "Preferred Scans")

	ch90 := mustCreateMonitoredChapter(t, store, ser.ID, 90, &mf90.ID)
	_ = mustCreateMonitoredChapter(t, store, ser.ID, 91, nil)
	ch92 := mustCreateMonitoredChapter(t, store, ser.ID, 92, &mf92.ID)

	_ = ctx
	return svc, ser.ID, ch90.ID, ch92.ID
}

func openAutoSearchTestEnv(t *testing.T, dbName string, client *http.Client) (*db.Store, *acquisition.Service) {
	t.Helper()
	ctx := t.Context()

	tmpDir := t.TempDir()
	store, err := db.Open(ctx, filepath.Join(tmpDir, dbName))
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
	acqSvc, err := acquisition.NewService(store, cipher, tmpDir, client, client, nil, nil, nil)
	if err != nil {
		t.Fatalf("acquisition.NewService: %v", err)
	}
	if err := acqSvc.EnsureDefaultCBZClient(ctx); err != nil {
		t.Fatalf("EnsureDefaultCBZClient: %v", err)
	}
	return store, acqSvc
}

func seedScoreUpgradeSeries(t *testing.T, store *db.Store) *ent.Series {
	t.Helper()
	ctx := t.Context()

	libSvc, err := library.NewService(ctx, store, nil, nil, nil)
	if err != nil {
		t.Fatalf("library.NewService: %v", err)
	}
	qps, _ := libSvc.ListQualityProfiles(ctx)
	rp, err := libSvc.CreateReleaseProfile(ctx, library.ReleaseProfileInput{
		Name:               "Prefer Scans",
		PreferredLanguages: []string{"en"},
		PreferredGroups:    []string{"Preferred Scans"},
	})
	if err != nil {
		t.Fatalf("CreateReleaseProfile: %v", err)
	}
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "ScoreUpgradeLib",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, err := store.WriteClient().Series.Create().
		SetLibraryID(lib.ID).
		SetQualityProfileID(qps[0].ID).
		SetReleaseProfileID(rp.ID).
		SetSlug("iron-lantern-score").
		SetFolderName("Iron Lantern").
		SetTitleCanonical("Iron Lantern").
		SetGenresJSON([]string{}).
		SetExtraMetaJSON(domain.SeriesExtraMeta{}).
		SetMonitored(true).
		Save(ctx)
	if err != nil {
		t.Fatalf("create series: %v", err)
	}
	return ser
}

func mustCreateDirectMediaFile(t *testing.T, store *db.Store, seriesID uuid.UUID, relPath, group string) *ent.MediaFile {
	t.Helper()
	mf, err := store.WriteClient().MediaFile.Create().
		SetSeriesID(seriesID).
		SetRelativePath(relPath).
		SetFileFormat(mediafile.FileFormatCbz).
		SetQualityTier(mediafile.QualityTierDirectWebChapter).
		SetLanguageCode("en").
		SetScanlatorGroup(group).
		SetSizeBytes(1024).
		Save(t.Context())
	if err != nil {
		t.Fatalf("create mediafile %s: %v", relPath, err)
	}
	return mf
}

func mustCreateMonitoredChapter(t *testing.T, store *db.Store, seriesID uuid.UUID, num float64, mfID *uuid.UUID) *ent.Chapter {
	t.Helper()
	b := store.WriteClient().Chapter.Create().
		SetSeriesID(seriesID).
		SetNumberNumeric(num).
		SetNumberDisplay(domain.FormatChapterNumber(num)).
		SetMonitored(true)
	if mfID != nil {
		b = b.SetMediaFileID(*mfID)
	}
	row, err := b.Save(t.Context())
	if err != nil {
		t.Fatalf("create ch %.0f: %v", num, err)
	}
	return row
}

func assertScoreAwareChapterChecks(t *testing.T, acqSvc *acquisition.Service, seriesID, ch90ID, ch92ID uuid.UUID) {
	t.Helper()
	ctx := t.Context()

	// Single-chapter auto-search on Ch. 92 (already at +3250) must grab 0 (equal/worse score rejected).
	single92, err := acqSvc.AutoSearchAndGrab(ctx, acquisition.SearchRequest{SeriesID: seriesID, ChapterID: &ch92ID})
	if err != nil {
		t.Fatalf("AutoSearchAndGrab(ch92): %v", err)
	}
	if single92.Grabbed != 0 {
		t.Fatalf("AutoSearchAndGrab(ch92) Grabbed = %d, want 0 (equal/worse score must not re-download); titles=%v", single92.Grabbed, single92.GrabbedTitles)
	}

	// Interactive Search on Ch. 92 must transparently reject equal/worse score candidates.
	inter92, err := acqSvc.InteractiveSearch(ctx, acquisition.SearchRequest{SeriesID: seriesID, ChapterID: &ch92ID})
	if err != nil {
		t.Fatalf("InteractiveSearch(ch92): %v", err)
	}
	for _, cand := range inter92.Candidates {
		if cand.Score.Accepted {
			t.Fatalf("InteractiveSearch(ch92) accepted equal/worse candidate %q (score=%d)", cand.Release.Title, cand.Score.Score)
		}
	}

	assertInteractiveUpgradeCh90(t, acqSvc, seriesID, ch90ID)
}

func assertInteractiveUpgradeCh90(t *testing.T, acqSvc *acquisition.Service, seriesID, ch90ID uuid.UUID) {
	t.Helper()
	inter90, err := acqSvc.InteractiveSearch(t.Context(), acquisition.SearchRequest{SeriesID: seriesID, ChapterID: &ch90ID})
	if err != nil {
		t.Fatalf("InteractiveSearch(ch90): %v", err)
	}
	acceptedPref, rejectedOther := false, false
	for _, cand := range inter90.Candidates {
		switch cand.Release.IndexerName {
		case "Preferred Scans":
			if !cand.Score.Accepted {
				t.Fatalf("expected Preferred Scans to be accepted as score upgrade for Ch.90, rejections=%v", cand.Score.Rejections)
			}
			acceptedPref = true
		case "Other Scans":
			if cand.Score.Accepted {
				t.Fatalf("expected Other Scans (+3150 == +3150) to be rejected for Ch.90")
			}
			rejectedOther = true
		}
	}
	if !acceptedPref || !rejectedOther {
		t.Fatalf("expected both Preferred Scans accepted (%t) and Other Scans rejected (%t)", acceptedPref, rejectedOther)
	}
}

func TestAutoSearchVolumePackSkipsEqualOrWorseOwnedPack(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	torznabSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed">
  <channel>
    <item>
      <title>Iron Lantern v01 (Scanlator) [EN] [Other Scans]</title>
      <guid>vol-1-same</guid>
      <link>http://example.invalid/vol1.torrent</link>
      <torznab:attr name="seeders" value="10"/>
    </item>
    <item>
      <title>Iron Lantern v02 (Digital) [EN] [Official]</title>
      <guid>vol-2-upgrade</guid>
      <link>http://example.invalid/vol2.torrent</link>
      <torznab:attr name="seeders" value="10"/>
    </item>
  </channel>
</rss>`))
	}))
	t.Cleanup(torznabSrv.Close)

	store, acqSvc := openAutoSearchTestEnv(t, "vol-upgrades.db", torznabSrv.Client())
	registerMockQBittorrentClient(t, acqSvc)
	if _, err := acqSvc.CreateIndexer(ctx, acquisition.IndexerInput{
		Name:                    "Mock Torznab",
		Kind:                    entindexer.KindTorznab,
		BaseURL:                 torznabSrv.URL,
		APIKey:                  "test-key",
		Enabled:                 true,
		EnableInteractiveSearch: true,
		EnableAutoSearch:        true,
		Priority:                10,
	}); err != nil {
		t.Fatalf("CreateIndexer: %v", err)
	}

	libSvc, _ := library.NewService(ctx, store, nil, nil, nil)
	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, _ := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "VolLib",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	ser, _ := store.WriteClient().Series.Create().
		SetLibraryID(lib.ID).
		SetQualityProfileID(qps[0].ID).
		SetSlug("iron-lantern-vol").
		SetFolderName("Iron Lantern").
		SetTitleCanonical("Iron Lantern").
		SetGenresJSON([]string{}).
		SetExtraMetaJSON(domain.SeriesExtraMeta{}).
		SetMonitored(true).
		Save(ctx)

	// Vol 1 & Vol 2 both already own Scanlator Volume packs (below Official Digital Volume cutoff).
	// Vol 1 candidate is equal score (Scanlator Volume EN -> must be skipped);
	// Vol 2 candidate is higher tier & score (Official Digital Volume EN -> must upgrade).
	for _, vn := range []float64{1, 2} {
		_, _ = store.WriteClient().Volume.Create().
			SetSeriesID(ser.ID).
			SetVolumeNumber(vn).
			SetVolumeDisplay(domain.FormatChapterNumber(vn)).
			SetMonitored(true).
			Save(ctx)
		_, _ = store.WriteClient().MediaFile.Create().
			SetSeriesID(ser.ID).
			SetRelativePath("Iron Lantern v0" + domain.FormatChapterNumber(vn) + ".cbz").
			SetFileFormat(mediafile.FileFormatCbz).
			SetQualityTier(mediafile.QualityTierScanlatorVolume).
			SetLanguageCode("en").
			SetScanlatorGroup("Other Scans").
			SetIsVolumePack(true).
			SetVolumeNumber(vn).
			SetSizeBytes(4096).
			Save(ctx)
	}

	res, err := acqSvc.AutoSearchAndGrab(ctx, acquisition.SearchRequest{SeriesID: ser.ID})
	if err != nil {
		t.Fatalf("AutoSearchAndGrab(volumes): %v", err)
	}
	if res.Grabbed != 1 || !strings.Contains(res.GrabbedTitles[0], "v02") {
		t.Fatalf("AutoSearchAndGrab(volumes) Grabbed=%d titles=%v, want 1 grab (only v02 upgrade, v01 equal skipped)", res.Grabbed, res.GrabbedTitles)
	}
}

func registerMockQBittorrentClient(t *testing.T, acqSvc *acquisition.Service) {
	t.Helper()
	qbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login", "/api/v2/torrents/add":
			_, _ = w.Write([]byte("Ok."))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(qbSrv.Close)

	u, err := url.Parse(qbSrv.URL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	port, _ := strconv.Atoi(portStr)
	if _, err := acqSvc.CreateDownloadClient(t.Context(), acquisition.DownloadClientInput{
		Name:     "Mock qBit",
		Kind:     downloadclient.KindQbittorrent,
		Enabled:  true,
		Priority: 10,
		Host:     host,
		Port:     port,
		Username: "admin",
		Password: "secret",
		Category: "chaptercity",
	}); err != nil {
		t.Fatalf("CreateDownloadClient: %v", err)
	}
}

func TestAutoSearchSkipsHiddenDecimalChapters(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	srv := newAutoSearchMockServer(t, `
		<div class="row"><a class="ch" href="/c/1">Chapter 1</a><a class="grp">Sample Scans</a></div>
		<div class="row"><a class="ch" href="/c/1.5">Chapter 1.5</a><a class="grp">Sample Scans</a></div>
	`)
	store, acqSvc := openAutoSearchTestEnv(t, "hide-dec-autosearch.db", srv.Client())
	registerAutoSearchYAMLIndexer(t, acqSvc, "sample-scans", "Sample Scans", srv.URL)

	libSvc, _ := library.NewService(ctx, store, nil, nil, nil)
	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, _ := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "DecSearchLib",
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	hideTrue := true
	ser, _ := store.WriteClient().Series.Create().
		SetLibraryID(lib.ID).
		SetQualityProfileID(qps[0].ID).
		SetSlug("iron-lantern-hide-dec").
		SetFolderName("Iron Lantern").
		SetTitleCanonical("Iron Lantern").
		SetGenresJSON([]string{}).
		SetExtraMetaJSON(domain.SeriesExtraMeta{}).
		SetMonitored(true).
		SetHideDecimalChapters(hideTrue).
		Save(ctx)

	_ = mustCreateMonitoredChapter(t, store, ser.ID, 1, nil)
	_ = mustCreateMonitoredChapter(t, store, ser.ID, 1.5, nil)

	res, err := acqSvc.AutoSearchAndGrab(ctx, acquisition.SearchRequest{SeriesID: ser.ID})
	if err != nil {
		t.Fatalf("AutoSearchAndGrab: %v", err)
	}
	if res.Grabbed != 1 || !strings.Contains(res.GrabbedTitles[0], "Ch.1 ") {
		t.Fatalf("AutoSearchAndGrab Grabbed=%d titles=%v, want 1 grab (only Ch.1; hidden Ch.1.5 skipped)", res.Grabbed, res.GrabbedTitles)
	}
}
