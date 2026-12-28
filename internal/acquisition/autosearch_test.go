package acquisition_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	ccrypto "github.com/ddervisis/ChapterCity/internal/crypto"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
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
