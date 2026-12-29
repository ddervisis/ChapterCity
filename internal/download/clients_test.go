package download_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/download"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/media"
)

func TestMapRemotePath(t *testing.T) {
	t.Parallel()

	got := download.MapRemotePath("/data/completed/Starlight Vol.01.cbz", "/data/completed", "/downloads")
	if got != "/downloads/Starlight Vol.01.cbz" {
		t.Fatalf("MapRemotePath = %q, want /downloads/Starlight Vol.01.cbz", got)
	}
}

func newMockQBitServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "ok-session", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/app/version":
			_, _ = w.Write([]byte("v5.0.0"))
		case "/api/v2/torrents/add":
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/torrents/info":
			_, _ = w.Write([]byte(`[{"hash":"deadbeef","name":"Starlight Vol.01","category":"chaptercity","state":"uploading","progress":1,"size":1048576,"content_path":"/remote/Starlight Vol.01.cbz"}]`))
		case "/api/v2/torrents/delete":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestQBittorrentClientFlow(t *testing.T) {
	t.Parallel()

	srv := newMockQBitServer(t)

	client, err := download.NewQBittorrentClient(download.QBittorrentConfig{
		Host:           srv.URL,
		Username:       "admin",
		Password:       "secret",
		Category:       "chaptercity",
		RemotePathFrom: "/remote",
		RemotePathTo:   "/downloads",
	}, srv.Client())
	if err != nil {
		t.Fatalf("NewQBittorrentClient: %v", err)
	}

	if err := client.Test(t.Context()); err != nil {
		t.Fatalf("Test: %v", err)
	}
	extID, err := client.Add(t.Context(), download.AddRequest{
		URL:   "magnet:?xt=urn:btih:deadbeef&dn=Starlight",
		Title: "Starlight Vol.01",
	})
	if err != nil || extID != "deadbeef" {
		t.Fatalf("Add = %q, %v; want deadbeef", extID, err)
	}

	items, err := client.List(t.Context(), "chaptercity")
	if err != nil || len(items) != 1 || items[0].State != download.StateCompleted || items[0].OutputPath != "/downloads/Starlight Vol.01.cbz" {
		t.Fatalf("List = %+v, err=%v", items, err)
	}
	if err := client.Remove(t.Context(), "deadbeef", false); err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

func TestQBittorrentHTTP204Login(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			if r.FormValue("password") != "correct-pass" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s204", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
			w.WriteHeader(http.StatusNoContent)
		case "/api/v2/app/version":
			_, _ = w.Write([]byte("v5.2.0"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	okClient, err := download.NewQBittorrentClient(download.QBittorrentConfig{
		Host:     srv.URL,
		Username: "admin",
		Password: "correct-pass",
	}, srv.Client())
	if err != nil {
		t.Fatalf("NewQBittorrentClient: %v", err)
	}
	if err := okClient.Test(t.Context()); err != nil {
		t.Fatalf("expected HTTP 204 login to succeed, got: %v", err)
	}

	badClient, err := download.NewQBittorrentClient(download.QBittorrentConfig{
		Host:     srv.URL,
		Username: "admin",
		Password: "wrong-pass",
	}, srv.Client())
	if err != nil {
		t.Fatalf("NewQBittorrentClient(bad): %v", err)
	}
	if err := badClient.Test(t.Context()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected HTTP 401 login failure, got: %v", err)
	}
}

func newMockQBitAPIKeyServer(t *testing.T, wantKey string) (*httptest.Server, *atomic.Int32, *string, *string) {
	t.Helper()
	var (
		loginCalled atomic.Int32
		gotAddForm  string
		gotSetCat   string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			loginCalled.Add(1)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+wantKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v2/app/version":
			_, _ = w.Write([]byte("v5.2.1"))
		case "/api/v2/torrents/add":
			_ = r.ParseForm()
			gotAddForm = r.Form.Encode()
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/torrents/setCategory":
			_ = r.ParseForm()
			gotSetCat = r.FormValue("hashes") + ":" + r.FormValue("category")
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &loginCalled, &gotAddForm, &gotSetCat
}

func TestQBittorrentAPIKeyAuthOptionsAndSetCategory(t *testing.T) {
	t.Parallel()

	srv, loginCalled, gotAddForm, gotSetCat := newMockQBitAPIKeyServer(t, "qbt_testkey12345")

	client, err := download.NewQBittorrentClient(download.QBittorrentConfig{
		Host:              srv.URL,
		APIKey:            "qbt_testkey12345",
		Category:          "chaptercity",
		InitialState:      "stopped",
		SequentialOrder:   true,
		FirstAndLastFirst: true,
		ContentLayout:     "subfolder",
	}, srv.Client())
	if err != nil {
		t.Fatalf("NewQBittorrentClient: %v", err)
	}
	if err := client.Test(t.Context()); err != nil {
		t.Fatalf("API key Test failed: %v", err)
	}
	if loginCalled.Load() != 0 {
		t.Fatalf("API key auth must never call /api/v2/auth/login (called %d times)", loginCalled.Load())
	}
	if _, err := client.Add(t.Context(), download.AddRequest{URL: "magnet:?xt=urn:btih:deadbeef", Title: "Starlight"}); err != nil {
		t.Fatalf("Add failed: %v", err)
	}
	for _, want := range []string{"stopped=true", "paused=true", "sequentialDownload=true", "firstLastPiecePrio=true", "contentLayout=Subfolder"} {
		if !strings.Contains(*gotAddForm, want) {
			t.Fatalf("Add form %q missing %q", *gotAddForm, want)
		}
	}
	if err := client.SetCategory(t.Context(), "deadbeef", "chaptercity-imported"); err != nil {
		t.Fatalf("SetCategory failed: %v", err)
	}
	if *gotSetCat != "deadbeef:chaptercity-imported" {
		t.Fatalf("SetCategory = %q, want deadbeef:chaptercity-imported", *gotSetCat)
	}
}

func TestSABnzbdClientFlow(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("mode") {
		case "version":
			_, _ = w.Write([]byte(`{"version":"4.4.0"}`))
		case "addurl":
			_, _ = w.Write([]byte(`{"status":true,"nzo_ids":["SABnzbd_nzo_123"]}`))
		case "queue":
			_, _ = w.Write([]byte(`{"queue":{"slots":[]}}`))
		case "history":
			_, _ = w.Write([]byte(`{"history":{"slots":[{"nzo_id":"SABnzbd_nzo_123","name":"Starlight Vol.01","category":"chaptercity","status":"Completed","bytes":2048,"storage":"/sab/Starlight Vol.01"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"status":true}`))
		}
	}))
	t.Cleanup(srv.Close)

	client, err := download.NewSABnzbdClient(download.SABnzbdConfig{
		Host:           srv.URL,
		APIKey:         "sab-key",
		Category:       "chaptercity",
		RemotePathFrom: "/sab",
		RemotePathTo:   "/downloads",
	}, srv.Client())
	if err != nil {
		t.Fatalf("NewSABnzbdClient: %v", err)
	}

	if err := client.Test(t.Context()); err != nil {
		t.Fatalf("Test: %v", err)
	}
	id, err := client.Add(t.Context(), download.AddRequest{URL: "https://nzb.example/1.nzb", Title: "Starlight Vol.01"})
	if err != nil || id != "SABnzbd_nzo_123" {
		t.Fatalf("Add = %q, %v", id, err)
	}
	items, err := client.List(t.Context(), "chaptercity")
	if err != nil || len(items) != 1 || items[0].OutputPath != "/downloads/Starlight Vol.01" {
		t.Fatalf("List = %+v, err=%v", items, err)
	}
}

func TestDownloadChapterCBZWithRetryAndComicInfo(t *testing.T) {
	t.Parallel()

	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 50, G: 100, B: 150, A: 255})
	_ = png.Encode(&pngBuf, img)
	pngBytes := pngBuf.Bytes()

	var p1Hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/p1.png" && p1Hits.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	t.Cleanup(srv.Close)

	stageRoot, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = stageRoot.Close() })

	var lastDone, lastTotal int
	res, err := download.ChapterCBZ(t.Context(), download.CBZDownloadRequest{
		StagingRoot:   stageRoot,
		OutputRelPath: "job-1/chapter.cbz",
		Pages: []indexer.ChapterPage{
			{Index: 1, URL: srv.URL + "/p1.png"},
			{Index: 2, URL: srv.URL + "/p2.png"},
		},
		PageDelayMS:  0,
		ImageFormat:  domain.CBZImageFormatWebP,
		ImageQuality: 80,
		ComicInfo:    &media.ComicInfo{Series: "Starlight Almanac", Number: "1", Volume: "1"},
		PublicHTTP:   srv.Client(),
		OnProgress: func(done, total int) {
			lastDone, lastTotal = done, total
		},
	})
	if err != nil {
		t.Fatalf("DownloadChapterCBZ: %v", err)
	}
	if res.PageCount != 2 || lastDone != 2 || lastTotal != 2 {
		t.Fatalf("unexpected CBZ result: %+v (progress %d/%d)", res, lastDone, lastTotal)
	}

	info, err := media.InspectArchive(stageRoot, res.OutputRelPath, media.DefaultArchiveLimits())
	if err != nil || info.PageCount != 2 || info.ComicInfo == nil || info.ComicInfo.Series != "Starlight Almanac" {
		t.Fatalf("InspectArchive assembled CBZ = %+v, err=%v", info, err)
	}
}

func makeTestPNGBytes(t *testing.T) []byte {
	t.Helper()
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 50, G: 100, B: 150, A: 255})
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return pngBuf.Bytes()
}

func TestChapterCBZResumeSkipsCachedDelaysAndNeverRegressesProgress(t *testing.T) {
	t.Parallel()

	pngBytes := makeTestPNGBytes(t)
	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	t.Cleanup(srv.Close)

	stageDir := t.TempDir()
	stageRoot, err := os.OpenRoot(stageDir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = stageRoot.Close() })

	// Pre-populate valid cached pages 1..3 as if a prior download was interrupted after 3/5 pages.
	if err := stageRoot.MkdirAll("job-resume/pages", 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	for _, name := range []string{"0001.png", "0002.png", "0003.png"} {
		if err := media.WriteAtomicBytesRoot(stageRoot, "job-resume/pages/"+name, pngBytes); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}

	var progress []int
	started := time.Now()
	res, err := download.ChapterCBZ(t.Context(), download.CBZDownloadRequest{
		StagingRoot:   stageRoot,
		OutputRelPath: "job-resume/chapter.cbz",
		Pages: []indexer.ChapterPage{
			{Index: 1, URL: srv.URL + "/p1.png"},
			{Index: 2, URL: srv.URL + "/p2.png"},
			{Index: 3, URL: srv.URL + "/p3.png"},
			{Index: 4, URL: srv.URL + "/p4.png"},
			{Index: 5, URL: srv.URL + "/p5.png"},
		},
		PageDelayMS: 150,
		PublicHTTP:  srv.Client(),
		OnProgress: func(done, _ int) {
			progress = append(progress, done)
		},
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("ChapterCBZ resume: %v", err)
	}
	if res.PageCount != 5 {
		t.Fatalf("PageCount = %d, want 5", res.PageCount)
	}
	// Progress must start at cached count 3 and increase strictly monotonically: [3, 4, 5].
	if !slices.Equal(progress, []int{3, 4, 5}) {
		t.Fatalf("progress sequence = %v, want [3 4 5]", progress)
	}
	// Only pages 4 & 5 should be fetched over HTTP (1 delay between them, not 4 delays).
	if !slices.Equal(requested, []string{"/p4.png", "/p5.png"}) {
		t.Fatalf("requested HTTP pages = %v, want [/p4.png /p5.png]", requested)
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("resumed download took %v; expected cached pages to skip polite delay", elapsed)
	}
}

func TestDownloadChapterCBZRejectsBrokenOrHTMLPages(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Scanlator CDN returns HTTP 200 with Cloudflare/HTML error page instead of an image.
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("<!DOCTYPE html><html><body>Access denied</body></html>"))
	}))
	t.Cleanup(srv.Close)

	stageDir := t.TempDir()
	stageRoot, err := os.OpenRoot(stageDir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = stageRoot.Close() })

	_, err = download.ChapterCBZ(t.Context(), download.CBZDownloadRequest{
		StagingRoot:   stageRoot,
		OutputRelPath: "bad-job/chapter.cbz",
		Pages:         []indexer.ChapterPage{{Index: 1, URL: srv.URL + "/page1.jpg"}},
		PageDelayMS:   0,
		PublicHTTP:    srv.Client(),
	})
	if err == nil || !strings.Contains(err.Error(), "invalid image payload") {
		t.Fatalf("expected invalid image payload error, got %v", err)
	}
	if _, statErr := os.Stat(stageDir + "/bad-job/chapter.cbz"); !os.IsNotExist(statErr) {
		t.Fatal("broken CBZ must NOT be created when page validation fails")
	}
}
