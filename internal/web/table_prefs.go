package web

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	tableKeyChapters       = "chapters"
	tableKeyVolumes        = "volumes"
	tableKeyQueue          = "queue"
	tableKeyHistory        = "history"
	tableKeyBlocklist      = "blocklist"
	tableKeyWanted         = "wanted"
	tableCookiePrefix      = "chaptercity_table_"
	tableCookieMaxAge      = 365 * 24 * 60 * 60
	chaptersTableDialogID  = "table-options-chapters"
	volumesTableDialogID   = "table-options-volumes"
	queueTableDialogID     = "table-options-queue"
	historyTableDialogID   = "table-options-history"
	blocklistTableDialogID = "table-options-blocklist"
	wantedTableDialogID    = "table-options-wanted"
	defaultQueuePageSize   = 20
)

type tableColumnDef struct {
	key            string
	label          string
	defaultVisible bool
}

var tableDefinitions = map[string][]tableColumnDef{
	tableKeyChapters: {
		{key: colKeyChapter, label: "Chapter", defaultVisible: true},
		{key: colKeySource, label: "Source", defaultVisible: true},
		{key: colKeyReleased, label: "Release Date", defaultVisible: true},
		{key: "pages", label: "Pages", defaultVisible: false},
		{key: colKeySize, label: "File Size", defaultVisible: false},
		{key: colKeyLanguage, label: "Language", defaultVisible: false},
		{key: colKeyGroup, label: "Group", defaultVisible: false},
		{key: colKeyScore, label: "Score", defaultVisible: false},
		{key: jsonKeyStatus, label: "Status", defaultVisible: true},
	},
	tableKeyVolumes: {
		{key: "volume", label: "Volume", defaultVisible: true},
		{key: "file", label: "File", defaultVisible: true},
		{key: "pages", label: "Pages", defaultVisible: true},
		{key: colKeySize, label: "File Size", defaultVisible: true},
		{key: colKeyLanguage, label: "Language", defaultVisible: true},
		{key: colKeyGroup, label: "Group", defaultVisible: false},
		{key: jsonKeyStatus, label: "Status", defaultVisible: true},
	},
	tableKeyQueue: {
		{key: colKeySeries, label: "Series", defaultVisible: true},
		{key: colKeyRelease, label: "Release / Chapter", defaultVisible: true},
		{key: colKeyQuality, label: "Quality", defaultVisible: true},
		{key: colKeyProtocol, label: "Protocol", defaultVisible: false},
		{key: colKeyIndexer, label: "Indexer", defaultVisible: false},
		{key: "client", label: "Download Client", defaultVisible: false},
		{key: colKeySize, label: "Size", defaultVisible: false},
		{key: "progress", label: "Progress", defaultVisible: true},
	},
	tableKeyWanted: {
		{key: colKeySeries, label: "Series", defaultVisible: true},
		{key: colKeyLibrary, label: "Root Folder", defaultVisible: false},
		{key: colKeyChapter, label: "Chapter", defaultVisible: true},
		{key: sortColTitle, label: "Chapter Title", defaultVisible: false},
		{key: colKeyReleased, label: "Release Date", defaultVisible: true},
		{key: jsonKeyStatus, label: "Status / Cutoff", defaultVisible: true},
	},
	tableKeyHistory: {
		{key: colKeySeries, label: "Series", defaultVisible: true},
		{key: colKeyChapter, label: "Chapter / Vol", defaultVisible: true},
		{key: colKeyRelease, label: "Source Title", defaultVisible: false},
		{key: colKeyQuality, label: "Quality", defaultVisible: true},
		{key: colKeyLanguage, label: "Language", defaultVisible: true},
		{key: colKeyDate, label: "Date", defaultVisible: true},
		{key: colKeyIndexer, label: "Indexer", defaultVisible: false},
		{key: colKeyGroup, label: "Release Group", defaultVisible: false},
		{key: colKeyProtocol, label: "Protocol", defaultVisible: false},
		{key: "verified", label: "Verification", defaultVisible: false},
	},
	tableKeyBlocklist: {
		{key: colKeySeries, label: "Series Name", defaultVisible: true},
		{key: colKeyRelease, label: "Source Title", defaultVisible: true},
		{key: colKeyProtocol, label: "Protocol", defaultVisible: true},
		{key: colKeyDate, label: "Date", defaultVisible: true},
		{key: colKeyIndexer, label: "Indexer", defaultVisible: false},
		{key: colKeyReason, label: "Reason", defaultVisible: false},
	},
}

var tablePageSizeOptions = map[string][]int{
	tableKeyQueue:     {20, 50, 100},
	tableKeyHistory:   {20, 50, 100},
	tableKeyBlocklist: {20, 50, 100},
	tableKeyWanted:    {20, 50, 100},
}

var tablePinnedFirstLabels = map[string]string{
	tableKeyChapters:  "Monitored",
	tableKeyVolumes:   "Monitored",
	tableKeyQueue:     "Status",
	tableKeyHistory:   "Event Type",
	tableKeyBlocklist: "Select",
	tableKeyWanted:    "Select",
}

// ReadTablePrefs parses and normalizes a per-table column preference cookie against defaults.
func ReadTablePrefs(r *http.Request, tableKey, dialogID, returnTo string) view.TablePrefsView {
	defs, ok := tableDefinitions[tableKey]
	if !ok {
		return view.TablePrefsView{TableKey: tableKey, DialogID: dialogID, ReturnTo: sanitizeReturnPath(returnTo)}
	}

	raw := ""
	if cookie, err := r.Cookie(tableCookiePrefix + tableKey); err == nil {
		raw = cookie.Value
	}

	cols, pageSize := parseTableCookie(raw, tableKey, defs)
	return buildTablePrefsView(tableKey, dialogID, sanitizeReturnPath(returnTo), cols, pageSize)
}

func handleTablePrefsPost(cfg *config.Config) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		tableKey := strings.TrimSpace(c.FormValue("table_key"))
		defs, ok := tableDefinitions[tableKey]
		if !ok {
			return echo.NewHTTPError(http.StatusBadRequest, "unknown table key")
		}

		dialogID := strings.TrimSpace(c.FormValue("dialog_id"))
		if dialogID == "" {
			dialogID = "table-options-" + tableKey
		}
		returnTo := sanitizeReturnPath(c.FormValue("return_to"))

		cols, pageSize, err := resolveTablePrefsSubmission(c, tableKey, defs)
		if err != nil {
			return err
		}

		prefs := buildTablePrefsView(tableKey, dialogID, returnTo, cols, pageSize)

		// Up/Down moves inside the open dialog swap only the column list fragment without persisting until Save.
		if IsHTMXPartial(c.Request()) && strings.TrimSpace(c.FormValue("move")) != "" {
			return Render(c, http.StatusOK, components.TableOptionsList(prefs))
		}

		writeTablePrefsCookie(c, cfg, tableKey, encodeTableCookie(prefs.Columns, prefs.PageSize))

		if IsHTMXPartial(c.Request()) {
			c.Response().Header().Set("HX-Refresh", boolTrue)
			return c.NoContent(http.StatusNoContent)
		}

		return c.Redirect(http.StatusSeeOther, returnTo)
	}
}

func resolveTablePrefsSubmission(c echo.Context, tableKey string, defs []tableColumnDef) ([]view.TableColumnView, int, error) {
	pageSize := defaultTablePageSize(tableKey)
	if c.FormValue("action") == "reset" {
		return defaultTableColumns(defs), pageSize, nil
	}

	formParams, err := c.FormParams()
	if err != nil {
		return nil, 0, echo.NewHTTPError(http.StatusBadRequest, "invalid form data")
	}
	cols := buildColumnsFromForm(formParams["col_order"], formParams["visible_cols"], defs)
	if parsed, pErr := strconv.Atoi(strings.TrimSpace(c.FormValue("page_size"))); pErr == nil {
		pageSize = normalizeTablePageSize(tableKey, parsed)
	}
	if moveSpec := strings.TrimSpace(c.FormValue("move")); moveSpec != "" {
		applyColumnMove(cols, moveSpec)
	}
	return cols, pageSize, nil
}

func writeTablePrefsCookie(c echo.Context, cfg *config.Config, tableKey, encoded string) {
	http.SetCookie(c.Response(), &http.Cookie{ //nolint:gosec // local dev runs over plain HTTP; Secure enforced over HTTPS/prod.
		Name:     tableCookiePrefix + tableKey,
		Value:    encoded,
		Path:     "/",
		MaxAge:   tableCookieMaxAge,
		HttpOnly: true,
		Secure:   !cfg.IsDev() && isHTTPSRequest(c.Request()),
		SameSite: http.SameSiteLaxMode,
	})
}

func defaultTableColumns(defs []tableColumnDef) []view.TableColumnView {
	out := make([]view.TableColumnView, 0, len(defs))
	for _, d := range defs {
		out = append(out, view.TableColumnView{
			Key:     d.key,
			Label:   d.label,
			Visible: d.defaultVisible,
		})
	}

	return out
}

type tableColState struct {
	key     string
	visible bool
}

type columnMoveDir int

const (
	columnMoveUp   columnMoveDir = -1
	columnMoveDown columnMoveDir = 1
)

type columnMoveSpec struct {
	dir columnMoveDir
	key string
}

func parseColumnMove(raw string) (columnMoveSpec, bool) {
	dirStr, key, ok := strings.Cut(strings.TrimSpace(raw), ":")
	if !ok || key == "" {
		return columnMoveSpec{}, false
	}

	switch dirStr {
	case "up":
		return columnMoveSpec{dir: columnMoveUp, key: key}, true
	case "down":
		return columnMoveSpec{dir: columnMoveDown, key: key}, true
	default:
		return columnMoveSpec{}, false
	}
}

func normalizeTableColumns(defs []tableColumnDef, ordered []tableColState, fallbackVisible func(d tableColumnDef) bool) []view.TableColumnView {
	defByKey := make(map[string]tableColumnDef, len(defs))
	for _, d := range defs {
		defByKey[d.key] = d
	}

	seen := make(map[string]struct{}, len(defs))
	out := make([]view.TableColumnView, 0, len(defs))

	for _, item := range ordered {
		def, valid := defByKey[item.key]
		if !valid {
			continue
		}
		if _, dup := seen[item.key]; dup {
			continue
		}
		seen[item.key] = struct{}{}
		out = append(out, view.TableColumnView{
			Key:     def.key,
			Label:   def.label,
			Visible: item.visible,
		})
	}

	for _, d := range defs {
		if _, ok := seen[d.key]; !ok {
			out = append(out, view.TableColumnView{
				Key:     d.key,
				Label:   d.label,
				Visible: fallbackVisible(d),
			})
		}
	}

	return out
}

func parseTableCookie(raw, tableKey string, defs []tableColumnDef) ([]view.TableColumnView, int) {
	pageSize := defaultTablePageSize(tableKey)
	if strings.TrimSpace(raw) == "" {
		return defaultTableColumns(defs), pageSize
	}

	colsPart := raw
	if prefix, rest, hasPipe := strings.Cut(raw, "|"); hasPipe {
		if psRaw, ok := strings.CutPrefix(strings.TrimSpace(prefix), "ps:"); ok {
			if parsed, err := strconv.Atoi(psRaw); err == nil {
				pageSize = normalizeTablePageSize(tableKey, parsed)
			}
		}
		colsPart = rest
	}

	var entries []tableColState
	for part := range strings.SplitSeq(colsPart, ",") {
		key, flag, hasSep := strings.Cut(strings.TrimSpace(part), ":")
		if !hasSep {
			continue
		}
		entries = append(entries, tableColState{key: key, visible: flag == "1"})
	}

	return normalizeTableColumns(defs, entries, func(d tableColumnDef) bool { return d.defaultVisible }), pageSize
}

func encodeTableCookie(cols []view.TableColumnView, pageSize int) string {
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		bit := "0"
		if c.Visible {
			bit = "1"
		}
		parts = append(parts, c.Key+":"+bit)
	}
	encoded := strings.Join(parts, ",")
	if pageSize > 0 {
		return "ps:" + strconv.Itoa(pageSize) + "|" + encoded
	}
	return encoded
}

func defaultTablePageSize(tableKey string) int {
	opts := tablePageSizeOptions[tableKey]
	if len(opts) == 0 {
		return 0
	}
	return opts[0]
}

func normalizeTablePageSize(tableKey string, n int) int {
	opts := tablePageSizeOptions[tableKey]
	if len(opts) == 0 {
		return 0
	}
	if slices.Contains(opts, n) {
		return n
	}
	return opts[0]
}

func buildColumnsFromForm(order, visible []string, defs []tableColumnDef) []view.TableColumnView {
	entries := make([]tableColState, 0, len(order))
	for _, key := range order {
		entries = append(entries, tableColState{key: key, visible: slices.Contains(visible, key)})
	}

	return normalizeTableColumns(defs, entries, func(d tableColumnDef) bool { return slices.Contains(visible, d.key) })
}

func applyColumnMove(cols []view.TableColumnView, rawMove string) {
	spec, ok := parseColumnMove(rawMove)
	if !ok {
		return
	}

	for i, c := range cols {
		if c.Key == spec.key {
			target := i + int(spec.dir)
			if target >= 0 && target < len(cols) {
				cols[i], cols[target] = cols[target], cols[i]
			}
			return
		}
	}
}

func buildTablePrefsView(tableKey, dialogID, returnTo string, cols []view.TableColumnView, pageSize int) view.TablePrefsView {
	for i := range cols {
		cols[i].IsFirstMovable = i == 0
		cols[i].IsLastMovable = i == len(cols)-1
	}

	pinnedFirst := tablePinnedFirstLabels[tableKey]
	if pinnedFirst == "" {
		pinnedFirst = "Monitored"
	}

	return view.TablePrefsView{
		TableKey:         tableKey,
		DialogID:         dialogID,
		ReturnTo:         returnTo,
		PinnedFirstLabel: pinnedFirst,
		PageSize:         pageSize,
		PageSizeOptions:  tablePageSizeOptions[tableKey],
		Columns:          cols,
	}
}
