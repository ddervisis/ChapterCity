package web

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func makeCoverProxyTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 12, 16))
	for y := range 16 {
		for x := range 12 {
			img.Set(x, y, color.RGBA{R: 180, G: 140, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func newMockCoverUpstream(t *testing.T, pngBytes []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/valid.png":
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "hotlink forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/not-image.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body>not an image</body></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestCoverPreviewCacheFetchAndDedupe(t *testing.T) {
	t.Parallel()

	pngBytes := makeCoverProxyTestPNG(t)
	srv, hits := newMockCoverUpstream(t, pngBytes)
	cache := newCoverPreviewCache(srv.Client())

	if got := cache.register("javascript:alert(1)"); got != "" {
		t.Fatalf("expected empty path for non-http URL, got %q", got)
	}

	p1 := cache.register(srv.URL + "/valid.png")
	p2 := cache.register(srv.URL + "/valid.png")
	if p1 == "" || p1 != p2 {
		t.Fatalf("register dedupe = (%q, %q)", p1, p2)
	}
	tok := p1[len("/add/cover/"):]

	ct, data, ok := cache.fetch(t.Context(), tok)
	if !ok || ct != "image/png" || !bytes.Equal(data, pngBytes) {
		t.Fatalf("first fetch = (ct=%q len=%d ok=%v)", ct, len(data), ok)
	}
	ct2, data2, ok2 := cache.fetch(t.Context(), tok)
	if !ok2 || ct2 != "image/png" || !bytes.Equal(data2, pngBytes) || hits.Load() != 1 {
		t.Fatalf("cached fetch = (ct=%q ok=%v hits=%d)", ct2, ok2, hits.Load())
	}
}

func TestCoverPreviewCacheRejectsInvalidAndExpired(t *testing.T) {
	t.Parallel()

	pngBytes := makeCoverProxyTestPNG(t)
	srv, _ := newMockCoverUpstream(t, pngBytes)
	cache := newCoverPreviewCache(srv.Client())

	badPath := cache.register(srv.URL + "/not-image.html")
	if _, _, ok := cache.fetch(t.Context(), badPath[len("/add/cover/"):]); ok {
		t.Fatal("expected HTML payload to be rejected by media.InspectImageBytes")
	}
	if _, _, ok := cache.fetch(t.Context(), "unknown-token"); ok {
		t.Fatal("expected unknown token miss")
	}

	validPath := cache.register(srv.URL + "/valid.png")
	tok := validPath[len("/add/cover/"):]
	cache.mu.Lock()
	cache.entries[tok].createdAt = time.Now().Add(-coverProxyTTL - time.Minute)
	cache.mu.Unlock()
	if _, _, ok := cache.fetch(t.Context(), tok); ok {
		t.Fatal("expected expired token miss")
	}
}
