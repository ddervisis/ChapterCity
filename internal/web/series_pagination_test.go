package web_test

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/metadata"
	"github.com/ddervisis/ChapterCity/internal/web"
)

func seedLargeSeriesFixture(t *testing.T, chapterCount, volumeCount, diskFileCount int) (*web.Server, *library.Service, string) {
	t.Helper()

	ctx := t.Context()
	alID := 400001
	vols := make([]metadata.CanonicalVolume, 0, volumeCount)
	for i := 1; i <= volumeCount; i++ {
		vols = append(vols, metadata.CanonicalVolume{
			VolumeNumber:  float64(i),
			VolumeDisplay: strconv.Itoa(i),
		})
	}
	chs := make([]metadata.CanonicalChapter, 0, chapterCount)
	for i := 1; i <= chapterCount; i++ {
		chs = append(chs, metadata.CanonicalChapter{
			Kind:          domain.ChapterKindMain,
			NumberNumeric: float64(i),
			NumberDisplay: strconv.Itoa(i),
			Title:         fmt.Sprintf("Arc Chapter %d", i),
			Source:        domain.MetadataSourceMangaDex,
		})
	}

	meta := &stubMetaService{
		resolved: &metadata.ResolvedSeries{
			AniListID:      &alID,
			TitleCanonical: testSeriesStarlight,
			MediaType:      domain.MediaTypeManga,
			ReadingMode:    domain.ReadingModeRTL,
			Status:         domain.PublicationStatusReleasing,
			Volumes:        vols,
			Chapters:       chs,
		},
	}

	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, meta)
	qps, _ := libSvc.ListQualityProfiles(ctx)
	rootDir := t.TempDir()
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "BigManga",
		RootPath:              rootDir,
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	ser, err := libSvc.AddSeries(ctx, library.AddSeriesInput{
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		AniListID:        &alID,
		MonitoringMode:   domain.MonitoringAll,
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}

	if diskFileCount > 0 {
		seedDiskVolumeCBZs(t, rootDir, ser.FolderName, ser.TitleCanonical, diskFileCount)
		if _, err := libSvc.RescanSeriesDisk(ctx, ser.ID); err != nil {
			t.Fatalf("RescanSeriesDisk: %v", err)
		}
	}

	return srv, libSvc, ser.ID.String()
}

func seedDiskVolumeCBZs(t *testing.T, rootDir, folderName, title string, count int) {
	t.Helper()
	libRoot, err := os.OpenRoot(rootDir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = libRoot.Close() })

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	pages := []media.PageInput{{Extension: testExtPNG, Data: pngBuf.Bytes()}}
	for i := 1; i <= count; i++ {
		rel := fmt.Sprintf("%s/%s - Vol. %03d.cbz", folderName, title, i)
		if err := media.PackageCBZ(libRoot, rel, pages, media.PackageOptions{
			ComicInfo: &media.ComicInfo{Series: title, Number: strconv.Itoa(i)},
		}); err != nil {
			t.Fatalf("PackageCBZ(%s): %v", rel, err)
		}
	}
}

func TestSeriesDetailLazyChaptersAndManageFilesPagination(t *testing.T) {
	t.Parallel()

	srv, libSvc, seriesID := seedLargeSeriesFixture(t, 250, 60, 60)

	assertInitialSeriesDetailIsLightweight(t, srv, seriesID)
	assertLazyChaptersPaginationSortAndFilter(t, srv, seriesID)
	assertLazyManageFilesDialogPaginationAndDatalistSave(t, srv, libSvc, seriesID)
}

func assertInitialSeriesDetailIsLightweight(t *testing.T, srv *web.Server, seriesID string) {
	t.Helper()

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/series/"+seriesID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /series/%s = %d, want 200", seriesID, rec.Code)
	}
	body := rec.Body.String()

	if strings.Contains(body, `id="chapter-row-`) {
		t.Fatal("initial GET /series/:id must not eagerly render chapter rows for >50 chapter series")
	}
	if !strings.Contains(body, `hx-trigger="toggle once"`) || !strings.Contains(body, `hx-disinherit="hx-target hx-swap"`) || !strings.Contains(body, "/series/"+seriesID+"/chapters-page") {
		t.Fatal("expected collapsed Chapters card with HTMX toggle-once lazy-load trigger and hx-disinherit")
	}
	if strings.Contains(body, `class="manage-files-row"`) || strings.Contains(body, `<datalist`) {
		t.Fatal("initial GET /series/:id must not eagerly render Manage Files rows or target datalist")
	}
	if !strings.Contains(body, `hx-get="/series/`+seriesID+`/files-dialog"`) {
		t.Fatal("expected Manage Files button to lazy-load /files-dialog")
	}
}

func assertLazyChaptersPaginationSortAndFilter(t *testing.T, srv *web.Server, seriesID string) {
	t.Helper()

	const revealedAttr = `hx-trigger="intersect once, click"`

	p1 := fetchHTMXHTML(t, srv, "/series/"+seriesID+"/chapters-page?page=1")
	assertHTMLMatches(t, "chapters page 1", p1,
		[]string{"Arc Chapter 1", "50 / 250", revealedAttr, `hx-target="this"`, "append=1", "page=2"},
		[]string{"Arc Chapter 51", "Page 1 / 5", "Filter chapter"},
	)

	// Scroll append chunk returns raw <tr> rows + next revealed sentinel without re-wrapping <table>.
	chunk2 := fetchHTMXHTML(t, srv, "/series/"+seriesID+"/chapters-page?page=2&append=1")
	assertHTMLMatches(t, "chapters append chunk 2", chunk2,
		[]string{"Arc Chapter 51", "Arc Chapter 100", revealedAttr, `hx-target="this"`, "append=1", "page=3"},
		[]string{"<table", "Arc Chapter 50<"},
	)

	// Final append chunk ends cleanly with no further revealed sentinel.
	lastChunk := fetchHTMXHTML(t, srv, "/series/"+seriesID+"/chapters-page?page=5&append=1")
	assertHTMLMatches(t, "chapters last append chunk", lastChunk,
		[]string{"Arc Chapter 201", "Arc Chapter 250"},
		[]string{revealedAttr},
	)

	desc := fetchHTMXHTML(t, srv, "/series/"+seriesID+"/chapters-page?page=1&sort=chapter&dir=desc")
	assertHTMLMatches(t, "chapters desc", desc, []string{"Arc Chapter 250"}, []string{"Arc Chapter 1<"})

	filtered := fetchHTMXHTML(t, srv, "/series/"+seriesID+"/chapters-page?page=1&q=249")
	assertHTMLMatches(t, "chapters filter", filtered, []string{"Arc Chapter 249"}, []string{"Arc Chapter 250", revealedAttr})
}

func assertLazyManageFilesDialogPaginationAndDatalistSave(t *testing.T, srv *web.Server, libSvc *library.Service, seriesID string) {
	t.Helper()

	dlg1 := fetchHTMXHTML(t, srv, "/series/"+seriesID+"/files-dialog?page=1")
	assertHTMLMatches(t, "files-dialog page 1", dlg1,
		[]string{"Showing 1–50 of 60 files", "Page 1 / 2", `<datalist id="manage-files-targets-dlg"`, `hx-target="#manage-files-dialog-body"`, "sort=size"},
		[]string{`<select name="map_`},
	)

	dlgDesc := fetchHTMXHTML(t, srv, "/series/"+seriesID+"/files-dialog?page=1&sort=path&dir=desc")
	assertHTMLMatches(t, "files-dialog desc sort", dlgDesc,
		[]string{"Vol. 060.cbz"},
		[]string{"Vol. 001.cbz"},
	)

	dlg2 := fetchHTMXHTML(t, srv, "/series/"+seriesID+"/files-dialog?page=2")
	assertHTMLMatches(t, "files-dialog page 2", dlg2, []string{"Showing 51–60 of 60 files", "Page 2 / 2"}, nil)

	assertDatalistLabelSaveMapsChapter(t, srv, libSvc, seriesID)
}

func assertDatalistLabelSaveMapsChapter(t *testing.T, srv *web.Server, libSvc *library.Service, seriesID string) {
	t.Helper()

	listed, err := libSvc.ListSeries(t.Context(), library.SeriesListFilter{})
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListSeries: %v", err)
	}
	detail, err := libSvc.GetSeriesDetail(t.Context(), listed[0].ID)
	if err != nil || len(detail.MediaFiles) == 0 {
		t.Fatalf("GetSeriesDetail: %v", err)
	}
	targetFileID := detail.MediaFiles[0].ID.String()

	saveRec := postSameOriginForm(t, srv, "/series/"+seriesID+"/files/manage", url.Values{
		testFormAction:        {"save"},
		"map_" + targetFileID: {"Ch. 249"},
		testFormReturnTo:      {"/series/" + seriesID},
	})
	if saveRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /files/manage with datalist label = %d, want 303", saveRec.Code)
	}
	updated, err := libSvc.GetSeriesDetail(t.Context(), listed[0].ID)
	if err != nil || updated.OwnedChapters != 1 {
		t.Fatalf("expected 1 owned chapter after datalist Ch. 249 mapping, got %d (err=%v)", updated.OwnedChapters, err)
	}
}

func TestSeriesDetailSynopsisCollapseAndMarkdownCleanup(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	shortBody := renderSeriesDetailWithSynopsis(t, "ShortLib", "A short lantern tale.")
	assertHTMLMatches(t, "short synopsis", shortBody,
		[]string{"A short lantern tale."},
		[]string{`id="series-synopsis-toggle"`, "Show more"},
	)

	longPara := strings.Repeat("The guild archivist charts every forgotten harbor across the starlit archipelago with steady ink. ", 12)
	longRaw := "**Prologue:** " + longPara + "\n\n---\n\n**Official Translations:**\n- [Japanese](https://example.invalid/jp)"
	longBody := renderSeriesDetailWithSynopsis(t, "LongLib", longRaw)
	assertHTMLMatches(t, "long synopsis", longBody,
		[]string{`id="series-synopsis-toggle"`, `class="synopsis-more-label items-center gap-1"`, "Show more", "Show less", "Prologue:", "…"},
		[]string{`synopsis-more-label inline-flex`, "**Prologue:**", "Official Translations", "example.invalid/jp"},
	)
	_ = ctx
}

func renderSeriesDetailWithSynopsis(t *testing.T, libName, synopsis string) string {
	t.Helper()

	ctx := t.Context()
	meta := newSampleStubMeta()
	meta.resolved.SynopsisHTML = synopsis
	srv, _, _, libSvc := newTestServerWithMeta(t, domain.AuthNone, nil, meta)
	qps, _ := libSvc.ListQualityProfiles(ctx)
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  libName,
		RootPath:              t.TempDir(),
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary(%s): %v", libName, err)
	}
	alID := 100001
	ser, err := libSvc.AddSeries(ctx, library.AddSeriesInput{
		LibraryID:        lib.ID,
		QualityProfileID: qps[0].ID,
		AniListID:        &alID,
		MonitoringMode:   domain.MonitoringNone,
	})
	if err != nil {
		t.Fatalf("AddSeries(%s): %v", libName, err)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/series/"+ser.ID.String(), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /series/%s = %d, want 200", ser.ID, rec.Code)
	}
	return rec.Body.String()
}

func assertHTMLMatches(t *testing.T, label, body string, want, forbid []string) {
	t.Helper()
	for _, needle := range want {
		if !strings.Contains(body, needle) {
			t.Fatalf("%s missing expected %q", label, needle)
		}
	}
	for _, needle := range forbid {
		if strings.Contains(body, needle) {
			t.Fatalf("%s unexpectedly contained %q", label, needle)
		}
	}
}

func fetchHTMXHTML(t *testing.T, srv *web.Server, path string) string {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", path, rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Vary"), "HX-Request") {
		t.Fatalf("GET %s missing Vary: HX-Request (got %q)", path, rec.Header().Get("Vary"))
	}
	return rec.Body.String()
}
