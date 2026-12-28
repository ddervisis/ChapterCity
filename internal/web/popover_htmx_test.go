package web_test

import (
	"cmp"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

var (
	reFormTag    = regexp.MustCompile(`(?is)<(/?)form\b([^>]*)>`)
	reButtonTag  = regexp.MustCompile(`(?is)<button\b([^>]*)>`)
	reHXVerbAttr = regexp.MustCompile(`(?i)(?:^|\s)hx-(get|post|put|patch|delete)\s*=`)
	reFormAttr   = regexp.MustCompile(`(?i)(?:^|\s)form\s*=`)
)

type popoverFormEvent struct {
	pos   int
	kind  string // "form-open", "form-close", "button"
	attrs string
}

// TestNoPopoverTargetHXButtonInsideForm guards against an HTMX v2 interaction where
// shouldCancel() calls event.preventDefault() on any <button> with hx-get/hx-post/...
// inside a <form> (or with a form="..." attribute), silently cancelling native popovertarget.
func TestNoPopoverTargetHXButtonInsideForm(t *testing.T) {
	t.Parallel()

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
		checkTemplatePopoverHXButtons(t, path, string(raw))
		return nil
	})
	if err != nil {
		t.Fatalf("walk web/templates: %v", err)
	}
}

func collectPopoverFormEvents(src string) []popoverFormEvent {
	var events []popoverFormEvent
	for _, m := range reFormTag.FindAllStringSubmatchIndex(src, -1) {
		isClose := src[m[2]:m[3]] == "/"
		attrs := src[m[4]:m[5]]
		if isClose {
			events = append(events, popoverFormEvent{pos: m[0], kind: "form-close"})
		} else if !strings.HasSuffix(strings.TrimSpace(attrs), "/") {
			events = append(events, popoverFormEvent{pos: m[0], kind: "form-open"})
		}
	}
	for _, m := range reButtonTag.FindAllStringSubmatchIndex(src, -1) {
		events = append(events, popoverFormEvent{pos: m[0], kind: "button", attrs: src[m[2]:m[3]]})
	}
	slices.SortFunc(events, func(a, b popoverFormEvent) int {
		return cmp.Compare(a.pos, b.pos)
	})
	return events
}

func checkTemplatePopoverHXButtons(t *testing.T, path, src string) {
	t.Helper()

	formDepth := 0
	for _, ev := range collectPopoverFormEvents(src) {
		switch ev.kind {
		case "form-open":
			formDepth++
		case "form-close":
			formDepth = max(0, formDepth-1)
		case "button":
			assertPopoverHXButtonNotInForm(t, path, src, ev, formDepth)
		}
	}
}

func assertPopoverHXButtonNotInForm(t *testing.T, path, src string, ev popoverFormEvent, formDepth int) {
	t.Helper()

	if !strings.Contains(strings.ToLower(ev.attrs), "popovertarget=") || !reHXVerbAttr.MatchString(ev.attrs) {
		return
	}
	line := 1 + strings.Count(src[:ev.pos], "\n")
	if formDepth > 0 {
		t.Errorf("%s:%d: <button> has both popovertarget and hx-* inside a <form>; HTMX preventDefault() cancels native popovertarget (use sibling <form id=...> + form=... on inputs)", path, line)
	}
	if reFormAttr.MatchString(ev.attrs) {
		t.Errorf("%s:%d: <button> has popovertarget, hx-*, and form=...; HTMX preventDefault() cancels native popovertarget", path, line)
	}
}

func TestFSBrowserApplyPreservesFormAssociation(t *testing.T) {
	t.Parallel()

	srv, _, _ := newTestServer(t, domain.AuthNone, nil)

	cases := []struct {
		target   string
		wantForm string
	}{
		{target: "add-root-folder-dialog-root", wantForm: `form="add-root-folder-dialog-form"`},
		{target: "recycle-bin-path", wantForm: `form="media-mgmt-form"`},
		{target: "source-manifest-url", wantForm: `form="indexers-global-form"`},
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/settings/fs-browse/apply?target="+tc.target+"&path=/data/manga", nil)
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /settings/fs-browse/apply?target=%s = %d, want 200", tc.target, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, tc.wantForm) {
			t.Errorf("GET /settings/fs-browse/apply?target=%s missing %s in OOB input: %s", tc.target, tc.wantForm, body)
		}
	}
}
