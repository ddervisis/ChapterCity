package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/domain"
	entindexer "github.com/ddervisis/ChapterCity/internal/ent/indexer"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const starterCustomYAML = `schema_version: 1
id: custom-scans
name: My Custom Scans
base_url: https://scans.example
preset: mangastream
language: en
rate_limit_ms: 800
use_flaresolverr: false
pages:
  image_headers:
    Referer: "{{chapter_url}}"
`

func handleIndexersGet(authSvc AuthService, libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		data, err := buildIndexersPageView(c.Request().Context(), acq)
		if err != nil {
			return err
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Settings — Indexers", "settings", "indexers")
		return Render(c, http.StatusOK, pages.IndexersPage(meta, data))
	}
}

func buildIndexersPageView(ctx context.Context, acq AcquisitionService) (view.IndexersPageView, error) {
	data := view.IndexersPageView{
		NewYAMLTemplate: starterCustomYAML,
	}
	if acq == nil {
		return data, nil
	}

	gs, err := acq.GetGlobalSettings(ctx)
	if err != nil {
		return data, err
	}
	idxRows, err := acq.ListIndexers(ctx)
	if err != nil {
		return data, err
	}

	data.FlareSolverrURL = gs.FlareSolverrURL
	data.BrowserCDPURL = gs.BrowserCDPURL
	data.SourceManifestURL = gs.SourceManifestURL
	if sel, sErr := acq.GetManifestSelection(); sErr == nil {
		data.ManifestFilterEnabled = sel.FilterEnabled
		data.ManifestSelectedCount = len(sel.SelectedIDs)
	}

	loadedDefs := acq.ListDefinitions()
	defNames := make(map[string]string, len(loadedDefs))
	for _, loaded := range loadedDefs {
		defNames[loaded.Def.ID] = loaded.Def.Name
	}

	allMapped := mapIndexersToView(idxRows)
	configured, idxByDefID := splitIndexersByYAMLDef(allMapped, defNames)
	data.Indexers = configured

	for _, loaded := range loadedDefs {
		linked := idxByDefID[loaded.Def.ID]
		data.Definitions = append(data.Definitions, view.YAMLDefinitionView{
			ID:              loaded.Def.ID,
			Name:            loaded.Def.Name,
			BaseURL:         loaded.Def.BaseURL,
			Mirrors:         append([]string(nil), loaded.Def.Mirrors...),
			Preset:          string(loaded.Def.Preset),
			Language:        loaded.Def.Language,
			Tier:            string(loaded.Tier),
			RateLimitMS:     loaded.Def.RateLimitMS,
			UseFlareSolverr: loaded.Def.UseFlareSolver,
			HasIndexer:      linked != nil,
			Indexer:         linked,
			RawYAML:         loaded.RawYAML,
		})
	}

	return data, nil
}

// splitIndexersByYAMLDef binds at most one direct_yaml indexer per loaded definition ID
// (preferring the canonical definition name) so legacy duplicate rows stay visible and
// deletable in Configured Indexers instead of being silently hidden.
func splitIndexersByYAMLDef(rows []view.IndexerRowView, defNames map[string]string) ([]view.IndexerRowView, map[string]*view.IndexerRowView) {
	configured := make([]view.IndexerRowView, 0, len(rows))
	idxByDefID := make(map[string]*view.IndexerRowView, len(rows))
	for i := range rows {
		row := rows[i]
		if row.Kind != string(entindexer.KindDirectYaml) || row.DefinitionID == "" {
			configured = append(configured, row)
			continue
		}
		defName, hasDef := defNames[row.DefinitionID]
		if !hasDef {
			configured = append(configured, row)
			continue
		}
		existing, taken := idxByDefID[row.DefinitionID]
		if !taken {
			rowCopy := row
			idxByDefID[row.DefinitionID] = &rowCopy
			continue
		}
		if strings.EqualFold(row.Name, defName) && !strings.EqualFold(existing.Name, defName) {
			configured = append(configured, *existing)
			rowCopy := row
			idxByDefID[row.DefinitionID] = &rowCopy
			continue
		}
		configured = append(configured, row)
	}
	return configured, idxByDefID
}

func handleIndexersGlobalPost(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}

		gs := acquisition.GlobalSettings{
			FlareSolverrURL:   c.FormValue("flaresolverr_url"),
			BrowserCDPURL:     c.FormValue("browser_cdp_url"),
			SourceManifestURL: c.FormValue("source_manifest_url"),
		}
		if err := acq.UpdateGlobalSettings(c.Request().Context(), gs); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) {
				return redirectWithError(c, "/settings/indexers", err.Error())
			}
			return err
		}

		return redirectWithNotice(c, "/settings/indexers", "Indexer settings saved.")
	}
}

func handleIndexersSyncPost(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}

		res, err := acq.SyncDefinitions(c.Request().Context())
		if err != nil {
			return redirectWithError(c, "/settings/indexers", "Definition sync failed: "+err.Error())
		}

		return redirectWithNotice(c, "/settings/indexers", res.FormatSummary())
	}
}

func handleIndexersManifestBrowse(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}

		cat, err := acq.BrowseManifest(c.Request().Context())
		if err != nil {
			return Render(c, http.StatusOK, pages.ManifestSourcesFragment(view.ManifestSourcesView{
				Error: indexer.RedactURLError(err).Error(),
			}))
		}

		v := view.ManifestSourcesView{
			ManifestURL:   cat.ManifestURL,
			FilterEnabled: cat.FilterEnabled,
			Items:         make([]view.ManifestSourceRowView, 0, len(cat.Items)),
		}
		for _, item := range cat.Items {
			v.Items = append(v.Items, view.ManifestSourceRowView{
				ID:          item.Entry.ID,
				Name:        item.Entry.DisplayName(),
				Version:     item.Entry.Version,
				Language:    item.Entry.Language,
				NSFW:        item.Entry.NSFW,
				BaseURL:     item.Entry.BaseURL,
				Preset:      item.Entry.Preset,
				Description: item.Entry.Description,
				Selected:    item.Selected,
				Synced:      item.Synced,
				HasCustom:   item.HasCustom,
				HasIndexer:  item.HasIndexer,
			})
		}

		return Render(c, http.StatusOK, pages.ManifestSourcesFragment(v))
	}
}

func handleIndexersManifestSave(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}

		params, err := c.FormParams()
		if err != nil {
			return redirectWithError(c, "/settings/indexers", "Invalid manifest selection form.")
		}
		selectedIDs := params["definition_id"]
		autoEnable := c.FormValue("auto_enable") == boolTrue

		res, enabledCount, err := acq.SaveManifestSelectionAndSync(c.Request().Context(), selectedIDs, autoEnable)
		if err != nil {
			return redirectWithError(c, "/settings/indexers", "Manifest sync failed: "+indexer.RedactURLError(err).Error())
		}

		msg := "Saved source selection. " + res.FormatSummary()
		if enabledCount > 0 {
			msg += fmt.Sprintf(" Auto-enabled %d indexer(s).", enabledCount)
		}

		return redirectWithNotice(c, "/settings/indexers", msg)
	}
}

func handleIndexersTestFlareSolverr(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		return renderProxyTestResult(c, acq, "FlareSolverr", func(ctx context.Context) error {
			return acq.TestFlareSolverr(ctx, c.FormValue("flaresolverr_url"))
		})
	}
}

func handleIndexersTestBrowserCDP(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		return renderProxyTestResult(c, acq, "Headless Browser", func(ctx context.Context) error {
			return acq.TestBrowserCDP(ctx, c.FormValue("browser_cdp_url"))
		})
	}
}

func renderProxyTestResult(c echo.Context, acq AcquisitionService, label string, run func(context.Context) error) error {
	SetVaryHTMX(c)
	if acq == nil {
		return domain.ErrNotFound
	}

	err := run(c.Request().Context())
	if IsHTMXPartial(c.Request()) {
		c.Response().Header().Set("HX-Reswap", "none")
		if err != nil {
			return Render(c, http.StatusOK, components.ToastErrorOOB(label+" test failed: "+indexer.RedactURLError(err).Error()))
		}
		return Render(c, http.StatusOK, components.ToastOOB(label+" connection succeeded."))
	}

	if err != nil {
		return redirectWithError(c, "/settings/indexers", label+" test failed: "+indexer.RedactURLError(err).Error())
	}
	return redirectWithNotice(c, "/settings/indexers", label+" connection succeeded.")
}

func handleIndexersReloadDefinitions(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}
		if err := acq.ReloadDefinitions(); err != nil {
			msg := "Reload failed: " + err.Error()
			if IsHTMXPartial(c.Request()) {
				c.Response().Header().Set("HX-Reswap", "none")
				return Render(c, http.StatusBadRequest, components.ToastErrorOOB(msg))
			}
			return redirectWithError(c, "/settings/indexers", msg)
		}

		const msg = "Reloaded YAML scanlator definitions from disk."
		if IsHTMXPartial(c.Request()) {
			data, err := buildIndexersPageView(c.Request().Context(), acq)
			if err != nil {
				return err
			}
			return Render(c, http.StatusOK, pages.YAMLDefinitionsSwapResponse(data, ReadShowAdvanced(c.Request()), msg))
		}

		return redirectWithNotice(c, "/settings/indexers", msg)
	}
}

func handleIndexersCreate(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}

		in := parseIndexerForm(c)
		if _, err := acq.CreateIndexer(c.Request().Context(), in); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/indexers", err.Error())
			}
			return err
		}

		return redirectWithNotice(c, "/settings/indexers", "Indexer added.")
	}
}

func handleIndexersUpdate(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		in := parseIndexerForm(c)
		if _, err := acq.UpdateIndexer(c.Request().Context(), id, in); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) {
				return redirectWithError(c, "/settings/indexers", err.Error())
			}
			return err
		}

		return redirectWithNotice(c, "/settings/indexers", "Indexer updated.")
	}
}

func handleIndexersDelete(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if err := acq.DeleteIndexer(c.Request().Context(), id); err != nil {
			return err
		}

		if IsHTMXPartial(c.Request()) {
			data, err := buildIndexersPageView(c.Request().Context(), acq)
			if err != nil {
				return err
			}
			return Render(c, http.StatusOK, pages.ConfiguredIndexersSwapResponse(data, ReadShowAdvanced(c.Request()), "Indexer removed."))
		}

		return redirectWithNotice(c, "/settings/indexers", "Indexer removed.")
	}
}

func handleIndexersToggle(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		name, enabled, err := toggleConfiguredIndexer(c.Request().Context(), acq, id)
		if err != nil {
			return err
		}
		msg := fmt.Sprintf("Disabled %s.", name)
		if enabled {
			msg = fmt.Sprintf("Enabled %s.", name)
		}

		if IsHTMXPartial(c.Request()) {
			data, err := buildIndexersPageView(c.Request().Context(), acq)
			if err != nil {
				return err
			}
			return Render(c, http.StatusOK, pages.ConfiguredIndexersSwapResponse(data, ReadShowAdvanced(c.Request()), msg))
		}

		return redirectWithNotice(c, "/settings/indexers", msg)
	}
}

func handleYAMLDefinitionToggle(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}
		defID := strings.TrimSpace(c.Param("id"))
		if defID == "" {
			return domain.ErrNotFound
		}

		name, enabled, err := toggleYAMLDefinitionIndexer(c.Request().Context(), acq, defID)
		if err != nil {
			if IsHTMXPartial(c.Request()) {
				c.Response().Header().Set("HX-Reswap", "none")
				return Render(c, http.StatusBadRequest, components.ToastErrorOOB(err.Error()))
			}
			return redirectWithError(c, "/settings/indexers", err.Error())
		}

		msg := fmt.Sprintf("Disabled %s.", name)
		if enabled {
			msg = fmt.Sprintf("Enabled %s.", name)
		}

		if IsHTMXPartial(c.Request()) {
			data, err := buildIndexersPageView(c.Request().Context(), acq)
			if err != nil {
				return err
			}
			def, ok := findYAMLDefinitionView(data.Definitions, defID)
			if !ok {
				return domain.ErrNotFound
			}
			return Render(c, http.StatusOK, pages.YAMLDefinitionCardSwapResponse(def, data.Definitions, ReadShowAdvanced(c.Request()), msg))
		}

		return redirectWithNotice(c, "/settings/indexers", msg)
	}
}

func toggleConfiguredIndexer(ctx context.Context, acq AcquisitionService, id uuid.UUID) (name string, enabled bool, err error) {
	rows, err := acq.ListIndexers(ctx)
	if err != nil {
		return "", false, err
	}
	for _, row := range rows {
		if row.Entity.ID != id {
			continue
		}
		next := !row.Entity.Enabled
		in := acquisition.IndexerInput{
			Name:                    row.Entity.Name,
			Kind:                    row.Entity.Kind,
			BaseURL:                 row.Entity.BaseURL,
			DefinitionID:            row.Entity.DefinitionID,
			Priority:                row.Entity.Priority,
			RateLimitRPM:            row.Entity.RateLimitRpm,
			Enabled:                 next,
			EnableRSS:               row.Entity.EnableRss,
			EnableInteractiveSearch: row.Entity.EnableInteractiveSearch,
			EnableAutoSearch:        row.Entity.EnableAutoSearch,
			UseFlareSolverr:         row.Entity.UseFlaresolverr,
		}
		if _, err := acq.UpdateIndexer(ctx, id, in); err != nil {
			return "", false, err
		}
		return row.Entity.Name, next, nil
	}
	return "", false, domain.ErrNotFound
}

func toggleYAMLDefinitionIndexer(ctx context.Context, acq AcquisitionService, defID string) (name string, enabled bool, err error) {
	rows, err := acq.ListIndexers(ctx)
	if err != nil {
		return "", false, err
	}
	for _, row := range rows {
		if row.Entity.Kind == entindexer.KindDirectYaml && row.Entity.DefinitionID == defID {
			return toggleConfiguredIndexer(ctx, acq, row.Entity.ID)
		}
	}

	for _, loaded := range acq.ListDefinitions() {
		if loaded.Def.ID != defID {
			continue
		}
		_, err := acq.CreateIndexer(ctx, acquisition.IndexerInput{
			Name:                    loaded.Def.Name,
			Kind:                    entindexer.KindDirectYaml,
			DefinitionID:            loaded.Def.ID,
			Priority:                25,
			RateLimitRPM:            30,
			Enabled:                 true,
			EnableRSS:               true,
			EnableInteractiveSearch: true,
			EnableAutoSearch:        true,
			UseFlareSolverr:         loaded.Def.UseFlareSolver,
		})
		return loaded.Def.Name, true, err
	}

	return "", false, domain.ErrNotFound
}

func findYAMLDefinitionView(defs []view.YAMLDefinitionView, id string) (view.YAMLDefinitionView, bool) {
	for _, d := range defs {
		if d.ID == id {
			return d, true
		}
	}
	return view.YAMLDefinitionView{}, false
}

func handleIndexersTest(acq AcquisitionService) echo.HandlerFunc {
	return handleIDTestAction("/settings/indexers", "Indexer test passed.", func(ctx context.Context, id uuid.UUID) error {
		if acq == nil {
			return domain.ErrNotFound
		}
		return acq.TestIndexer(ctx, id)
	})
}

func handleIDTestAction(redirectPath, successMsg string, testFn func(ctx context.Context, id uuid.UUID) error) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		testErr := testFn(c.Request().Context(), id)
		if IsHTMXPartial(c.Request()) {
			c.Response().Header().Set("HX-Reswap", "none")
			if testErr != nil {
				return Render(c, http.StatusOK, components.ToastErrorOOB("Test failed: "+indexer.RedactURLError(testErr).Error()))
			}
			return Render(c, http.StatusOK, components.ToastOOB(successMsg))
		}

		if testErr != nil {
			return redirectWithError(c, redirectPath, "Test failed: "+indexer.RedactURLError(testErr).Error())
		}
		return redirectWithNotice(c, redirectPath, successMsg)
	}
}

func handleYAMLDefinitionSave(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}

		raw := c.FormValue("yaml_body")
		def, err := acq.SaveCustomDefinition([]byte(raw))
		if err != nil {
			return redirectWithError(c, "/settings/indexers", err.Error())
		}

		return redirectWithNotice(c, "/settings/indexers", fmt.Sprintf("Saved custom YAML definition %q (%s).", def.Name, def.ID))
	}
}

func handleYAMLDefinitionDelete(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}

		id := strings.TrimSpace(c.Param("id"))
		if err := acq.DeleteCustomDefinition(id); err != nil {
			return redirectWithError(c, "/settings/indexers", err.Error())
		}

		return redirectWithNotice(c, "/settings/indexers", fmt.Sprintf("Removed custom override for %q.", id))
	}
}

func handleYAMLDefinitionTestReset() echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		defID := strings.TrimSpace(c.Param("id"))
		return Render(c, http.StatusOK, pages.ScraperTestDialogBody(defID))
	}
}

func handleYAMLDefinitionTest(acq AcquisitionService, tracker *scraperTestTracker) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}

		defID := strings.TrimSpace(c.Param("id"))
		query := strings.TrimSpace(c.FormValue("sample_query"))
		if IsHTMXPartial(c.Request()) && tracker != nil {
			run := tracker.start(c.Request().Context(), acq, defID, query)
			return Render(c, http.StatusOK, pages.ScraperTestFragment(run.snapshot()))
		}

		report, err := acq.TestDefinition(c.Request().Context(), defID, query)
		if err != nil {
			return redirectWithError(c, "/settings/indexers", err.Error())
		}
		v := scraperTestReportToView(report)
		return redirectWithNotice(c, "/settings/indexers", fmt.Sprintf("Tested %s: %d series hit(s), %d sample chapter(s), %d page(s).", v.DefinitionName, len(v.SeriesHits), len(v.SampleChapters), v.SamplePages))
	}
}

func handleYAMLDefinitionTestPoll(tracker *scraperTestTracker) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		defID := strings.TrimSpace(c.Param("id"))
		runID := strings.TrimSpace(c.Param("runID"))
		if tracker == nil {
			return Render(c, http.StatusOK, pages.ScraperTestFragment(view.ScraperTestView{
				DefinitionID: defID,
				Error:        "test run expired; please run again",
			}))
		}
		run, ok := tracker.get(defID, runID)
		if !ok {
			return Render(c, http.StatusOK, pages.ScraperTestFragment(view.ScraperTestView{
				DefinitionID: defID,
				Error:        "test run expired; please run again",
			}))
		}
		return Render(c, http.StatusOK, pages.ScraperTestFragment(run.snapshot()))
	}
}

func parseIndexerForm(c echo.Context) acquisition.IndexerInput {
	prio, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("priority")))
	rpm, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("rate_limit_rpm")))

	return acquisition.IndexerInput{
		Name:                    c.FormValue("name"),
		Kind:                    entindexer.Kind(strings.TrimSpace(c.FormValue("kind"))),
		DefinitionID:            c.FormValue("definition_id"),
		BaseURL:                 c.FormValue("base_url"),
		APIKey:                  c.FormValue("api_key"),
		Categories:              parseIntCSV(c.FormValue("categories")),
		Enabled:                 c.FormValue("enabled") == boolTrue,
		EnableRSS:               c.FormValue("enable_rss") == boolTrue,
		EnableInteractiveSearch: c.FormValue("enable_interactive_search") == boolTrue,
		EnableAutoSearch:        c.FormValue("enable_auto_search") == boolTrue,
		RateLimitRPM:            rpm,
		Priority:                prio,
		UseFlareSolverr:         c.FormValue("use_flaresolverr") == boolTrue,
	}
}

func parseIntCSV(raw string) []int {
	var out []int
	for part := range strings.SplitSeq(raw, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && n > 0 {
			out = append(out, n)
		}
	}

	return out
}

func formatIntCSV(vals []int) string {
	parts := make([]string, 0, len(vals))
	for _, v := range vals {
		parts = append(parts, strconv.Itoa(v))
	}

	return strings.Join(parts, ", ")
}

func mapIndexersToView(rows []acquisition.IndexerSummary) []view.IndexerRowView {
	out := make([]view.IndexerRowView, 0, len(rows))
	for _, r := range rows {
		e := r.Entity
		checked := "Never"
		if e.LastCheckedAt != nil {
			checked = e.LastCheckedAt.UTC().Format("2006-01-02 15:04 UTC")
		}
		out = append(out, view.IndexerRowView{
			ID:                      e.ID.String(),
			Name:                    e.Name,
			Kind:                    string(e.Kind),
			KindLabel:               indexerKindLabel(e.Kind),
			DefinitionID:            e.DefinitionID,
			BaseURL:                 e.BaseURL,
			HasAPIKey:               r.HasAPIKey,
			CategoriesCSV:           formatIntCSV(e.CategoriesJSON),
			Enabled:                 e.Enabled,
			EnableRSS:               e.EnableRss,
			EnableInteractiveSearch: e.EnableInteractiveSearch,
			EnableAutoSearch:        e.EnableAutoSearch,
			RateLimitRPM:            e.RateLimitRpm,
			Priority:                e.Priority,
			UseFlareSolverr:         e.UseFlaresolverr,
			LastError:               e.LastError,
			LastCheckedAt:           checked,
		})
	}

	return out
}

func indexerKindLabel(k entindexer.Kind) string {
	switch k {
	case entindexer.KindTorznab:
		return "Torznab"
	case entindexer.KindNewznab:
		return "Newznab"
	case entindexer.KindDirectMangadex:
		return "MangaDex API"
	case entindexer.KindDirectYaml:
		return "YAML Scanlator"
	default:
		return string(k)
	}
}
