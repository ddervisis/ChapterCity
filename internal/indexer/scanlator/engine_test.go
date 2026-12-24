package scanlator_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	report := eng.RunTest(t.Context(), def, "Starlight", nil)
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
	report := eng.RunTest(t.Context(), def, "Iron Lantern", nil)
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

	// Embedded examples load automatically.
	if _, ok := store.Get("example-mangastream"); !ok {
		t.Fatal("expected embedded example-mangastream definition")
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

func assertStoreDef(t *testing.T, store *scanlator.Store, id string, wantTier scanlator.DefinitionTier, wantName string) {
	t.Helper()
	got, ok := store.Get(id)
	if !ok || got.Tier != wantTier || got.Def.Name != wantName {
		t.Fatalf("store.Get(%q) = %+v (ok=%t), want tier=%s name=%q", id, got, ok, wantTier, wantName)
	}
}
