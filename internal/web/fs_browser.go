package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	fsBrowserModeDir      = "dir"
	fsBrowserModeManifest = "manifest"
	fsBrowserMaxEntries   = 500
)

type fsBrowserSlot struct {
	ID          string
	FieldName   string
	FormID      string
	Mode        string
	Placeholder string
	InputClass  string
	Required    bool
}

func lookupFSBrowserSlot(targetID string) (fsBrowserSlot, bool) {
	switch strings.TrimSpace(targetID) {
	case "source-manifest-url":
		return fsBrowserSlot{
			ID:          "source-manifest-url",
			FieldName:   "source_manifest_url",
			FormID:      "indexers-global-form",
			Mode:        fsBrowserModeManifest,
			Placeholder: "https://definitions.example/manifest.json or /scanlators/manifest.json",
			InputClass:  "h-10 min-w-0 flex-1 rounded-xl border-2 border-ink bg-paper px-3 font-mono text-xs font-semibold text-ink",
		}, true
	case "recycle-bin-path":
		return fsBrowserSlot{
			ID:          "recycle-bin-path",
			FieldName:   "recycle_bin_path",
			FormID:      "media-mgmt-form",
			Mode:        fsBrowserModeDir,
			Placeholder: "/config/recycle",
			InputClass:  "h-11 min-w-0 flex-1 rounded-xl border-2 border-ink bg-paper px-3.5 font-mono text-sm font-semibold text-ink",
		}, true
	case "add-root-folder-dialog-root":
		return fsBrowserSlot{
			ID:          "add-root-folder-dialog-root",
			FieldName:   "root_path",
			FormID:      "add-root-folder-dialog-form",
			Mode:        fsBrowserModeDir,
			Placeholder: "/data/manga",
			InputClass:  "h-10 min-w-0 flex-1 rounded-xl border-2 border-ink bg-paper px-3 font-mono text-xs font-bold text-ink",
			Required:    true,
		}, true
	}

	if strings.HasPrefix(targetID, "edit-lib-") && strings.HasSuffix(targetID, "-root") {
		rawUUID := strings.TrimSuffix(strings.TrimPrefix(targetID, "edit-lib-"), "-root")
		if parsed, err := uuid.Parse(rawUUID); err == nil {
			return fsBrowserSlot{
				ID:          "edit-lib-" + parsed.String() + "-root",
				FieldName:   "root_path",
				FormID:      "edit-lib-" + parsed.String() + "-form",
				Mode:        fsBrowserModeDir,
				Placeholder: "/data/manga",
				InputClass:  "h-10 min-w-0 flex-1 rounded-xl border-2 border-ink bg-paper px-3 font-mono text-xs font-bold text-ink",
				Required:    true,
			}, true
		}
	}

	return fsBrowserSlot{}, false
}

func handleFSBrowserGet() echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		slot, ok := lookupFSBrowserSlot(c.QueryParam("target"))
		if !ok {
			return domain.ErrNotFound
		}

		rawPath := strings.TrimSpace(c.QueryParam("path"))
		if rawPath == "" {
			rawPath = strings.TrimSpace(c.QueryParam(slot.FieldName))
		}

		dir, selected, filter := resolveFSBrowserTarget(rawPath)
		entries, readErr := readFSBrowserEntries(dir, slot.Mode, filter, selected)

		parentDir := ""
		if dir != "/" {
			parentDir = filepath.Dir(dir)
		}

		v := view.FileBrowserView{
			TargetID:     slot.ID,
			Mode:         slot.Mode,
			CurrentDir:   dir,
			ParentDir:    parentDir,
			SelectedPath: selected,
			Entries:      entries,
		}
		if readErr != nil {
			v.Error = readErr.Error()
		}

		if c.QueryParam("list_only") == "1" {
			return Render(c, http.StatusOK, components.FileBrowserTable(v))
		}
		return Render(c, http.StatusOK, components.FileBrowserBody(v))
	}
}

func handleFSBrowserApply() echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		slot, ok := lookupFSBrowserSlot(c.QueryParam("target"))
		if !ok {
			return domain.ErrNotFound
		}

		selected := strings.TrimSpace(c.QueryParam("path"))
		c.Response().Header().Set("HX-Trigger-After-Swap", "fs-browser-applied")
		return Render(c, http.StatusOK, components.FileBrowserInputOOB(view.FileBrowserInputOOBView{
			ID:          slot.ID,
			Name:        slot.FieldName,
			Form:        slot.FormID,
			Value:       selected,
			Placeholder: slot.Placeholder,
			Class:       slot.InputClass,
			Required:    slot.Required,
		}))
	}
}

func resolveFSBrowserTarget(raw string) (dir, selected, filter string) {
	s, cleaned, ok := normalizeFSBrowserPath(raw)
	if !ok || hasSymlinkComponent(cleaned) {
		return "/", "/", ""
	}
	if info, err := os.Lstat(cleaned); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "/", "/", ""
		}
		if info.IsDir() {
			return cleaned, cleaned, ""
		}
		return filepath.Dir(cleaned), cleaned, ""
	}

	parent := filepath.Dir(cleaned)
	if !isBlockedVirtualPath(parent) && !hasSymlinkComponent(parent) {
		if pInfo, err := os.Lstat(parent); err == nil && pInfo.IsDir() {
			return parent, s, strings.ToLower(filepath.Base(cleaned))
		}
	}

	return "/", s, ""
}

// hasSymlinkComponent walks every path prefix from "/" to cleaned using os.Lstat,
// rejecting any intermediate symlink so virtual dirs (/proc, /sys, /dev) cannot be reached via symlinked ancestors.
func hasSymlinkComponent(cleaned string) bool {
	if cleaned == "" || cleaned == "/" {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(cleaned, "/"), "/")
	cur := "/"
	for _, part := range parts {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func normalizeFSBrowserPath(raw string) (original, cleaned string, ok bool) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	if s == "" || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return "", "", false
	}
	if strings.HasPrefix(lower, "file://") {
		if u, err := url.Parse(s); err == nil {
			s = u.Path
		}
	}
	if strings.ContainsRune(s, '\x00') {
		return "", "", false
	}
	cleaned = filepath.Clean(s)
	if !filepath.IsAbs(cleaned) {
		cleaned = filepath.Join("/", cleaned)
	}
	if isBlockedVirtualPath(cleaned) {
		return "", "", false
	}
	return s, cleaned, true
}

func isBlockedVirtualPath(cleaned string) bool {
	for _, p := range []string{"/proc", "/sys", "/dev"} {
		if cleaned == p || strings.HasPrefix(cleaned, p+"/") {
			return true
		}
	}
	return false
}

func readFSBrowserEntries(dir, mode, filter, selected string) ([]view.FileBrowserEntryView, error) {
	rawEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	out := make([]view.FileBrowserEntryView, 0, min(len(rawEntries), fsBrowserMaxEntries))
	for _, entry := range rawEntries {
		if item, keep := buildFSBrowserEntry(dir, mode, filter, selected, entry); keep {
			out = append(out, item)
		}
	}

	sortFSBrowserEntries(out)
	if len(out) > fsBrowserMaxEntries {
		out = out[:fsBrowserMaxEntries]
	}
	return out, nil
}

func buildFSBrowserEntry(dir, mode, filter, selected string, entry os.DirEntry) (view.FileBrowserEntryView, bool) {
	name := entry.Name()
	if (dir == "/" && isHiddenVirtualDir(name)) || entry.Type()&os.ModeSymlink != 0 {
		return view.FileBrowserEntryView{}, false
	}
	isDir := entry.IsDir()
	if !isDir && !matchesFSBrowserFile(mode, name) {
		return view.FileBrowserEntryView{}, false
	}
	if filter != "" && !strings.Contains(strings.ToLower(name), filter) {
		return view.FileBrowserEntryView{}, false
	}
	fullPath := filepath.Join(dir, name)
	return view.FileBrowserEntryView{
		Name:     name,
		Path:     fullPath,
		IsDir:    isDir,
		Selected: !isDir && fullPath == selected,
	}, true
}

func sortFSBrowserEntries(out []view.FileBrowserEntryView) {
	slices.SortFunc(out, func(a, b view.FileBrowserEntryView) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

func isHiddenVirtualDir(name string) bool {
	return name == "proc" || name == "sys" || name == "dev"
}

func matchesFSBrowserFile(mode, name string) bool {
	if mode != fsBrowserModeManifest {
		return false
	}
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".json") ||
		strings.HasSuffix(lower, ".yaml") ||
		strings.HasSuffix(lower, ".yml")
}
