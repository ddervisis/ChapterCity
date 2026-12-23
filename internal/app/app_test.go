package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/app"
)

func TestAppBootstrapInitializesFilesAndReadyz(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	ctx := context.Background()

	a, err := app.New(ctx, func(key string) string {
		switch key {
		case "CONFIG_DIR":
			return dir
		case "APP_ENV":
			return "development"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("app.New() error = %v", err)
	}
	t.Cleanup(func() {
		if shutErr := a.Shutdown(ctx); shutErr != nil {
			t.Errorf("Shutdown() error = %v", shutErr)
		}
	})

	for _, name := range []string{"config.toml", "master.key"} {
		info, statErr := os.Stat(filepath.Join(dir, name))
		if statErr != nil {
			t.Fatalf("stat %s: %v", name, statErr)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s mode = %o, want 0600", name, perm)
		}
	}

	if _, statErr := os.Stat(filepath.Join(dir, "chaptercity.db")); statErr != nil {
		t.Fatalf("stat chaptercity.db: %v", statErr)
	}

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()
	a.Server().Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /readyz status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
}
