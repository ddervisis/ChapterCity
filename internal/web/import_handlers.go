package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/command"
	"github.com/ddervisis/ChapterCity/internal/jobs"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleImportExistingGet(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		libs, err := libSvc.ListLibraries(ctx)
		if err != nil {
			return err
		}
		qps, err := libSvc.ListQualityProfiles(ctx)
		if err != nil {
			return err
		}
		rps, err := libSvc.ListReleaseProfiles(ctx)
		if err != nil {
			return err
		}

		selectedID := strings.TrimSpace(c.QueryParam("library_id"))
		forcePicker := strings.TrimSpace(c.QueryParam("picker")) == "1"
		if selectedID == "" && !forcePicker && len(libs) == 1 && libs[0].Entity != nil {
			selectedID = libs[0].Entity.ID.String()
		}

		data := view.ImportExistingPageView{
			SelectedLibraryID: selectedID,
			DefaultMonitor:    string(domain.MonitoringNone),
			Libraries:         toLibraryOptions(libs),
			QualityProfiles:   toQPOptions(qps),
			ReleaseProfiles:   toRPOptions(rps),
		}

		if selectedID == "" {
			data.RootFolders = buildImportRootFolderRows(c, libSvc, libs)
		} else {
			applySelectedLibraryDefaults(libs, qps, &data)
			data.Scanning = true
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Library Import", "add", "import")
		return Render(c, http.StatusOK, pages.ImportExistingPage(meta, data))
	}
}

func handleImportScanGet(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		selectedID := strings.TrimSpace(c.QueryParam("library_id"))
		libs, err := libSvc.ListLibraries(ctx)
		if err != nil {
			return err
		}
		qps, err := libSvc.ListQualityProfiles(ctx)
		if err != nil {
			return err
		}
		rps, err := libSvc.ListReleaseProfiles(ctx)
		if err != nil {
			return err
		}

		data := view.ImportExistingPageView{
			SelectedLibraryID: selectedID,
			DefaultMonitor:    string(domain.MonitoringNone),
			Libraries:         toLibraryOptions(libs),
			QualityProfiles:   toQPOptions(qps),
			ReleaseProfiles:   toRPOptions(rps),
		}
		populateSelectedLibraryImport(ctx, libSvc, libs, qps, &data)
		return Render(c, http.StatusOK, pages.ImportBatchShell(data))
	}
}

func applySelectedLibraryDefaults(libs []library.Summary, qps []*ent.QualityProfile, data *view.ImportExistingPageView) {
	if selectedLib := findLibraryByID(libs, data.SelectedLibraryID); selectedLib != nil && selectedLib.Entity != nil {
		data.SelectedLibraryName = selectedLib.Entity.Name
		data.SelectedLibraryPath = selectedLib.Entity.RootPath
		if selectedLib.Entity.DefaultQualityProfileID != uuid.Nil {
			data.DefaultQualityID = selectedLib.Entity.DefaultQualityProfileID.String()
		}
		if selectedLib.Entity.DefaultReleaseProfileID != nil {
			data.DefaultReleaseID = selectedLib.Entity.DefaultReleaseProfileID.String()
		}
	}
	if data.DefaultQualityID == "" && len(qps) > 0 {
		data.DefaultQualityID = qps[0].ID.String()
	}
}

func populateSelectedLibraryImport(ctx context.Context, libSvc LibraryService, libs []library.Summary, qps []*ent.QualityProfile, data *view.ImportExistingPageView) {
	applySelectedLibraryDefaults(libs, qps, data)

	libUUID, err := uuid.Parse(data.SelectedLibraryID)
	if err != nil {
		return
	}
	folders, sErr := libSvc.ScanUnmappedFolders(ctx, libUUID)
	if sErr != nil {
		data.ScanError = "Failed scanning root folder: " + sErr.Error()
		return
	}
	data.UnmappedFolders, data.SelectedCount = mapUnmappedFoldersToView(folders, data.DefaultMonitor, data.DefaultQualityID, data.DefaultReleaseID)
}

func handleImportExistingSearch(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		query := strings.TrimSpace(c.QueryParam("q"))
		folderName := strings.TrimSpace(c.QueryParam("folder_name"))
		libID := strings.TrimSpace(c.QueryParam("library_id"))
		idx, _ := strconv.Atoi(strings.TrimSpace(c.QueryParam("index")))

		var matches []view.SearchResultView
		if query != "" {
			nsfwAllowed, _ := libSvc.GetNSFWEnabled(ctx)
			hits, sErr := libSvc.SearchExternal(ctx, query, nsfwAllowed)
			if sErr == nil {
				if len(hits) > 6 {
					hits = hits[:6]
				}
				matches = mapSearchHitsToView(hits, nil, nil)
			}
		}

		candidates := view.ImportFolderCandidatesView{
			Index:       idx,
			LibraryID:   libID,
			FolderName:  folderName,
			SearchQuery: query,
			Matches:     matches,
		}
		return Render(c, http.StatusOK, pages.ImportFolderCandidates(candidates))
	}
}

func handleImportSelectMatch() echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		idx, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("index")))
		libID := strings.TrimSpace(c.FormValue("library_id"))
		folderName := strings.TrimSpace(c.FormValue("folder_name"))

		match := view.SearchResultView{
			AniListID:      strings.TrimSpace(c.FormValue("anilist_id")),
			MangaDexID:     strings.TrimSpace(c.FormValue("mangadex_id")),
			MangaUpdatesID: strings.TrimSpace(c.FormValue("mangaupdates_id")),
			TitleCanonical: strings.TrimSpace(c.FormValue("title_canonical")),
			StartYear:      strings.TrimSpace(c.FormValue("start_year")),
			MediaType:      strings.TrimSpace(c.FormValue("media_type")),
		}
		if srcRaw := strings.TrimSpace(c.FormValue("sources")); srcRaw != "" {
			match.Sources = strings.Split(srcRaw, ",")
		}

		form, _ := c.FormParams()
		selectedSet := make(map[string]bool, len(form["selected"])+1)
		for _, raw := range form["selected"] {
			selectedSet[strings.TrimSpace(raw)] = true
		}
		selectedSet[strconv.Itoa(idx)] = true

		folder := view.UnmappedFolderView{
			Index:            idx,
			FolderName:       folderName,
			SearchQuery:      match.TitleCanonical,
			Selected:         true,
			SelectedMatch:    &match,
			SuggestedMatches: []view.SearchResultView{match},
		}
		return Render(c, http.StatusOK, pages.ImportSelectMatchSwapResponse(libID, folder, len(selectedSet)))
	}
}

func handleImportSelection() echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		form, err := c.FormParams()
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid selection form")
		}

		mode := strings.ToLower(strings.TrimSpace(c.FormValue("select_mode")))
		if mode == "all" || mode == "none" {
			var (
				rows  []view.ImportRowCheckOOB
				count int
			)
			for _, rawIdx := range form["row_index"] {
				idx, pErr := strconv.Atoi(strings.TrimSpace(rawIdx))
				if pErr != nil {
					continue
				}
				folderName := strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_name", idx)))
				hasMatch := rowHasMetadataID(c, idx)
				checked := mode == "all" && hasMatch
				if checked {
					count++
				}
				rows = append(rows, view.ImportRowCheckOOB{
					Index:      idx,
					FolderName: folderName,
					Checked:    checked,
					Disabled:   !hasMatch,
				})
			}
			return Render(c, http.StatusOK, pages.ImportSelectionBulkSwapResponse(rows, count))
		}

		count := 0
		for _, raw := range form["selected"] {
			if idx, pErr := strconv.Atoi(strings.TrimSpace(raw)); pErr == nil && rowHasMetadataID(c, idx) {
				count++
			}
		}
		return Render(c, http.StatusOK, pages.ImportBatchSubmitButton(count, true))
	}
}

func handleImportApplyDefaults(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		form, err := c.FormParams()
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid defaults form")
		}
		field := strings.ToLower(strings.TrimSpace(c.FormValue("apply_field")))
		value := strings.TrimSpace(c.FormValue("bulk_" + field))

		indices := make([]int, 0, len(form["row_index"]))
		for _, raw := range form["row_index"] {
			if idx, pErr := strconv.Atoi(strings.TrimSpace(raw)); pErr == nil {
				indices = append(indices, idx)
			}
		}

		ctx := c.Request().Context()
		var qps, rps []view.SelectOption
		switch field {
		case colKeyQuality:
			rows, qErr := libSvc.ListQualityProfiles(ctx)
			if qErr != nil {
				return qErr
			}
			qps = toQPOptions(rows)
		case colKeyRelease:
			rows, rErr := libSvc.ListReleaseProfiles(ctx)
			if rErr != nil {
				return rErr
			}
			rps = toRPOptions(rows)
		}

		return Render(c, http.StatusOK, pages.ImportApplyDefaultsOOBResponse(field, value, indices, qps, rps))
	}
}

func handleImportBatchPost(_ LibraryService, tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		libID, err := uuid.Parse(strings.TrimSpace(c.FormValue("library_id")))
		if err != nil {
			return redirectWithError(c, "/add/import", "Select a valid root folder.")
		}
		returnPath := "/add/import?library_id=" + libID.String()
		if tasks == nil {
			return redirectWithError(c, returnPath, "Task queue unavailable.")
		}

		form, err := c.FormParams()
		if err != nil {
			return redirectWithError(c, returnPath, "Invalid batch import form.")
		}

		queued, skipped, queuedIndices := enqueueSelectedImportFolders(c, libID, tasks, form["selected"])
		if queued == 0 && len(queuedIndices) == 0 {
			msg := "Select at least one matched folder to import."
			if IsHTMXPartial(c.Request()) {
				return Render(c, http.StatusOK, pages.ImportBatchQueuedOOBResponse(nil, 0, msg))
			}
			return redirectWithError(c, returnPath, msg)
		}

		msg := fmt.Sprintf("Queued import of %d series — track progress in Tasks.", queued)
		if skipped > 0 {
			msg = fmt.Sprintf("Queued import of %d series (%d skipped without a match).", queued, skipped)
		}
		if IsHTMXPartial(c.Request()) {
			remaining := max(0, len(form["selected"])-len(queuedIndices))
			return Render(c, http.StatusOK, pages.ImportBatchQueuedOOBResponse(queuedIndices, remaining, msg))
		}
		return redirectWithNotice(c, "/", msg)
	}
}

func enqueueSelectedImportFolders(c echo.Context, libID uuid.UUID, tasks TaskQueueService, selected []string) (queued, skipped int, queuedIndices []int) {
	for _, rawIdx := range selected {
		idx, pErr := strconv.Atoi(strings.TrimSpace(rawIdx))
		if pErr != nil {
			continue
		}
		folderName := strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_name", idx)))
		if folderName == "" || !rowHasMetadataID(c, idx) {
			skipped++
			continue
		}

		body := map[string]any{
			"library_id":         libID.String(),
			"folder_name":        folderName,
			"anilist_id":         strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_anilist_id", idx))),
			"mangadex_id":        strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_mangadex_id", idx))),
			"mangaupdates_id":    strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_mangaupdates_id", idx))),
			"title_hint":         strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_title_hint", idx))),
			"quality_profile_id": strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_quality_profile_id", idx))),
			"release_profile_id": strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_release_profile_id", idx))),
			"monitoring_mode":    strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_monitoring_mode", idx))),
		}

		_, created, qErr := tasks.Enqueue(c.Request().Context(), jobs.EnqueueInput{
			Name:     command.NameLibraryImport,
			DedupKey: "import:" + libID.String() + ":" + strings.ToLower(folderName),
			Body:     body,
		})
		if qErr != nil {
			skipped++
			continue
		}
		if created {
			queued++
		}
		queuedIndices = append(queuedIndices, idx)
	}
	return queued, skipped, queuedIndices
}

func handleImportExistingPost(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		libID, err := uuid.Parse(strings.TrimSpace(c.FormValue("library_id")))
		if err != nil {
			return redirectWithError(c, "/add/import", "Select a valid library.")
		}

		created, scanRes, err := libSvc.ImportExistingFolder(c.Request().Context(), library.ImportExistingInput{
			FolderName: strings.TrimSpace(c.FormValue("folder_name")),
			AddSeriesInput: library.AddSeriesInput{
				LibraryID:        libID,
				AniListID:        parseOptionalInt(c.FormValue("anilist_id")),
				MangaDexID:       strings.TrimSpace(c.FormValue("mangadex_id")),
				MangaUpdatesID:   parseOptionalInt64(c.FormValue("mangaupdates_id")),
				TitleHint:        strings.TrimSpace(c.FormValue("title_hint")),
				QualityProfileID: parseUUIDOrNil(c.FormValue("quality_profile_id")),
				ReleaseProfileID: parseOptionalUUID(c.FormValue("release_profile_id")),
				MonitoringMode:   domain.ParseMonitoringMode(c.FormValue("monitoring_mode")),
			},
		})
		if err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) {
				return redirectWithError(c, "/add/import?library_id="+libID.String(), err.Error())
			}

			return err
		}

		matched := 0
		unmatched := 0
		if scanRes != nil {
			matched = scanRes.ChaptersMatched
			unmatched = scanRes.UnmatchedFiles
		}
		msg := fmt.Sprintf("Imported existing folder and matched %d chapter(s).", matched)
		if unmatched > 0 {
			msg = fmt.Sprintf("Imported existing folder (%d chapter(s) matched, %d file(s) unmatched — open Manage Files to map them).", matched, unmatched)
		}
		return redirectWithNotice(c, "/series/"+created.ID.String(), msg)
	}
}

func rowHasMetadataID(c echo.Context, idx int) bool {
	return strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_anilist_id", idx))) != "" ||
		strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_mangadex_id", idx))) != "" ||
		strings.TrimSpace(c.FormValue(fmt.Sprintf("folder_%d_mangaupdates_id", idx))) != ""
}

func buildImportRootFolderRows(c echo.Context, libSvc LibraryService, libs []library.Summary) []view.ImportRootFolderRowView {
	ctx := c.Request().Context()
	out := make([]view.ImportRootFolderRowView, 0, len(libs))
	for _, lib := range libs {
		if lib.Entity == nil {
			continue
		}
		unmapped, err := libSvc.CountUnmappedFolders(ctx, lib.Entity.ID)
		accessible := err == nil && lib.RootPathAccessible
		freeLabel := "—"
		if freeBytes, ok := statFreeBytes(lib.Entity.RootPath); ok {
			freeLabel = formatByteSize(freeBytes)
		}
		out = append(out, view.ImportRootFolderRowView{
			ID:            lib.Entity.ID.String(),
			Name:          lib.Entity.Name,
			RootPath:      lib.Entity.RootPath,
			FreeSpace:     freeLabel,
			UnmappedCount: unmapped,
			Accessible:    accessible,
		})
	}
	return out
}

func statFreeBytes(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, false
	}
	if st.Bsize <= 0 {
		return 0, false
	}
	bsize := uint64(st.Bsize)
	avail := st.Bavail * bsize
	if avail > uint64(1<<62) {
		return 1 << 62, true
	}
	return int64(avail), true
}

func findLibraryByID(libs []library.Summary, id string) *library.Summary {
	for i := range libs {
		if libs[i].Entity != nil && libs[i].Entity.ID.String() == id {
			return &libs[i]
		}
	}
	return nil
}

func parseUUIDOrNil(raw string) uuid.UUID {
	if parsed, err := uuid.Parse(strings.TrimSpace(raw)); err == nil {
		return parsed
	}

	return uuid.Nil
}

func mapUnmappedFoldersToView(folders []library.UnmappedFolder, defaultMonitor, defaultQP, defaultRP string) ([]view.UnmappedFolderView, int) {
	out := make([]view.UnmappedFolderView, 0, len(folders))
	selectedCount := 0
	for i, f := range folders {
		hits := make([]library.ExternalSearchHit, 0, len(f.SuggestedMatches))
		for _, m := range f.SuggestedMatches {
			hits = append(hits, library.ExternalSearchHit{Result: m})
		}
		mappedMatches := mapSearchHitsToView(hits, nil, nil)
		var selMatch *view.SearchResultView
		selected := false
		if len(mappedMatches) > 0 {
			m := mappedMatches[0]
			selMatch = &m
			selected = true
			selectedCount++
		}
		out = append(out, view.UnmappedFolderView{
			Index:            i,
			FolderName:       f.FolderName,
			SearchQuery:      f.SearchQuery,
			ComicInfoSeries:  f.ComicInfoSeries,
			ArchiveCount:     f.ArchiveCount,
			SampleFiles:      f.SampleFiles,
			Selected:         selected,
			MonitoringMode:   defaultMonitor,
			QualityProfileID: defaultQP,
			ReleaseProfileID: defaultRP,
			SelectedMatch:    selMatch,
			SuggestedMatches: mappedMatches,
		})
	}
	return out, selectedCount
}
