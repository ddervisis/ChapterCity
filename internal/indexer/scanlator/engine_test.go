package scanlator_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/indexer/scanlator"
)

func TestScanlatorEngineMangaStreamAndNextJS(t *testing.T) {
	t.Parallel()

	msServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<div class="listupd"><div class="bs"><div class="bsx"><a href="/series/starlight" title="Starlight Almanac"><img src="/covers/starlight.jpg"/></a></div></div></div>`))
		case "/series/starlight":
			_, _ = w.Write([]byte(`<ul id="chapterlist">
				<li data-num="2"><a href="/read/starlight-2"><span class="chapternum">Chapter 2</span><span class="chapterdate">2026-12-20</span></a></li>
				<li data-num="1"><a href="/read/starlight-1"><span class="chapternum">Chapter 1</span><span class="chapterdate">2026-12-10</span></a></li>
			</ul>`))
		case "/read/starlight-2":
			_, _ = w.Write([]byte(`<div id="readerarea"><img data-src="/img/01.webp"/><img data-src="/img/02.webp"/></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(msServer.Close)

	rawYAML := []byte("schema_version: 1\nid: sample-ms\nname: Sample MS\nbase_url: " + msServer.URL + "\npreset: mangastream\nrate_limit_ms: 1\npages:\n  image_headers:\n    Referer: \"{{chapter_url}}\"\n")
	def, err := scanlator.ParseDefinition(rawYAML)
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}

	eng := scanlator.NewEngine(msServer.Client())
	report := eng.RunTestWithProgress(t.Context(), def, "Starlight", scanlator.BrowserProxies{}, nil)
	if report.Error != "" || len(report.SeriesHits) != 1 || len(report.SampleChapters) != 2 || report.SamplePages != 2 {
		t.Fatalf("RunTest unexpected report: %+v", report)
	}

	adapter := &scanlator.Adapter{IndexerID: "idx-ms", IndexerName: "Sample MS", Def: def, Engine: eng}
	ch2 := 2.0
	rels, err := adapter.Search(t.Context(), indexer.SearchQuery{SeriesTitle: "Starlight Almanac", ChapterNumber: &ch2})
	if err != nil || len(rels) != 1 {
		t.Fatalf("Adapter.Search = %+v, err=%v", rels, err)
	}
	assertMangaStreamRelease(t, rels[0], msServer.URL+"/read/starlight-2")
}

func assertMangaStreamRelease(t *testing.T, rel indexer.Release, wantURL string) {
	t.Helper()
	if rel.DownloadURL != wantURL {
		t.Fatalf("DownloadURL = %q, want %q", rel.DownloadURL, wantURL)
	}
	if rel.LanguageCode != "en" || rel.ScanlatorGroup != "Sample MS" {
		t.Fatalf("unset language/group should fall back to definition defaults, got lang=%q group=%q", rel.LanguageCode, rel.ScanlatorGroup)
	}
	if rel.ImageHeaders["Referer"] != wantURL {
		t.Fatalf("expected templated Referer header, got %+v", rel.ImageHeaders)
	}
}

func TestScanlatorEngineNextDataExtraction(t *testing.T) {
	t.Parallel()

	nextSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/series":
			_, _ = w.Write([]byte(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"series":[{"title":"Iron Lantern","url":"/s/iron-lantern","slug":"iron-lantern"}]}}}</script>`))
		case "/s/iron-lantern":
			_, _ = w.Write([]byte(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"chapters":[{"chapter":"5","title":"Dawn","url":"/c/5","published_at":"2026-12-22"}]}}}</script>`))
		case "/c/5":
			_, _ = w.Write([]byte(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"chapter":{"images":[{"url":"https://cdn.example/1.jpg"},{"url":"https://cdn.example/2.jpg"},{"url":"https://cdn.example/3.jpg"}]}}}}</script>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(nextSrv.Close)

	rawYAML := []byte("schema_version: 1\nid: sample-next\nname: Sample Next\nbase_url: " + nextSrv.URL + "\npreset: nextjs_json\nrate_limit_ms: 1\n")
	def, err := scanlator.ParseDefinition(rawYAML)
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}

	eng := scanlator.NewEngine(nextSrv.Client())
	report := eng.RunTestWithProgress(t.Context(), def, "Iron Lantern", scanlator.BrowserProxies{}, nil)
	if report.Error != "" || len(report.SeriesHits) != 1 || len(report.SampleChapters) != 1 || report.SamplePages != 3 {
		t.Fatalf("Next.js RunTest failed: %+v", report)
	}
}

func TestStoreThreeTierPrecedenceAndManifestSync(t *testing.T) {
	t.Parallel()

	syncedYAML := []byte("schema_version: 1\nid: remote-site\nname: Remote Site v1\nbase_url: https://remote.example\npreset: madara\n")
	sum := sha256.Sum256(syncedYAML)
	goodHash := hex.EncodeToString(sum[:])

	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(scanlator.Manifest{
				SchemaVersion: 1,
				Definitions: []scanlator.ManifestEntry{
					{ID: "remote-site", Version: "1.0", URL: "/defs/remote-site.yaml", SHA256: goodHash},
					{ID: "tampered-site", Version: "1.0", URL: "/defs/remote-site.yaml", SHA256: "0000000000000000000000000000000000000000000000000000000000000000"},
				},
			})
		case "/defs/remote-site.yaml":
			_, _ = w.Write(syncedYAML)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(manifestSrv.Close)

	store, err := scanlator.NewStore(t.TempDir(), manifestSrv.Client())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Fresh store starts empty with no embedded example templates.
	if defs := store.List(); len(defs) != 0 {
		t.Fatalf("fresh store len(List()) = %d, want 0", len(defs))
	}

	// Sync manifest verifies SHA-256 and skips tampered entry.
	res, err := store.SyncManifest(t.Context(), manifestSrv.URL+"/manifest.json")
	if err != nil {
		t.Fatalf("SyncManifest: %v", err)
	}
	if res.Synced != 1 || res.Skipped != 1 {
		t.Fatalf("SyncManifest = %+v, want Synced=1 Skipped=1", res)
	}
	assertStoreDef(t, store, "remote-site", scanlator.TierSynced, "Remote Site v1")

	// Custom override wins over synced definition and survives DeleteCustom revert.
	customYAML := []byte("schema_version: 1\nid: remote-site\nname: Custom Override\nbase_url: https://custom.example\npreset: madara\n")
	if _, err := store.SaveCustom(customYAML); err != nil {
		t.Fatalf("SaveCustom: %v", err)
	}
	assertStoreDef(t, store, "remote-site", scanlator.TierCustom, "Custom Override")

	if err := store.DeleteCustom("remote-site"); err != nil {
		t.Fatalf("DeleteCustom: %v", err)
	}
	assertStoreDef(t, store, "remote-site", scanlator.TierSynced, "Remote Site v1")

	// Explicit dedupe: false overrides preset default true.
	noDedupeDef, err := scanlator.ParseDefinition([]byte("schema_version: 1\nid: no-dedupe\nname: No Dedupe\nbase_url: https://scans.example\npreset: mangastream\nchapters:\n  dedupe: false\npages:\n  dedupe: false\n"))
	if err != nil {
		t.Fatalf("ParseDefinition(dedupe:false): %v", err)
	}
	if noDedupeDef.Chapters.DedupeEnabled() || noDedupeDef.Pages.DedupeEnabled() {
		t.Fatal("explicit dedupe: false was overwritten by preset default")
	}
}

func newManifestTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	alphaYAML := []byte("schema_version: 1\nid: alpha-source\nname: Alpha Source\nbase_url: https://alpha.example\npreset: madara\n")
	betaYAML := []byte("schema_version: 1\nid: beta-source\nname: Beta Source\nbase_url: https://beta.example\npreset: mangastream\n")
	alphaSum := sha256.Sum256(alphaYAML)
	betaSum := sha256.Sum256(betaYAML)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(scanlator.Manifest{
				SchemaVersion: 1,
				Definitions: []scanlator.ManifestEntry{
					{ID: "alpha-source", Name: "Alpha Source", Language: "en", BaseURL: "https://alpha.example", Preset: "madara", URL: "sources/alpha-source.yaml", SHA256: hex.EncodeToString(alphaSum[:])},
					{ID: "beta-source", Name: "Beta Source", Language: "en", BaseURL: "https://beta.example", Preset: "mangastream", URL: "sources/beta-source.yaml", SHA256: hex.EncodeToString(betaSum[:])},
				},
			})
		case "/sources/alpha-source.yaml":
			_, _ = w.Write(alphaYAML)
		case "/sources/beta-source.yaml":
			_, _ = w.Write(betaYAML)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestManifestSelectionFiltering(t *testing.T) {
	t.Parallel()

	srv := newManifestTestServer(t)
	store, err := scanlator.NewStore(t.TempDir(), srv.Client())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	manifest, err := store.FetchManifest(t.Context(), srv.URL+"/manifest.json")
	if err != nil || len(manifest.Definitions) != 2 || manifest.Definitions[0].DisplayName() != "Alpha Source" {
		t.Fatalf("FetchManifest = %+v, err=%v", manifest, err)
	}

	// Default (no selected.json) syncs both sources.
	res, err := store.SyncManifest(t.Context(), srv.URL+"/manifest.json")
	if err != nil || res.Synced != 2 || res.Removed != 0 {
		t.Fatalf("initial SyncManifest = %+v, err=%v", res, err)
	}

	// Narrow selection to alpha-source only -> beta-source pruned from synced/.
	if err := store.SaveSelection([]string{"alpha-source"}); err != nil {
		t.Fatalf("SaveSelection: %v", err)
	}
	res, err = store.SyncManifest(t.Context(), srv.URL+"/manifest.json")
	if err != nil || res.Synced != 1 || res.Removed != 1 {
		t.Fatalf("filtered SyncManifest = %+v, err=%v", res, err)
	}
	assertStoreDef(t, store, "alpha-source", scanlator.TierSynced, "Alpha Source")
	if _, ok := store.Get("beta-source"); ok {
		t.Fatal("expected beta-source to be pruned after deselection")
	}
}

func TestHTMLInJSONChaptersExtraction(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chapters-json" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rows_html": `<a class="row" href="/read/12" data-ch="Chapter 12">Ch 12</a>`,
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	def, err := scanlator.ParseDefinition([]byte(`
schema_version: 1
id: json-html-test
name: JSON HTML Test
base_url: ` + srv.URL + `
preset: generic_html
rate_limit_ms: 1
chapters:
  request:
    method: GET
    path: "{{series_url}}"
  mode: html
  html_json_path: rows_html
  list_selector: "a.row"
  number:
    attr: data-ch
    filters:
      - name: parse_chapter_number
  url:
    attr: href
    filters:
      - name: url_resolve
`))
	if err != nil {
		t.Fatalf("ParseDefinition(html_json_path): %v", err)
	}
	eng := scanlator.NewEngine(srv.Client())
	chapters, err := eng.ListChaptersWithProxies(t.Context(), def, srv.URL+"/chapters-json", scanlator.BrowserProxies{})
	if err != nil || len(chapters) != 1 || chapters[0].NumberDisplay != "12" {
		t.Fatalf("ListChapters(html_json_path) = %+v, err=%v", chapters, err)
	}
}

func newAggregatorTestServer(t *testing.T, pageRequests, lastWait *int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/flare":
			var req struct {
				URL           string `json:"url"`
				WaitInSeconds int    `json:"waitInSeconds"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			*lastWait = req.WaitInSeconds
			html := `<div class="row"><a class="ch" href="/c/1">Ch.1</a><a class="grp is-official">OfficialPub</a></div>`
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "ok",
				"solution": map[string]any{"status": 200, "response": html},
			})
		case "/series/starlight":
			*pageRequests++
			if r.URL.Query().Get("page") == "2" {
				_, _ = w.Write([]byte(`<div class="row"><a class="ch" href="/c/8-off">Ch.8</a><a class="grp is-official">OfficialPub</a></div>`))
				return
			}
			_, _ = w.Write([]byte(`
				<div class="row"><a class="ch" href="/c/10-fan">Ch.10</a><a class="grp">AlphaGroup</a></div>
				<div class="row"><a class="ch" href="/c/10-off">Ch.10</a><a class="grp is-official">OfficialPub</a></div>
				<div class="row"><a class="ch" href="/c/9-fan">Ch.9</a><a class="grp">BetaGroup</a></div>
			`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAggregatorMultiGroupOfficialPaginationAndRenderJS(t *testing.T) {
	t.Parallel()

	var pageRequests, lastWait int
	aggSrv := newAggregatorTestServer(t, &pageRequests, &lastWait)

	def, err := scanlator.ParseDefinition([]byte(`
schema_version: 1
id: sample-aggregator
name: Sample Aggregator
base_url: ` + aggSrv.URL + `
preset: generic_html
rate_limit_ms: 1
chapters:
  request:
    method: GET
    path: "{{series_url}}"
  mode: html
  list_selector: "div.row"
  number:
    selector: "a.ch"
    filters:
      - name: parse_chapter_number
  url:
    selector: "a.ch"
    attr: href
    filters:
      - name: url_resolve
  group:
    selector: "a.grp"
    filters:
      - name: trim
  is_official_selector: "a.grp.is-official"
  page_param: page
  max_pages: 5
`))
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}

	eng := scanlator.NewEngine(aggSrv.Client())
	targetCh10 := 10.0
	entries, err := eng.ListChaptersForTargetWithProxies(t.Context(), def, aggSrv.URL+"/series/starlight", &targetCh10, scanlator.BrowserProxies{})
	if err != nil {
		t.Fatalf("ListChaptersForTarget(10): %v", err)
	}
	// Early-stop after page 1 (lowest ch on page 1 is 9 < 10); both AlphaGroup and OfficialPub for Ch.10 survive dedupe.
	if pageRequests != 1 || len(entries) != 3 {
		t.Fatalf("pageRequests=%d len(entries)=%d, want 1 and 3 (%+v)", pageRequests, len(entries), entries)
	}
	if !entries[1].IsOfficial || entries[1].Group != "OfficialPub" {
		t.Fatalf("entries[1] = %+v, want OfficialPub IsOfficial=true", entries[1])
	}

	// RenderJS routes directly through FlareSolverr with waitInSeconds.
	def.RenderJS = true
	def.RenderWaitMS = 3500
	flare := &indexer.FlareSolverrClient{Endpoint: aggSrv.URL + "/flare", HTTPClient: aggSrv.Client(), AllowPrivateTargets: true}
	rendered, err := eng.ListChaptersWithProxies(t.Context(), def, aggSrv.URL+"/series/starlight", scanlator.BrowserProxies{Flare: flare})
	if err != nil || len(rendered) != 1 || !rendered[0].IsOfficial || lastWait != 4 {
		t.Fatalf("RenderJS ListChapters = %+v, lastWait=%d, err=%v", rendered, lastWait, err)
	}

	// Production SSRF guard blocks loopback/private targets BEFORE forwarding to FlareSolverr or CDP.
	prodFlare := &indexer.FlareSolverrClient{Endpoint: aggSrv.URL + "/flare", HTTPClient: aggSrv.Client()}
	if _, err := eng.ListChaptersWithProxies(t.Context(), def, "http://127.0.0.1/internal", scanlator.BrowserProxies{Flare: prodFlare}); err == nil {
		t.Fatal("expected SSRF guard to block loopback target before FlareSolverr")
	}
	prodCDP := &indexer.CDPClient{Endpoint: aggSrv.URL, HTTPClient: aggSrv.Client()}
	if _, err := eng.ListChaptersWithProxies(t.Context(), def, "http://169.254.169.254/latest/meta-data", scanlator.BrowserProxies{CDP: prodCDP}); err == nil {
		t.Fatal("expected SSRF guard to block cloud metadata target before CDP")
	}
}

func TestPaginationInterpolationBinarySearchAndBoundaries(t *testing.T) {
	t.Parallel()

	// Simulate a 60-page descending aggregator (Ch. 120 down to Ch. 1, 2 chapters per page; Ch. 1 split across p.59 & p.60).
	var requestedPages []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := 1
		if raw := r.URL.Query().Get("page"); raw != "" {
			_, _ = json.Marshal(raw)
			if parsed, err := parsePositiveIntForTest(raw); err == nil {
				p = parsed
			}
		}
		requestedPages = append(requestedPages, p)

		var html string
		switch p {
		case 60:
			html = `<div class="row"><a class="ch" href="/c/1-off">Ch.1</a><a class="grp is-official">OfficialPub</a></div>` +
				`<div class="row"><a class="ch" href="/c/1-fan2">Ch.1</a><a class="grp">BetaGroup</a></div>`
		case 59:
			html = `<div class="row"><a class="ch" href="/c/2-fan">Ch.2</a><a class="grp">AlphaGroup</a></div>` +
				`<div class="row"><a class="ch" href="/c/1-fan1">Ch.1</a><a class="grp">AlphaGroup</a></div>`
		default:
			hi := 121 - (p-1)*2
			lo := max(hi-1, 2)
			html = `<div class="row"><a class="ch" href="/c/` + itoaTest(hi) + `">Ch.` + itoaTest(hi) + `</a><a class="grp">AlphaGroup</a></div>` +
				`<div class="row"><a class="ch" href="/c/` + itoaTest(lo) + `">Ch.` + itoaTest(lo) + `</a><a class="grp">AlphaGroup</a></div>`
		}
		html += `<span class="hint">Showing 1 to 2 of 120 items</span>`
		_, _ = w.Write([]byte(html))
	}))
	t.Cleanup(srv.Close)

	def, err := scanlator.ParseDefinition([]byte(`
schema_version: 1
id: paged-agg
name: PagedAgg
base_url: ` + srv.URL + `
preset: generic_html
rate_limit_ms: 1
chapters:
  request:
    method: GET
    path: "{{series_url}}"
  mode: html
  list_selector: "div.row"
  number:
    selector: "a.ch"
    filters:
      - name: parse_chapter_number
  url:
    selector: "a.ch"
    attr: href
    filters:
      - name: url_resolve
  group:
    selector: "a.grp"
  is_official_selector: "a.grp.is-official"
  page_param: page
  max_pages: 10
  total_items_selector: "span.hint"
  total_items_regex: 'of\s+(\d+)\s+items'
`))
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}

	eng := scanlator.NewEngine(srv.Client())
	target1 := 1.0
	entries, err := eng.ListChaptersForTargetWithProxies(t.Context(), def, srv.URL+"/series/epic", &target1, scanlator.BrowserProxies{})
	if err != nil {
		t.Fatalf("ListChaptersForTarget(1): %v", err)
	}
	// Should jump from page 1 -> page 60 (interpolation!) -> expand left to page 59 for split Ch.1 (3 requests total, NOT 60!).
	if len(requestedPages) > 4 {
		t.Fatalf("expected <=4 requests via interpolation+binary search, got %d (%v)", len(requestedPages), requestedPages)
	}
	ch1Count := 0
	for _, ch := range entries {
		if ch.NumberNumeric != nil && *ch.NumberNumeric == 1 {
			ch1Count++
		}
	}
	if ch1Count != 3 {
		t.Fatalf("ch1Count = %d, want 3 (all groups across pages 59 & 60); entries=%+v", ch1Count, entries)
	}
}

func parsePositiveIntForTest(s string) (int, error) {
	var n int
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, os.ErrInvalid
		}
		n = n*10 + int(r-'0')
	}
	return n, nil
}

func itoaTest(n int) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

func TestLocalManifestPathSyncAndTraversalGuard(t *testing.T) {
	t.Parallel()

	manifestDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(manifestDir, "sources"), 0o750); err != nil {
		t.Fatalf("mkdir sources: %v", err)
	}
	localYAML := []byte("schema_version: 1\nid: local-source\nname: Local Source\nbase_url: https://local.example\npreset: madara\n")
	if err := os.WriteFile(filepath.Join(manifestDir, "sources", "local-source.yaml"), localYAML, 0o600); err != nil {
		t.Fatalf("write local yaml: %v", err)
	}
	sum := sha256.Sum256(localYAML)

	manifestBytes, err := json.Marshal(scanlator.Manifest{
		SchemaVersion: 1,
		Definitions: []scanlator.ManifestEntry{
			{ID: "local-source", Name: "Local Source", URL: "sources/local-source.yaml", SHA256: hex.EncodeToString(sum[:])},
			{ID: "escape-source", Name: "Escape Attempt", URL: "../outside.yaml", SHA256: hex.EncodeToString(sum[:])},
		},
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	manifestPath := filepath.Join(manifestDir, "manifest.json")
	if err := os.WriteFile(manifestPath, manifestBytes, 0o600); err != nil {
		t.Fatalf("write manifest.json: %v", err)
	}

	// Reject non-HTTP unknown schemes while accepting file:// and local paths.
	if err := scanlator.ValidateManifestLocation("ftp://example.com/manifest.json"); err == nil {
		t.Fatal("expected ftp:// manifest location to be rejected")
	}

	store, err := scanlator.NewStore(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Sync via direct directory path (auto-appends manifest.json); os.Root blocks ../outside.yaml.
	res, err := store.SyncManifest(t.Context(), manifestDir)
	if err != nil || res.Synced != 1 || res.Skipped != 1 {
		t.Fatalf("local dir SyncManifest = %+v, err=%v", res, err)
	}
	assertStoreDef(t, store, "local-source", scanlator.TierSynced, "Local Source")

	// file:// URI also works identically.
	m, err := store.FetchManifest(t.Context(), "file://"+manifestPath)
	if err != nil || len(m.Definitions) != 2 {
		t.Fatalf("FetchManifest(file://) = %+v, err=%v", m, err)
	}
}

func TestAdapterMirrorFailoverOnSearchAndPages(t *testing.T) {
	t.Parallel()

	brokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "mirror down", http.StatusBadGateway)
	}))
	t.Cleanup(brokenSrv.Close)

	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<div class="listupd"><div class="bs"><div class="bsx"><a href="/series/starlight" title="Starlight Almanac"><img src="/c.jpg"/></a></div></div></div>`))
		case "/series/starlight":
			_, _ = w.Write([]byte(`<ul id="chapterlist"><li data-num="1"><a href="/read/starlight-1"><span class="chapternum">Chapter 1</span></a></li></ul>`))
		case "/read/starlight-1":
			_, _ = w.Write([]byte(`<div id="readerarea"><img data-src="/img/01.webp"/></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(healthySrv.Close)

	def, err := scanlator.ParseDefinition([]byte(`
schema_version: 1
id: mirror-test
name: MirrorTest
base_url: ` + brokenSrv.URL + `
mirrors:
  - ` + healthySrv.URL + `
  - ` + brokenSrv.URL + `/
preset: mangastream
rate_limit_ms: 1
`))
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}
	if len(def.Mirrors) != 1 || def.Mirrors[0] != healthySrv.URL {
		t.Fatalf("deduped mirrors = %v, want [%s]", def.Mirrors, healthySrv.URL)
	}

	adapter := &scanlator.Adapter{
		IndexerID:   "idx-mirror",
		IndexerName: "MirrorTest",
		Def:         def,
		Engine:      scanlator.NewEngine(healthySrv.Client()),
	}

	var phases []string
	releases, err := adapter.Search(t.Context(), indexer.SearchQuery{
		SeriesTitle: "Starlight Almanac",
		OnProgress:  func(p string) { phases = append(phases, p) },
	})
	if err != nil || len(releases) != 1 {
		t.Fatalf("failover Search = %+v, err=%v", releases, err)
	}
	if len(phases) == 0 {
		t.Fatal("expected progress phase callbacks during failover search")
	}

	// FetchChapterPages also fails over when chapter URL points at the broken mirror.
	pages, err := adapter.FetchChapterPages(t.Context(), brokenSrv.URL+"/read/starlight-1")
	if err != nil || len(pages) != 1 {
		t.Fatalf("failover FetchChapterPages = %+v, err=%v", pages, err)
	}
}

const testBetaSourceName = "Beta Source"

type manifestDiffFixture struct {
	mu        sync.Mutex
	yamlHits  int
	alphaYAML []byte
	betaYAML  []byte
	dropBeta  bool
	srv       *httptest.Server
}

func newManifestDiffFixture(t *testing.T) *manifestDiffFixture {
	t.Helper()
	f := &manifestDiffFixture{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/manifest.json":
			aSum := sha256.Sum256(f.alphaYAML)
			defs := []scanlator.ManifestEntry{
				{ID: "alpha-source", Name: "Alpha Source", URL: "defs/alpha.yaml", SHA256: hex.EncodeToString(aSum[:])},
			}
			if !f.dropBeta {
				bSum := sha256.Sum256(f.betaYAML)
				defs = append(defs, scanlator.ManifestEntry{
					ID: "beta-source", Name: testBetaSourceName, URL: "defs/beta.yaml", SHA256: hex.EncodeToString(bSum[:]),
				})
			}
			_ = json.NewEncoder(w).Encode(scanlator.Manifest{SchemaVersion: 1, Definitions: defs})
		case "/defs/alpha.yaml":
			f.yamlHits++
			_, _ = w.Write(f.alphaYAML)
		case "/defs/beta.yaml":
			f.yamlHits++
			_, _ = w.Write(f.betaYAML)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	f.alphaYAML = []byte("schema_version: 1\nid: alpha-source\nname: Alpha Source\nbase_url: " + f.srv.URL + "\npreset: madara\n")
	f.betaYAML = []byte("schema_version: 1\nid: beta-source\nname: " + testBetaSourceName + "\nbase_url: " + f.srv.URL + "\npreset: mangastream\n")
	return f
}

func assertSyncSummary(t *testing.T, label string, res *scanlator.SyncResult, err error, wantSummary string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: unexpected err=%v (res=%+v)", label, err, res)
	}
	if got := res.FormatSummary(); got != wantSummary {
		t.Fatalf("%s: FormatSummary = %q, want %q (res=%+v)", label, got, wantSummary, res)
	}
}

func TestManifestSyncChangeDetectionAndFastPath(t *testing.T) {
	t.Parallel()

	fx := newManifestDiffFixture(t)
	store, err := scanlator.NewStore(t.TempDir(), fx.srv.Client())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	manifestURL := fx.srv.URL + "/manifest.json"

	// 1. Initial sync fetches both YAMLs and records both as Added.
	res1, err := store.SyncManifest(t.Context(), manifestURL)
	assertSyncSummary(t, "initial sync", res1, err, "Definitions synced: added Alpha Source, Beta Source.")
	if fx.yamlHits != 2 || res1.Unchanged != 0 {
		t.Fatalf("initial sync hits=%d unchanged=%d, want 2/0", fx.yamlHits, res1.Unchanged)
	}

	// 2. Re-sync with identical manifest skips all YAML HTTP fetches and reports up to date.
	res2, err := store.SyncManifest(t.Context(), manifestURL)
	assertSyncSummary(t, "unchanged sync", res2, err, "All 2 definition(s) already up to date.")
	if fx.yamlHits != 2 {
		t.Fatalf("unchanged sync should skip HTTP YAML fetches, got yamlHits=%d", fx.yamlHits)
	}

	// 3. Modify beta-source AND add a custom override -> only beta fetched, reported Updated + ShadowedByCustom.
	if _, err := store.SaveCustom(fx.betaYAML); err != nil {
		t.Fatalf("SaveCustom: %v", err)
	}
	fx.mu.Lock()
	fx.betaYAML = []byte("schema_version: 1\nid: beta-source\nname: " + testBetaSourceName + "\nbase_url: " + fx.srv.URL + "\npreset: mangastream\nrate_limit_ms: 900\n")
	fx.mu.Unlock()

	res3, err := store.SyncManifest(t.Context(), manifestURL)
	assertSyncSummary(t, "updated sync", res3, err, "Definitions synced: updated Beta Source (1 unchanged). Note: Beta Source overridden by custom YAML.")
	if fx.yamlHits != 3 {
		t.Fatalf("expected only 1 YAML fetch for modified beta, got yamlHits=%d", fx.yamlHits)
	}

	// 4. Remove beta-source from manifest -> pruned and reported by display name.
	fx.mu.Lock()
	fx.dropBeta = true
	fx.mu.Unlock()
	res4, err := store.SyncManifest(t.Context(), manifestURL)
	assertSyncSummary(t, "removed sync", res4, err, "Definitions synced: removed Beta Source (1 unchanged).")
	if res4.Removed != 1 {
		t.Fatalf("removed sync Removed = %d, want 1", res4.Removed)
	}
}

func TestSyncResultFormatSummary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		res  *scanlator.SyncResult
		want string
	}{
		{name: "nil result", res: nil, want: "No definitions synced."},
		{name: "empty result", res: &scanlator.SyncResult{}, want: "No definitions synced."},
		{name: "all up to date", res: &scanlator.SyncResult{Unchanged: 8, Synced: 8}, want: "All 8 definition(s) already up to date."},
		{
			name: "added updated removed skipped with truncation",
			res: &scanlator.SyncResult{
				Added:            []string{"A", "B", "C", "D", "E", "F"},
				Updated:          []string{"SampleScans"},
				Removed:          1,
				RemovedNames:     []string{"OldScans"},
				ShadowedByCustom: []string{"SampleScans"},
				Unchanged:        3,
				Skipped:          1,
			},
			want: "Definitions synced: added A, B, C, D and 2 more; updated SampleScans; removed OldScans; 1 skipped (3 unchanged). Note: SampleScans overridden by custom YAML.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.res.FormatSummary(); got != tc.want {
				t.Fatalf("FormatSummary() = %q, want %q", got, tc.want)
			}
		})
	}
}

func assertStoreDef(t *testing.T, store *scanlator.Store, id string, wantTier scanlator.DefinitionTier, wantName string) {
	t.Helper()
	got, ok := store.Get(id)
	if !ok || got.Tier != wantTier || got.Def.Name != wantName {
		t.Fatalf("store.Get(%q) = %+v (ok=%t), want tier=%s name=%q", id, got, ok, wantTier, wantName)
	}
}

func TestAdapterSearchRejectsUnrelatedSeriesAndUsesAlias(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			q := strings.ToLower(r.URL.Query().Get("q"))
			switch {
			case strings.Contains(q, "lantern of iron"):
				_, _ = w.Write([]byte(`<div class="card"><a href="/series/lantern">The Lantern of Iron</a></div>`))
			default:
				// Simulate a site returning unrelated "Popular / Latest" cards when a title is missing.
				_, _ = w.Write([]byte(`<div class="card"><a href="/series/unrelated">Completely Unrelated Chronicle of Another Realm</a></div>`))
			}
		case "/series/lantern":
			_, _ = w.Write([]byte(`<div class="ch"><a href="/read/lantern-2">Chapter 2</a></div>`))
		case "/series/unrelated":
			_, _ = w.Write([]byte(`<div class="ch"><a href="/read/unrelated-2">Chapter 2</a></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	defYAML := `schema_version: 1
id: strict-match-test
name: Strict Match Scans
base_url: ` + srv.URL + `
preset: generic_html
rate_limit_ms: 1
search:
  request:
    path: "/search?q={{query}}"
  mode: html
  list_selector: "div.card"
  title:
    selector: "a"
  url:
    selector: "a"
    attr: href
    filters:
      - name: url_resolve
chapters:
  request:
    path: "{{series_url}}"
  mode: html
  list_selector: "div.ch"
  number:
    selector: "a"
    filters:
      - name: parse_chapter_number
  url:
    selector: "a"
    attr: href
    filters:
      - name: url_resolve
pages:
  request:
    path: "{{chapter_url}}"
  mode: html
  image_selector: "img"
  image_attr: src
`
	def, err := scanlator.ParseDefinition([]byte(defYAML))
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}
	adapter := &scanlator.Adapter{
		IndexerID:   "idx-strict",
		IndexerName: "Strict Match Scans",
		Def:         def,
		Engine:      scanlator.NewEngine(srv.Client()),
	}

	ch2 := 2.0
	// 1. Site returns only unrelated fallback cards -> must return 0 releases, never the wrong series.
	none, err := adapter.Search(t.Context(), indexer.SearchQuery{
		SeriesTitle:   "Iron Lantern",
		ChapterNumber: &ch2,
	})
	if err != nil {
		t.Fatalf("Search unrelated err = %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("Search returned unrelated series: %+v, want 0 releases", none)
	}

	// 2. Primary query returns unrelated fallback cards, alias query matches with leading article ("The Lantern of Iron").
	matched, err := adapter.Search(t.Context(), indexer.SearchQuery{
		SeriesTitle:   "Iron Lantern",
		Aliases:       []string{"Lantern of Iron"},
		ChapterNumber: &ch2,
	})
	if err != nil {
		t.Fatalf("Search alias err = %v", err)
	}
	if len(matched) != 1 || !strings.Contains(matched[0].Title, "The Lantern of Iron") {
		t.Fatalf("Search alias = %+v, want 1 match for The Lantern of Iron", matched)
	}
}

func TestScanlatorSeasonEpisodeResetNormalization(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			_, _ = w.Write([]byte(`<div class="card"><a href="/series/iron-lantern">Iron Lantern</a></div>`))
		case "/series/iron-lantern":
			_, _ = w.Write([]byte(`
				<div class="ch"><a href="/c/s2-72">S2- Episode 72</a></div>
				<div class="ch"><a href="/c/s2-1">S2 - Episode 1</a></div>
				<div class="ch"><a href="/c/s1-206.5">S1 - Episode 206.5</a></div>
				<div class="ch"><a href="/c/s1-206">S1 - Episode 206</a></div>
				<div class="ch"><a href="/c/s1-3">S1 - Episode 3</a></div>
				<div class="ch"><a href="/c/s1-2">S1 - Episode 2</a></div>
				<div class="ch"><a href="/c/s1-1">S1 - Episode 1</a></div>
			`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	defYAML := `schema_version: 1
id: season-test
name: Season Test Scans
base_url: ` + srv.URL + `
preset: generic_html
search:
  request:
    path: "/search?q={{query}}"
  mode: html
  list_selector: "div.card"
  title:
    selector: "a"
  url:
    selector: "a"
    attr: href
    filters:
      - name: url_resolve
chapters:
  request:
    path: "{{series_url}}"
  mode: html
  list_selector: "div.ch"
  number:
    selector: "a"
    filters:
      - name: trim
      - name: parse_chapter_number
  title:
    selector: "a"
    filters:
      - name: trim
  url:
    selector: "a"
    attr: href
    filters:
      - name: url_resolve
pages:
  request:
    path: "{{chapter_url}}"
  mode: html
  image_selector: "img"
  image_attr: src
`
	def, err := scanlator.ParseDefinition([]byte(defYAML))
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}
	adapter := &scanlator.Adapter{
		IndexerID:   "idx-season",
		IndexerName: "Season Test Scans",
		Def:         def,
		Engine:      scanlator.NewEngine(srv.Client()),
	}

	checks := []struct {
		target float64
		want   string
	}{
		{1, "/c/s1-1"},
		{2, "/c/s1-2"},
		{3, "/c/s1-3"},
		{206, "/c/s1-206"},
		{206.5, "/c/s1-206.5"},
		{207, "/c/s2-1"},
		{278, "/c/s2-72"},
	}
	const titleLantern = "Iron Lantern"
	for _, tc := range checks {
		ch := tc.target
		hits, sErr := adapter.Search(t.Context(), indexer.SearchQuery{
			SeriesTitle:   titleLantern,
			ChapterNumber: &ch,
		})
		if sErr != nil {
			t.Fatalf("Search(ch=%v): %v", tc.target, sErr)
		}
		if len(hits) != 1 || !strings.HasSuffix(hits[0].DownloadURL, tc.want) {
			t.Fatalf("Search(ch=%v) = %+v, want 1 hit ending in %q", tc.target, hits, tc.want)
		}
	}

	assertSeasonHintOffsetsAndNoDoubleOffset(t, def, titleLantern)
}

func assertSeasonHintOffsetsAndNoDoubleOffset(t *testing.T, baseDef scanlator.Definition, title string) {
	t.Helper()

	s2OnlySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			_, _ = w.Write([]byte(`<div class="card"><a href="/series/iron-lantern">` + title + `</a></div>`))
		case "/series/iron-lantern":
			_, _ = w.Write([]byte(`
				<div class="ch"><a href="/c/s2-ep1">S2 - Episode 1</a></div>
				<div class="ch"><a href="/c/s2-abs">S2 - Episode 208</a></div>
			`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s2OnlySrv.Close)
	s2Def := baseDef.WithActiveDomain(s2OnlySrv.URL)
	s2Adapter := &scanlator.Adapter{IndexerID: "idx-s2", IndexerName: "S2 Scans", Def: s2Def, Engine: scanlator.NewEngine(s2OnlySrv.Client())}

	for _, tc := range []struct {
		target float64
		want   string
	}{
		{207, "/c/s2-ep1"},
		{208, "/c/s2-abs"},
	} {
		ch := tc.target
		hits, err := s2Adapter.Search(t.Context(), indexer.SearchQuery{
			SeriesTitle:   title,
			ChapterNumber: &ch,
			SeasonOffsets: map[int]int{2: 206},
		})
		if err != nil || len(hits) != 1 || !strings.HasSuffix(hits[0].DownloadURL, tc.want) {
			t.Fatalf("S2-only hint search(%v) = %+v, err=%v", tc.target, hits, err)
		}
	}
}

func TestScanlatorPunctuationQueryFallbackAndNormalizedVar(t *testing.T) {
	t.Parallel()

	var seenQueries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fts-search":
			q := r.URL.Query().Get("text")
			seenQueries = append(seenQueries, q)
			if strings.Contains(q, "'") || !strings.EqualFold(q, "iron lantern s heir") {
				_, _ = w.Write([]byte(`<div role="alert">No results found</div>`))
				return
			}
			_, _ = w.Write([]byte(`<div class="card"><a href="/series/iron-lanterns-heir">Iron Lantern&#39;s Heir</a></div>`))
		case "/series/iron-lanterns-heir":
			_, _ = w.Write([]byte(`<div class="ch"><a href="/c/1">Chapter 1</a></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	ch1 := 1.0
	// 1. Standard {{query}} YAML succeeds via automatic punctuation-to-space fallback.
	fallbackAdapter := &scanlator.Adapter{
		IndexerID:   "idx-fts",
		IndexerName: "FTS Test Scans",
		Def:         mustParseFTSTestDef(t, srv.URL, "/fts-search?text={{query}}"),
		Engine:      scanlator.NewEngine(srv.Client()),
	}
	hits, err := fallbackAdapter.Search(t.Context(), indexer.SearchQuery{
		SeriesTitle:   "Iron Lantern's Heir",
		Aliases:       []string{"Lantern's Youngest Heir"},
		ChapterNumber: &ch1,
	})
	if err != nil || len(hits) != 1 || !strings.HasSuffix(hits[0].DownloadURL, "/c/1") {
		t.Fatalf("Search({{query}} fallback) = %+v, err=%v (queries=%v)", hits, err, seenQueries)
	}

	// 2. {{query_normalized}} YAML hits in a single request without sending raw apostrophe.
	seenQueries = nil
	normAdapter := &scanlator.Adapter{
		IndexerID:   "idx-fts-norm",
		IndexerName: "FTS Norm Scans",
		Def:         mustParseFTSTestDef(t, srv.URL, "/fts-search?text={{query_normalized}}"),
		Engine:      scanlator.NewEngine(srv.Client()),
	}
	normHits, err := normAdapter.Search(t.Context(), indexer.SearchQuery{
		SeriesTitle:   "Iron Lantern's Heir",
		ChapterNumber: &ch1,
	})
	if err != nil || len(normHits) != 1 || !strings.HasSuffix(normHits[0].DownloadURL, "/c/1") {
		t.Fatalf("Search({{query_normalized}}) = %+v, err=%v (queries=%v)", normHits, err, seenQueries)
	}
	if len(seenQueries) != 1 || seenQueries[0] != "iron lantern s heir" {
		t.Fatalf("expected single normalized search query, got %v", seenQueries)
	}
}

func mustParseFTSTestDef(t *testing.T, baseURL, searchPath string) scanlator.Definition {
	t.Helper()
	defYAML := `schema_version: 1
id: fts-test
name: FTS Test Scans
base_url: ` + baseURL + `
preset: generic_html
search:
  request:
    path: "` + searchPath + `"
  mode: html
  list_selector: "div.card"
  title:
    selector: "a"
  url:
    selector: "a"
    attr: href
    filters:
      - name: url_resolve
chapters:
  request:
    path: "{{series_url}}"
  mode: html
  list_selector: "div.ch"
  number:
    selector: "a"
    filters:
      - name: parse_chapter_number
  url:
    selector: "a"
    attr: href
    filters:
      - name: url_resolve
pages:
  request:
    path: "{{chapter_url}}"
  mode: html
  image_selector: "img"
  image_attr: src
`
	d, err := scanlator.ParseDefinition([]byte(defYAML))
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}
	return d
}
