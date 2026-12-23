package media_test

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/media"
)

func TestCoverCacheStoresWebPAndRejectsTraversal(t *testing.T) {
	t.Parallel()

	img := image.NewRGBA(image.Rect(0, 0, 800, 1200))
	for y := range 1200 {
		for x := range 800 {
			img.Set(x, y, color.RGBA{R: 185, G: 182, B: 251, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBuf.Bytes())
	}))
	t.Cleanup(srv.Close)

	cache, err := media.NewCoverCache(t.TempDir(), srv.Client())
	if err != nil {
		t.Fatalf("NewCoverCache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	key, err := cache.CacheCover(t.Context(), uuid.New(), srv.URL+"/cover.png")
	if err != nil {
		t.Fatalf("CacheCover: %v", err)
	}

	rc, err := cache.Open(key)
	if err != nil {
		t.Fatalf("Open(%q): %v", key, err)
	}
	data, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		t.Fatalf("expected WEBP header, got %q", string(data[:min(12, len(data))]))
	}

	if _, err := cache.Open("../master.key"); !errors.Is(err, media.ErrInvalidKey) {
		t.Fatalf("traversal Open err = %v, want ErrInvalidKey", err)
	}
	if err := cache.Delete(key); err != nil {
		t.Fatalf("Delete(%q): %v", key, err)
	}
}
