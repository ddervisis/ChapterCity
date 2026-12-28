package web_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	reSymbolTag = regexp.MustCompile(`<symbol\b([^>]*)>`)
	reSymbolID  = regexp.MustCompile(`\bid="([a-z0-9-]+)"`)
	reIconRef   = regexp.MustCompile(`/static/icons\.svg#([a-z0-9-]+)`)
)

// TestIconSpriteCoverageAndLucideUniformity ensures every icons.svg#<id> referenced by templates
// exists in static/icons.svg, no orphaned legacy symbols remain, and all Lucide UI symbols inherit
// stroke-width from CSS (2 globally, 2.3 on .toolbar-action) with fill="none" except #bookmark-filled.
func TestIconSpriteCoverageAndLucideUniformity(t *testing.T) {
	t.Parallel()

	defined := parseAndValidateIconSprite(t)
	referenced := collectTemplateIconRefs(t)

	// Symbols referenced dynamically via Go helpers (queueStatusIconID, historyEventIconID).
	for _, dyn := range []string{"cloud", "cloud-download", "pause"} {
		referenced[dyn] = true
	}

	for id := range referenced {
		if _, ok := defined[id]; !ok {
			t.Errorf("template references /static/icons.svg#%s which is missing from static/icons.svg", id)
		}
	}
	for id := range defined {
		if !referenced[id] {
			t.Errorf("orphaned unused symbol %q in static/icons.svg", id)
		}
	}
}

func parseAndValidateIconSprite(t *testing.T) map[string]string {
	t.Helper()

	rawSprite, err := os.ReadFile(filepath.Join("..", "..", "static", "icons.svg"))
	if err != nil {
		t.Fatalf("read static/icons.svg: %v", err)
	}
	sprite := string(rawSprite)
	if !strings.Contains(sprite, "Lucide") || !strings.Contains(sprite, "ISC") {
		t.Fatal("static/icons.svg missing Lucide ISC license attribution comment")
	}

	defined := make(map[string]string)
	for _, m := range reSymbolTag.FindAllStringSubmatch(sprite, -1) {
		attrs := m[1]
		idMatch := reSymbolID.FindStringSubmatch(attrs)
		if len(idMatch) < 2 {
			t.Fatalf("symbol missing id attribute: %q", attrs)
		}
		id := idMatch[1]
		if _, dup := defined[id]; dup {
			t.Errorf("duplicate symbol id %q in static/icons.svg", id)
		}
		defined[id] = attrs
		validateLucideSymbolAttrs(t, id, attrs)
	}
	return defined
}

func validateLucideSymbolAttrs(t *testing.T, id, attrs string) {
	t.Helper()
	if strings.Contains(attrs, `stroke-width=`) {
		t.Errorf("symbol %q must inherit stroke-width from CSS (do not hardcode stroke-width on <symbol>): %s", id, attrs)
	}
	for _, req := range []string{`viewBox="0 0 24 24"`, `stroke="currentColor"`, `stroke-linecap="round"`, `stroke-linejoin="round"`} {
		if !strings.Contains(attrs, req) {
			t.Errorf("symbol %q must include %s: %s", id, req, attrs)
		}
	}
	wantFill := `fill="none"`
	if id == "bookmark-filled" {
		wantFill = `fill="currentColor"`
	}
	if !strings.Contains(attrs, wantFill) {
		t.Errorf("symbol %q must use %s: %s", id, wantFill, attrs)
	}
}

func collectTemplateIconRefs(t *testing.T) map[string]bool {
	t.Helper()

	refs := make(map[string]bool)
	rootFS, err := os.OpenRoot(filepath.Join("..", "..", "web", "templates"))
	if err != nil {
		t.Fatalf("OpenRoot web/templates: %v", err)
	}
	t.Cleanup(func() { _ = rootFS.Close() })

	err = fs.WalkDir(rootFS.FS(), ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".templ") {
			return walkErr
		}
		raw, readErr := fs.ReadFile(rootFS.FS(), path)
		if readErr != nil {
			return readErr
		}
		for _, m := range reIconRef.FindAllStringSubmatch(string(raw), -1) {
			refs[m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk web/templates: %v", err)
	}
	return refs
}
