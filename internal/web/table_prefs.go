package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	tableKeyChapters      = "chapters"
	tableCookiePrefix     = "chaptercity_table_"
	tableCookieMaxAge     = 365 * 24 * 60 * 60
	chaptersTableDialogID = "table-options-chapters"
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
		{key: "released", label: "Release Date", defaultVisible: true},
		{key: "pages", label: "Pages", defaultVisible: false},
		{key: colKeySize, label: "File Size", defaultVisible: false},
		{key: colKeyLanguage, label: "Language", defaultVisible: false},
		{key: colKeyGroup, label: "Group", defaultVisible: false},
		{key: colKeyScore, label: "Score", defaultVisible: false},
		{key: jsonKeyStatus, label: "Status", defaultVisible: true},
	},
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

	cols := parseTableCookie(raw, defs)
	return buildTablePrefsView(tableKey, dialogID, sanitizeReturnPath(returnTo), cols)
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

		var cols []view.TableColumnView
		if c.FormValue("action") == "reset" {
			cols = defaultTableColumns(defs)
		} else {
			formParams, err := c.FormParams()
			if err != nil {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid form data")
			}
			cols = buildColumnsFromForm(formParams["col_order"], formParams["visible_cols"], defs)

			if moveSpec := strings.TrimSpace(c.FormValue("move")); moveSpec != "" {
				applyColumnMove(cols, moveSpec)
			}
		}

		prefs := buildTablePrefsView(tableKey, dialogID, returnTo, cols)

		// Up/Down moves inside the open dialog swap only the column list fragment without persisting until Save.
		if IsHTMXPartial(c.Request()) && strings.TrimSpace(c.FormValue("move")) != "" {
			return Render(c, http.StatusOK, components.TableOptionsList(prefs))
		}

		writeTablePrefsCookie(c, cfg, tableKey, encodeTableCookie(prefs.Columns))

		if IsHTMXPartial(c.Request()) {
			c.Response().Header().Set("HX-Refresh", boolTrue)
			return c.NoContent(http.StatusNoContent)
		}

		return c.Redirect(http.StatusSeeOther, returnTo)
	}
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

func parseTableCookie(raw string, defs []tableColumnDef) []view.TableColumnView {
	if strings.TrimSpace(raw) == "" {
		return defaultTableColumns(defs)
	}

	var entries []tableColState
	for part := range strings.SplitSeq(raw, ",") {
		key, flag, hasSep := strings.Cut(strings.TrimSpace(part), ":")
		if !hasSep {
			continue
		}
		entries = append(entries, tableColState{key: key, visible: flag == "1"})
	}

	return normalizeTableColumns(defs, entries, func(d tableColumnDef) bool { return d.defaultVisible })
}

func encodeTableCookie(cols []view.TableColumnView) string {
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		bit := "0"
		if c.Visible {
			bit = "1"
		}
		parts = append(parts, c.Key+":"+bit)
	}

	return strings.Join(parts, ",")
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

func buildTablePrefsView(tableKey, dialogID, returnTo string, cols []view.TableColumnView) view.TablePrefsView {
	for i := range cols {
		cols[i].IsFirstMovable = i == 0
		cols[i].IsLastMovable = i == len(cols)-1
	}

	return view.TablePrefsView{
		TableKey: tableKey,
		DialogID: dialogID,
		ReturnTo: returnTo,
		Columns:  cols,
	}
}
