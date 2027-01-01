package web

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/command"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
	"github.com/ddervisis/ChapterCity/internal/jobs"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/metadata"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleSeriesIndex(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		returnTo := c.Request().URL.RequestURI()
		prefs := ReadPosterPrefs(c.Request(), returnTo)
		data, err := buildSeriesIndexView(ctx, libSvc, c.QueryParams(), prefs)
		if err != nil {
			return err
		}

		if IsHTMXPartial(c.Request()) {
			if c.Request().Header.Get("HX-Target") == "series-index-shell" {
				return Render(c, http.StatusOK, pages.SeriesIndexShell(data))
			}
			return Render(c, http.StatusOK, pages.SeriesResultsFragment(data))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Series", "series", "")
		return Render(c, http.StatusOK, pages.SeriesIndexPage(meta, data))
	}
}

func buildSeriesIndexView(ctx context.Context, libSvc LibraryService, params url.Values, prefs view.PosterPrefsView) (view.SeriesIndexView, error) {
	filter := library.SeriesListFilter{
		Query:  strings.TrimSpace(params.Get("q")),
		Status: strings.TrimSpace(params.Get("status")),
		Sort:   strings.TrimSpace(params.Get("sort")),
	}
	libParam := strings.TrimSpace(params.Get("library_id"))
	if libParam != "" {
		if parsed, err := uuid.Parse(libParam); err == nil {
			filter.LibraryID = &parsed
		}
	}

	viewMode := normalizeSeriesViewMode(params.Get("view"))
	sortCol, sortDir := parseSeriesIndexSort(params)

	items, err := libSvc.ListSeries(ctx, filter)
	if err != nil {
		return view.SeriesIndexView{}, err
	}

	libs, err := libSvc.ListLibraries(ctx)
	if err != nil {
		return view.SeriesIndexView{}, err
	}

	cards := make([]view.SeriesCardView, 0, len(items))
	for _, it := range items {
		progressLabel, progressHint, pct := computeSeriesCardProgress(it)
		yearStr := ""
		if it.StartYear != nil {
			yearStr = strconv.Itoa(*it.StartYear)
		}
		cards = append(cards, view.SeriesCardView{
			ID:                 it.ID.String(),
			TitleCanonical:     it.TitleCanonical,
			TitleRomaji:        it.TitleRomaji,
			Synopsis:           it.Synopsis,
			LibraryName:        it.LibraryName,
			QualityProfileName: it.QualityProfileName,
			MediaType:          it.MediaType,
			PublicationStatus:  it.PublicationStatus,
			Monitored:          it.Monitored,
			IsAdult:            it.IsAdult,
			CoverURL:           media.PublicURL(it.CoverKey),
			StartYear:          yearStr,
			OwnedVolumes:       it.OwnedVolumes,
			TotalVolumes:       it.TotalVolumes,
			OwnedChapters:      it.OwnedChapters,
			TotalChapters:      it.TotalChapters,
			MissingMonitored:   it.MissingMonitored,
			ProgressPct:        pct,
			ProgressLabel:      progressLabel,
			ProgressHint:       progressHint,
		})
	}

	sortSeriesCards(cards, sortCol, sortDir)

	return view.SeriesIndexView{
		Query:       filter.Query,
		LibraryID:   libParam,
		Status:      filter.Status,
		Sort:        sortCol,
		SortDir:     sortDir,
		ViewMode:    viewMode,
		Libraries:   toLibraryOptions(libs),
		Series:      cards,
		TotalCount:  len(cards),
		PosterPrefs: prefs,
	}, nil
}

func normalizeSeriesViewMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "table":
		return "table"
	case "overview":
		return "overview"
	default:
		return "grid"
	}
}

func parseSeriesIndexSort(params url.Values) (col, dir string) {
	col = strings.ToLower(strings.TrimSpace(params.Get("sort")))
	switch col {
	case sortColTitle, colKeyLibrary, "format", "status", "monitored", wantedTabMissing, sortColAdded, tableKeyChapters:
	default:
		col = sortColTitle
	}

	dir = strings.ToLower(strings.TrimSpace(params.Get("dir")))
	if dir != sortDirAsc && dir != sortDirDesc {
		switch col {
		case "missing", sortColAdded, "monitored", tableKeyChapters:
			dir = sortDirDesc
		default:
			dir = sortDirAsc
		}
	}
	return col, dir
}

func computeSeriesCardProgress(it library.SeriesListItem) (label, hint string, pct int) {
	chPct := 0
	if it.TotalChapters > 0 {
		chPct = min((it.OwnedChapters*100)/it.TotalChapters, 100)
	}
	volPct := 0
	if it.TotalVolumes > 0 {
		volPct = min((it.OwnedVolumes*100)/it.TotalVolumes, 100)
	}

	if it.OwnedVolumes > 0 && it.TotalVolumes > 0 && (it.OwnedChapters == 0 || volPct >= chPct) {
		label = fmt.Sprintf("%d / %d Vols", it.OwnedVolumes, it.TotalVolumes)
		hint = label
		if it.TotalChapters > 0 {
			hint = fmt.Sprintf("%d / %d Vols · %d / %d Ch.", it.OwnedVolumes, it.TotalVolumes, it.OwnedChapters, it.TotalChapters)
		}
		return label, hint, volPct
	}

	label = fmt.Sprintf("%d / %d", it.OwnedChapters, it.TotalChapters)
	hint = fmt.Sprintf("%d / %d chapters owned", it.OwnedChapters, it.TotalChapters)
	return label, hint, chPct
}

func handleAddSeriesGet(authSvc AuthService, libSvc LibraryService, coverProxy *coverPreviewCache, hitCache *addSearchHitCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		nsfwAllowed, err := libSvc.GetNSFWEnabled(ctx)
		if err != nil {
			return err
		}

		libOpts, qpOpts, rpOpts, err := loadAddSeriesOptions(ctx, libSvc)
		if err != nil {
			return err
		}

		query := strings.TrimSpace(c.QueryParam("q"))
		includeNSFW := nsfwAllowed && c.QueryParam("nsfw") == boolTrue

		data := view.AddSeriesPageView{
			Query:           query,
			NSFWAllowed:     nsfwAllowed,
			IncludeNSFW:     includeNSFW,
			HasSearched:     query != "",
			Libraries:       libOpts,
			QualityProfiles: qpOpts,
			ReleaseProfiles: rpOpts,
			Defaults:        readAddSeriesDefaults(c.Request(), libOpts, qpOpts, rpOpts),
		}

		if query != "" {
			hits, sErr := libSvc.SearchExternal(ctx, query, includeNSFW)
			if sErr != nil {
				data.SearchError = "Metadata lookup failed: " + sErr.Error()
			} else {
				data.Results = mapSearchHitsToView(hits, coverProxy, hitCache)
			}
		}

		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, pages.AddSeriesResultsFragment(data))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Add New", "add", "")
		return Render(c, http.StatusOK, pages.AddSeriesPage(meta, data))
	}
}

func handleAddSeriesModalGet(libSvc LibraryService, hitCache *addSearchHitCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if hitCache == nil {
			return domain.ErrNotFound
		}
		hit, ok := hitCache.get(c.QueryParam("hit"))
		if !ok {
			return Render(c, http.StatusOK, pages.AddSeriesModalExpired())
		}
		libOpts, qpOpts, rpOpts, err := loadAddSeriesOptions(c.Request().Context(), libSvc)
		if err != nil {
			return err
		}
		globalHideDecimals := false
		if mm, mmErr := libSvc.GetMediaManagementSettings(c.Request().Context()); mmErr == nil {
			globalHideDecimals = mm.HideDecimalChapters
		}
		return Render(c, http.StatusOK, pages.AddSeriesModalBody(view.AddSeriesModalView{
			Hit:                       hit,
			Libraries:                 libOpts,
			QualityProfiles:           qpOpts,
			ReleaseProfiles:           rpOpts,
			Defaults:                  readAddSeriesDefaults(c.Request(), libOpts, qpOpts, rpOpts),
			GlobalHideDecimalChapters: globalHideDecimals,
		}))
	}
}

func loadAddSeriesOptions(ctx context.Context, libSvc LibraryService) (libs, qps, rps []view.SelectOption, err error) {
	libList, err := libSvc.ListLibraries(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	qpList, err := libSvc.ListQualityProfiles(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	rpList, err := libSvc.ListReleaseProfiles(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	return toLibraryPathOptions(libList), toQPOptions(qpList), toRPOptions(rpList), nil
}

func toLibraryPathOptions(libs []library.Summary) []view.SelectOption {
	out := make([]view.SelectOption, 0, len(libs))
	for _, l := range libs {
		label := l.Entity.Name
		if p := strings.TrimSpace(l.Entity.RootPath); p != "" {
			label = fmt.Sprintf("[%s] %s", l.Entity.Name, p)
		}
		out = append(out, view.SelectOption{ID: l.Entity.ID.String(), Label: label})
	}
	return out
}

func handleAddSeriesPost(libSvc LibraryService, tasks TaskQueueService, hitCache *addSearchHitCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		in, errMsg := parseAddSeriesForm(c)
		if errMsg != "" {
			return respondAddSeriesError(c, errMsg)
		}

		ctx := c.Request().Context()
		created, err := libSvc.AddSeries(ctx, in)
		if err != nil {
			if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrForbidden) {
				return respondAddSeriesError(c, err.Error())
			}
			return err
		}

		startSearch := c.FormValue("start_search") == boolTrue
		rpIDStr := ""
		if in.ReleaseProfileID != nil {
			rpIDStr = in.ReleaseProfileID.String()
		}
		writeAddSeriesDefaultsCookie(c.Response().Writer, c.Request(), view.AddSeriesDefaultsView{
			LibraryID:           in.LibraryID.String(),
			QualityProfileID:    in.QualityProfileID.String(),
			ReleaseProfileID:    rpIDStr,
			MonitoringMode:      string(in.MonitoringMode),
			HideDecimalChapters: formatHideDecimalChoice(in.HideDecimalChapters),
			StartSearch:         startSearch,
		})

		toastMsg := fmt.Sprintf("Added %s to library.", created.TitleCanonical)
		if startSearch && tasks != nil {
			_, _, _ = tasks.Enqueue(ctx, jobs.EnqueueInput{
				Name:     command.NameSeriesSearch,
				DedupKey: "search:series:" + created.ID.String(),
				Body:     map[string]any{jsonKeySeriesID: created.ID.String()},
			})
			toastMsg = fmt.Sprintf("Added %s and queued search for missing chapters.", created.TitleCanonical)
		}

		if IsHTMXPartial(c.Request()) {
			c.Response().Header().Set("HX-Reswap", "none")
			wanted, _ := libSvc.CountMissingMonitored(ctx)
			var updatedHit *view.SearchResultView
			if hitCache != nil {
				if h, ok := hitCache.markExisting(c.FormValue("hit_token"), created.ID.String()); ok {
					updatedHit = &h
				}
			}
			return Render(c, http.StatusOK, pages.AddSeriesAddedOOBResponse(updatedHit, wanted, toastMsg))
		}

		return redirectWithNotice(c, "/series/"+created.ID.String(), toastMsg)
	}
}

func respondAddSeriesError(c echo.Context, msg string) error {
	if IsHTMXPartial(c.Request()) {
		c.Response().Header().Set("HX-Reswap", "none")
		return Render(c, http.StatusOK, components.ToastErrorOOB(msg))
	}
	return redirectWithError(c, "/add", msg)
}

func parseAddSeriesForm(c echo.Context) (library.AddSeriesInput, string) {
	libID, err := uuid.Parse(strings.TrimSpace(c.FormValue("library_id")))
	if err != nil {
		return library.AddSeriesInput{}, "Please select a valid Library."
	}

	qpID, err := uuid.Parse(strings.TrimSpace(c.FormValue("quality_profile_id")))
	if err != nil {
		return library.AddSeriesInput{}, "Please select a valid Quality Profile."
	}

	return library.AddSeriesInput{
		AniListID:           parseOptionalInt(c.FormValue("anilist_id")),
		MangaDexID:          strings.TrimSpace(c.FormValue("mangadex_id")),
		MangaUpdatesID:      parseOptionalInt64(c.FormValue("mangaupdates_id")),
		TitleHint:           strings.TrimSpace(c.FormValue("title_hint")),
		DisplayTitle:        strings.TrimSpace(c.FormValue("display_title")),
		LibraryID:           libID,
		QualityProfileID:    qpID,
		ReleaseProfileID:    parseOptionalUUID(c.FormValue("release_profile_id")),
		MonitoringMode:      domain.ParseMonitoringMode(c.FormValue("monitoring_mode")),
		HideDecimalChapters: parseHideDecimalChoice(c.FormValue("hide_decimal_chapters")),
	}, ""
}

func parseHideDecimalChoice(raw string) *bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case decimalChoiceHide:
		v := true
		return &v
	case decimalChoiceShow:
		v := false
		return &v
	default:
		return nil
	}
}

func formatHideDecimalChoice(v *bool) string {
	if v == nil {
		return ""
	}
	if *v {
		return decimalChoiceHide
	}
	return decimalChoiceShow
}

func handleSeriesDetail(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		detail, err := libSvc.GetSeriesDetail(c.Request().Context(), id)
		if err != nil {
			return err
		}

		activeTab := normalizeSeriesTab(c.QueryParam("tab"))
		tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, c.Request().URL.RequestURI())
		volTablePrefs := ReadTablePrefs(c.Request(), tableKeyVolumes, volumesTableDialogID, c.Request().URL.RequestURI())
		viewData := mapSeriesDetailToView(detail, activeTab, tablePrefs)
		viewData.VolumeTablePrefs = volTablePrefs
		applySeriesDetailSort(c, &viewData)
		if IsHTMXPartial(c.Request()) {
			if strings.TrimSpace(c.QueryParam("expand")) != "" {
				return Render(c, http.StatusOK, pages.SeriesExpandToggleResponse(viewData))
			}
			return Render(c, http.StatusOK, pages.SeriesTabPanel(viewData, true))
		}

		populateSeriesEditOptions(c.Request().Context(), libSvc, &viewData)
		meta := buildPageMeta(c, authSvc, libSvc, viewData.TitleCanonical, "series", "")
		return Render(c, http.StatusOK, pages.SeriesDetailPage(meta, viewData))
	}
}

const (
	seriesTabFiles   = "files"
	seriesExpandAll  = "all"
	seriesExpandNone = "none"
)

func normalizeSeriesTab(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "details") {
		return "details"
	}
	return "chapters"
}

func handleSeriesEdit(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		libID, err := uuid.Parse(strings.TrimSpace(c.FormValue("library_id")))
		if err != nil {
			return redirectWithError(c, "/series/"+id.String(), "Invalid root folder selected.")
		}
		qpID, err := uuid.Parse(strings.TrimSpace(c.FormValue("quality_profile_id")))
		if err != nil {
			return redirectWithError(c, "/series/"+id.String(), "Invalid quality profile selected.")
		}

		in := library.UpdateSeriesInput{
			LibraryID:           libID,
			QualityProfileID:    qpID,
			ReleaseProfileID:    parseOptionalUUID(c.FormValue("release_profile_id")),
			Monitored:           c.FormValue("monitored") == boolTrue,
			HideDecimalChapters: parseHideDecimalChoice(c.FormValue("hide_decimal_chapters")),
		}
		if err := libSvc.UpdateSeries(c.Request().Context(), id, in); err != nil {
			return redirectWithError(c, "/series/"+id.String(), "Failed to update series: "+err.Error())
		}

		return redirectWithNotice(c, "/series/"+id.String(), "Series settings updated.")
	}
}

func populateSeriesEditOptions(ctx context.Context, libSvc LibraryService, vd *view.SeriesDetailView) {
	if libSvc == nil {
		return
	}
	if libs, err := libSvc.ListLibraries(ctx); err == nil {
		vd.LibraryOptions = toLibraryOptions(libs)
	}
	if qps, err := libSvc.ListQualityProfiles(ctx); err == nil {
		vd.QualityProfileOptions = toQPOptions(qps)
	}
	if rps, err := libSvc.ListReleaseProfiles(ctx); err == nil {
		vd.ReleaseProfileOptions = toRPOptions(rps)
	}
}

func handleSeriesSetDisplayTitle(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if err := libSvc.SetDisplayTitle(c.Request().Context(), id, c.FormValue("title")); err != nil {
			return err
		}

		return redirectWithNotice(c, "/series/"+id.String(), "Display title updated and locked.")
	}
}

func handleSeriesDelete(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		deleteFiles := c.FormValue("delete_files") == boolTrue
		if err := libSvc.DeleteSeries(c.Request().Context(), id, deleteFiles); err != nil {
			return err
		}

		return redirectWithNotice(c, "/", "Series removed from library.")
	}
}

func handleSeriesRefresh(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		refRes, refErr := libSvc.RefreshSeries(ctx, id)
		scanRes, scanErr := libSvc.RescanSeriesDisk(ctx, id)

		if refErr != nil && scanErr != nil {
			errMsg := "Refresh & Scan failed: " + refErr.Error()
			if IsHTMXPartial(c.Request()) {
				c.Response().Header().Set("HX-Reswap", "none")
				return Render(c, http.StatusBadGateway, components.ToastErrorOOB(errMsg))
			}
			return redirectWithError(c, "/series/"+id.String(), errMsg)
		}

		msg := formatRefreshAndScanMessage(refRes, scanRes, refErr, scanErr)
		if IsHTMXPartial(c.Request()) {
			return renderSeriesHTMXRefresh(c, libSvc, id, msg)
		}

		return redirectWithNotice(c, "/series/"+id.String(), msg)
	}
}

func renderSeriesHTMXRefresh(c echo.Context, libSvc LibraryService, id uuid.UUID, toastMsg string) error {
	ctx := c.Request().Context()
	detail, err := libSvc.GetSeriesDetail(ctx, id)
	if err != nil {
		return err
	}

	activeTab := normalizeSeriesTab(c.FormValue("tab"))
	wanted, _ := libSvc.CountMissingMonitored(ctx)
	tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, "/series/"+id.String()+"?tab="+activeTab)
	volTablePrefs := ReadTablePrefs(c.Request(), tableKeyVolumes, volumesTableDialogID, "/series/"+id.String()+"?tab="+activeTab)
	viewData := mapSeriesDetailToView(detail, activeTab, tablePrefs)
	viewData.VolumeTablePrefs = volTablePrefs
	applySeriesDetailSort(c, &viewData)
	return Render(c, http.StatusOK, pages.SeriesRefreshSwapResponse(viewData, wanted, toastMsg))
}

func formatRefreshAndScanMessage(ref *library.RefreshResult, scan *library.ScanResult, refErr, scanErr error) string {
	var parts []string
	if ref != nil && refErr == nil {
		if ref.ChaptersAdded > 0 || ref.VolumesAdded > 0 {
			parts = append(parts, fmt.Sprintf("+%d ch / +%d vol", ref.ChaptersAdded, ref.VolumesAdded))
		}
	}
	if scan != nil && scanErr == nil {
		if scan.UnmatchedFiles > 0 {
			parts = append(parts, fmt.Sprintf("%d file(s), %d matched, %d unmatched", scan.FilesFound, scan.ChaptersMatched, scan.UnmatchedFiles))
		} else {
			parts = append(parts, fmt.Sprintf("%d file(s), %d matched", scan.FilesFound, scan.ChaptersMatched))
		}
	}
	if len(parts) == 0 {
		return "Refresh & Scan complete."
	}

	return "Refresh & Scan: " + strings.Join(parts, " · ")
}

func findVolumeGroupView(groups []view.VolumeGroupView, volumeID string) (view.VolumeGroupView, bool) {
	for _, g := range groups {
		if g.VolumeID == volumeID {
			return g, true
		}
	}

	return view.VolumeGroupView{}, false
}

func findChapterRowWithGroup(groups []view.VolumeGroupView, chapterID string) (view.ChapterRowView, view.VolumeGroupView, bool) {
	for _, g := range groups {
		for _, ch := range g.Chapters {
			if ch.ID == chapterID {
				return ch, g, true
			}
		}
	}

	return view.ChapterRowView{}, view.VolumeGroupView{}, false
}

func hasAnyMonitoredTargets(groups []view.VolumeGroupView) bool {
	for _, g := range groups {
		if g.MonitoredCount > 0 || (g.VolumeID != "" && g.Monitored) {
			return true
		}
	}
	return false
}

func mapSearchHitsToView(hits []library.ExternalSearchHit, coverProxy *coverPreviewCache, hitCache *addSearchHitCache) []view.SearchResultView {
	out := make([]view.SearchResultView, 0, len(hits))
	for idx, h := range hits {
		r := h.Result
		alStr := ""
		if r.AniListID != nil {
			alStr = strconv.Itoa(*r.AniListID)
		}
		muStr := ""
		if r.MangaUpdatesID != nil {
			muStr = strconv.FormatInt(*r.MangaUpdatesID, 10)
		}
		yearStr := ""
		if r.StartYear != nil {
			yearStr = strconv.Itoa(*r.StartYear)
		}
		scoreStr := ""
		if r.AniListScore != nil {
			scoreStr = strconv.Itoa(*r.AniListScore)
		}
		existingID := ""
		if h.ExistingSeriesID != nil {
			existingID = h.ExistingSeriesID.String()
		}

		candidates := uniqueNonEmpty(append([]string{r.TitleEnglish, r.TitleRomaji, r.TitleNative}, r.Synonyms...))

		coverURL := r.CoverURL
		if coverProxy != nil {
			coverURL = coverProxy.register(r.CoverURL)
		}
		extURL, extLabel := searchResultExternalLink(alStr, r.MangaDexID, muStr)

		item := view.SearchResultView{
			CardID:          fmt.Sprintf("add-result-card-%d", idx),
			AniListID:       alStr,
			MangaDexID:      r.MangaDexID,
			MangaUpdatesID:  muStr,
			ExternalURL:     extURL,
			ExternalLabel:   extLabel,
			TitleCanonical:  r.TitleCanonical,
			TitleRomaji:     r.TitleRomaji,
			TitleNative:     r.TitleNative,
			MediaType:       string(r.MediaType),
			Status:          string(r.Status),
			StartDate:       r.StartDate,
			StartYear:       yearStr,
			IsAdult:         r.IsAdult,
			CoverURL:        coverURL,
			Description:     r.DescriptionHTML,
			Genres:          r.Genres,
			Authors:         r.Authors,
			Artists:         r.Artists,
			AniListScore:    scoreStr,
			LatestChapter:   r.LatestChapter,
			Sources:         r.Sources,
			ExistingID:      existingID,
			TitleCandidates: candidates,
		}
		if hitCache != nil {
			item.HitToken = hitCache.store(item)
		}
		out = append(out, item)
	}

	return out
}

func searchResultExternalLink(alID, mdID, muID string) (href, label string) {
	switch {
	case alID != "":
		return "https://anilist.co/manga/" + alID, "AniList"
	case mdID != "":
		return "https://mangadex.org/title/" + mdID, "MangaDex"
	case muID != "":
		if id, err := strconv.ParseInt(strings.TrimSpace(muID), 10, 64); err == nil && id > 0 {
			return mangaUpdatesSeriesURL(id), "MangaUpdates"
		}
		return "", ""
	default:
		return "", ""
	}
}

func mangaUpdatesSeriesURL(id int64) string {
	if id <= 0 {
		return ""
	}
	return "https://www.mangaupdates.com/series/" + strconv.FormatInt(id, 36)
}

func mapSeriesDetailToView(d *library.SeriesDetail, activeTab string, tablePrefs view.TablePrefsView) view.SeriesDetailView {
	s := d.Series
	libName, diskPath := resolveLibraryPathInfo(d.Library, s.FolderName)
	alURL, mdURL, muURL := buildTrackingLinks(s)

	var totalBytes int64
	for _, mf := range d.MediaFiles {
		totalBytes += mf.SizeBytes
	}

	scoreStr := ""
	if s.ExtraMetaJSON.AniListScore != nil {
		scoreStr = strconv.Itoa(*s.ExtraMetaJSON.AniListScore)
	}

	var (
		explicitRPID string
		libDefRPName string
	)
	if s.ReleaseProfileID != nil {
		explicitRPID = s.ReleaseProfileID.String()
	}
	if d.Library != nil && d.Library.Edges.DefaultReleaseProfile != nil {
		libDefRPName = d.Library.Edges.DefaultReleaseProfile.Name
	}

	var (
		mediaFiles []view.MediaFileRowView
		volOpts    []view.SelectOption
		chOpts     []view.SelectOption
		qpOpts     []view.SelectOption
		langOpts   []view.SelectOption
	)
	if activeTab == seriesTabFiles {
		mediaFiles = mapMediaFilesToView(d)
		volOpts = buildVolumeSelectOptions(d.VolumeGroups)
		chOpts = buildChapterSelectOptions(d.VolumeGroups)
		qpOpts = toQualityTierOptions()
		langOpts = toLanguageOptions()
	}

	volumeGroups := mapVolumeGroupsWithActivity(d)

	return view.SeriesDetailView{
		ID:                               s.ID.String(),
		ActiveTab:                        activeTab,
		TitleCanonical:                   s.TitleCanonical,
		TitleRomaji:                      s.TitleRomaji,
		TitleNative:                      s.TitleNative,
		LibraryID:                        s.LibraryID.String(),
		LibraryName:                      libName,
		DiskPath:                         diskPath,
		DiskSizeLabel:                    formatByteSize(totalBytes),
		QualityProfileID:                 s.QualityProfileID.String(),
		QualityProfileName:               profileNameOrEmpty(d.QualityProfile),
		ReleaseProfileID:                 explicitRPID,
		ReleaseProfileName:               releaseProfileNameOrEmpty(d.ReleaseProfile),
		LibraryDefaultReleaseProfileName: libDefRPName,
		MediaType:                        string(s.MediaType),
		ReadingMode:                      string(s.ReadingMode),
		PublicationStatus:                string(s.PublicationStatus),
		StartDate:                        s.StartDate,
		Monitored:                        s.Monitored,
		IsAdult:                          s.IsAdult,
		CoverURL:                         media.PublicURL(s.CoverKey),
		Synopsis:                         metadata.SanitizeSynopsisHTML(s.SynopsisHTML),
		Genres:                           s.GenresJSON,
		Authors:                          s.ExtraMetaJSON.Authors,
		Artists:                          s.ExtraMetaJSON.Artists,
		Themes:                           s.ExtraMetaJSON.Themes,
		FormatTags:                       s.ExtraMetaJSON.FormatTags,
		ExternalLinks:                    s.ExtraMetaJSON.ExternalLinks,
		AniListURL:                       alURL,
		MangaDexURL:                      mdURL,
		MangaUpdatesURL:                  muURL,
		AniListScore:                     scoreStr,
		Aliases:                          mapAliasesToView(d.Aliases),
		VolumeGroups:                     volumeGroups,
		HasMonitoredTargets:              hasAnyMonitoredTargets(volumeGroups),
		ChapterTablePrefs:                tablePrefs,
		MediaFiles:                       mediaFiles,
		TotalMediaFiles:                  len(d.MediaFiles),
		UnmatchedFiles:                   d.UnmatchedFiles,
		VolumeOptions:                    volOpts,
		ChapterOptions:                   chOpts,
		QualityTierOptions:               qpOpts,
		LanguageOptions:                  langOpts,
		OwnedVolumes:                     d.OwnedVolumes,
		TotalVolumes:                     d.TotalVolumes,
		OwnedChapters:                    d.OwnedChapters,
		TotalChapters:                    d.TotalChapters,
		MissingMonitored:                 d.MissingMonitored,
		HideDecimalChapters:              formatHideDecimalChoice(s.HideDecimalChapters),
		GlobalHideDecimalChapters:        d.GlobalHideDecimalChapters,
		HasActiveDownloads:               len(d.ActiveDownloads) > 0 || len(d.ActiveSearches) > 0,
	}
}

func toQualityTierOptions() []view.SelectOption {
	tiers := domain.DefaultQualityTierOrder()
	out := make([]view.SelectOption, 0, len(tiers))
	for _, item := range tiers {
		out = append(out, view.SelectOption{ID: string(item.Tier), Label: item.Tier.Label()})
	}

	return out
}

func toLanguageOptions() []view.SelectOption {
	langs := domain.SupportedLanguages()
	out := make([]view.SelectOption, 0, len(langs))
	for _, l := range langs {
		out = append(out, view.SelectOption{ID: l.Code, Label: l.Label})
	}

	return out
}

func mapMediaFilesToView(d *library.SeriesDetail) []view.MediaFileRowView {
	volByNum := make(map[float64]*ent.Volume)
	chByMediaFile := make(map[uuid.UUID][]*ent.Chapter)

	for _, g := range d.VolumeGroups {
		if g.Volume != nil {
			volByNum[g.Volume.VolumeNumber] = g.Volume
		}
		for _, ch := range g.Chapters {
			if ch.MediaFileID != nil {
				chByMediaFile[*ch.MediaFileID] = append(chByMediaFile[*ch.MediaFileID], ch)
			}
		}
	}

	out := make([]view.MediaFileRowView, 0, len(d.MediaFiles))
	for _, mf := range d.MediaFiles {
		linked := chByMediaFile[mf.ID]
		target, label := resolveMediaFileTarget(mf, linked, volByNum)
		isMatchedVol := mf.IsVolumePack && target != "" && mf.MatchSource != mediafile.MatchSourceUnmatched
		matched := len(linked) > 0 || isMatchedVol
		conf := mf.MatchConfidence
		src := string(mf.MatchSource)
		if !matched {
			conf = 0
			src = "unmatched"
		}

		out = append(out, view.MediaFileRowView{
			ID:             mf.ID.String(),
			Filename:       path.Base(mf.RelativePath),
			RelativePath:   mf.RelativePath,
			IsVolumePack:   mf.IsVolumePack,
			SizeBytes:      mf.SizeBytes,
			SizeLabel:      formatByteSize(mf.SizeBytes),
			PageCount:      mf.PageCount,
			Format:         string(mf.FileFormat),
			QualityTier:    string(mf.QualityTier),
			QualityLabel:   domain.QualityTier(mf.QualityTier).Label(),
			ScanlatorGroup: mf.ScanlatorGroup,
			LanguageCode:   mf.LanguageCode,
			LanguageLabel:  domain.LanguageLabel(mf.LanguageCode),
			CurrentTarget:  target,
			CurrentLabel:   label,
			Matched:        matched,
			Confidence:     conf,
			MatchSource:    src,
			ConfidenceHint: formatConfidenceHint(conf, src),
		})
	}

	return out
}

func formatConfidenceHint(confidence int, source string) string {
	switch source {
	case "manual":
		return fmt.Sprintf("%d%% — Manually confirmed", confidence)
	case "comicinfo":
		return fmt.Sprintf("%d%% — Matched via ComicInfo.xml", confidence)
	case "filename":
		return fmt.Sprintf("%d%% — Matched via filename parser", confidence)
	default:
		return "0% — Unmatched on disk"
	}
}

func resolveMediaFileTarget(mf *ent.MediaFile, linked []*ent.Chapter, volByNum map[float64]*ent.Volume) (target, label string) {
	if mf.IsVolumePack && mf.VolumeNumber != nil {
		if vol, ok := volByNum[*mf.VolumeNumber]; ok {
			return formatFileMappingTarget(mappingTargetVolume, vol.ID), "Volume " + vol.VolumeDisplay
		}
	}
	if len(linked) == 1 {
		return formatFileMappingTarget(mappingTargetChapter, linked[0].ID), "Ch. " + linked[0].NumberDisplay
	}
	if len(linked) > 1 {
		if linked[0].VolumeID != nil {
			return formatFileMappingTarget(mappingTargetVolume, *linked[0].VolumeID), fmt.Sprintf("%d chapters", len(linked))
		}
		return formatFileMappingTarget(mappingTargetChapter, linked[0].ID), fmt.Sprintf("%d chapters", len(linked))
	}

	return "", "Unmatched"
}

func buildVolumeSelectOptions(groups []library.VolumeGroup) []view.SelectOption {
	var out []view.SelectOption
	for _, g := range groups {
		if g.Volume == nil {
			continue
		}
		out = append(out, view.SelectOption{
			ID:    formatFileMappingTarget(mappingTargetVolume, g.Volume.ID),
			Label: fmt.Sprintf("Volume %s (%d chapters)", g.Volume.VolumeDisplay, len(g.Chapters)),
		})
	}
	slices.Reverse(out)

	return out
}

func buildChapterSelectOptions(groups []library.VolumeGroup) []view.SelectOption {
	var all []*ent.Chapter
	for _, g := range groups {
		all = append(all, g.Chapters...)
	}
	slices.SortFunc(all, func(a, b *ent.Chapter) int {
		if a.NumberNumeric < b.NumberNumeric {
			return -1
		}
		if a.NumberNumeric > b.NumberNumeric {
			return 1
		}
		return strings.Compare(string(a.ChapterKind), string(b.ChapterKind))
	})

	out := make([]view.SelectOption, 0, len(all))
	for _, ch := range all {
		lbl := "Ch. " + ch.NumberDisplay
		if ch.Title != "" {
			lbl += " — " + ch.Title
		}
		out = append(out, view.SelectOption{
			ID:    formatFileMappingTarget(mappingTargetChapter, ch.ID),
			Label: lbl,
		})
	}

	return out
}

func formatByteSize(bytes int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case bytes >= gb:
		return fmt.Sprintf("%.1f GiB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MiB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KiB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func resolveLibraryPathInfo(lib *ent.Library, folder string) (libName, diskPath string) {
	if lib == nil {
		return "", folder
	}

	return lib.Name, filepath.Join(lib.RootPath, folder)
}

func profileNameOrEmpty(qp *ent.QualityProfile) string {
	if qp == nil {
		return ""
	}

	return qp.Name
}

func releaseProfileNameOrEmpty(rp *ent.ReleaseProfile) string {
	if rp == nil {
		return ""
	}

	return rp.Name
}

func buildTrackingLinks(s *ent.Series) (alURL, mdURL, muURL string) {
	if s.AnilistID != nil {
		alURL = fmt.Sprintf("https://anilist.co/manga/%d", *s.AnilistID)
	}
	if s.MangadexID != nil && *s.MangadexID != "" {
		mdURL = "https://mangadex.org/title/" + *s.MangadexID
	}
	if s.MangaupdatesID != nil {
		muURL = mangaUpdatesSeriesURL(*s.MangaupdatesID)
	}

	return alURL, mdURL, muURL
}

func mapAliasesToView(rows []*ent.SeriesAlias) []view.AliasView {
	out := make([]view.AliasView, 0, len(rows))
	for _, a := range rows {
		out = append(out, view.AliasView{
			Alias:  a.Alias,
			Source: string(a.Source),
		})
	}

	return out
}

func mapVolumeGroupsWithActivity(d *library.SeriesDetail) []view.VolumeGroupView {
	dlByCh, dlByVol := indexActiveDownloads(d.ActiveDownloads)
	failByCh, failByVol := indexActiveDownloads(d.FailedDownloads)
	searchCh, searchVol, searchAll := indexActiveSearches(d.ActiveSearches)
	qpSpec := library.QualityProfileToSpec(d.QualityProfile)
	rpSpec := library.ReleaseProfileToSpec(d.ReleaseProfile)

	// Count linked chapters per MediaFile so volume-pack scores include exact BatchCoverage (1:1 with Interactive Search).
	mfChapterCount := countChaptersPerMediaFile(d.VolumeGroups)
	unassignedHeading := "Chapters"
	for _, g := range d.VolumeGroups {
		if g.Volume != nil && len(g.Chapters) > 0 {
			unassignedHeading = "Unassigned Chapters"
			break
		}
	}

	out := make([]view.VolumeGroupView, 0, len(d.VolumeGroups))
	for i, g := range d.VolumeGroups {
		vg := view.VolumeGroupView{
			Heading:         unassignedHeading,
			SeriesMonitored: d.Series.Monitored,
			DefaultOpen:     i == 0,
		}
		var (
			volDL        *ent.TrackedDownload
			volFail      *ent.TrackedDownload
			volSearching bool
		)
		if g.Volume != nil {
			vg.VolumeID = g.Volume.ID.String()
			vg.VolumeDisplay = g.Volume.VolumeDisplay
			vg.Heading = "Volume " + g.Volume.VolumeDisplay
			vg.Monitored = g.Volume.Monitored
			volDL = dlByVol[g.Volume.ID]
			volFail = failByVol[g.Volume.ID]
			volSearching = searchVol[g.Volume.ID]
		}

		for _, ch := range g.Chapters {
			row := mapChapterRowToView(ch, qpSpec, rpSpec, mediaFileBatchCoverage(ch, mfChapterCount))
			row.SeriesMonitored = d.Series.Monitored
			applyChapterActivity(&row, dlByCh[ch.ID], volDL, failByCh[ch.ID], volFail, searchCh[ch.ID] || volSearching || (searchAll && ch.Monitored && !row.Owned))
			if !domain.IsDecimalChapterNumber(ch.NumberNumeric) {
				vg.TotalCount++
				if row.Owned {
					vg.OwnedCount++
				}
			}
			vg.Chapters = append(vg.Chapters, row)
		}
		vg.SizeBytes, vg.SizeLabel, vg.MonitoredCount = sumVolumeGroupStats(g)
		vg.VolumeFiles = mapVolumePackFilesToView(g.VolumeFiles)
		applyVolumeGroupActivity(&vg, volDL, volFail, volSearching, searchAll)
		out = append(out, vg)
	}

	return out
}

func applyVolumeGroupActivity(vg *view.VolumeGroupView, volDL, volFail *ent.TrackedDownload, volSearching, searchAll bool) {
	if vg.VolumeID == "" {
		return
	}
	searching := volSearching || (searchAll && vg.Monitored && len(vg.VolumeFiles) == 0)
	tmp := view.ChapterRowView{Owned: len(vg.VolumeFiles) > 0}
	applyChapterActivity(&tmp, nil, volDL, nil, volFail, searching)
	vg.DownloadState = tmp.DownloadState
	vg.DownloadProgress = tmp.DownloadPct
	vg.DownloadLabel = tmp.DownloadLabel
	vg.DownloadError = tmp.DownloadError
}

func sumVolumeGroupStats(g library.VolumeGroup) (sizeBytes int64, sizeLabel string, monitored int) {
	seen := make(map[uuid.UUID]struct{})
	for _, ch := range g.Chapters {
		if ch.Monitored {
			monitored++
		}
		if ch.Edges.MediaFile != nil {
			if _, dup := seen[ch.Edges.MediaFile.ID]; !dup {
				seen[ch.Edges.MediaFile.ID] = struct{}{}
				sizeBytes += ch.Edges.MediaFile.SizeBytes
			}
		}
	}
	for _, vf := range g.VolumeFiles {
		if _, dup := seen[vf.ID]; !dup {
			seen[vf.ID] = struct{}{}
			sizeBytes += vf.SizeBytes
		}
	}
	if sizeBytes > 0 {
		sizeLabel = formatByteSize(sizeBytes)
	}
	return sizeBytes, sizeLabel, monitored
}

func mapVolumePackFilesToView(files []*ent.MediaFile) []view.VolumePackFileView {
	if len(files) == 0 {
		return nil
	}
	out := make([]view.VolumePackFileView, 0, len(files))
	for _, mf := range files {
		qt := domain.QualityTier(mf.QualityTier)
		out = append(out, view.VolumePackFileView{
			Filename:       path.Base(mf.RelativePath),
			Format:         strings.ToUpper(string(mf.FileFormat)),
			QualityLabel:   qt.Label(),
			IsOfficial:     qt.IsOfficial(),
			LanguageLabel:  domain.LanguageLabel(mf.LanguageCode),
			ScanlatorGroup: mf.ScanlatorGroup,
			PageCount:      mf.PageCount,
			SizeBytes:      mf.SizeBytes,
			SizeLabel:      formatByteSize(mf.SizeBytes),
		})
	}
	return out
}

func applyChapterActivity(row *view.ChapterRowView, chDL, volDL, chFail, volFail *ent.TrackedDownload, searching bool) {
	switch {
	case chDL != nil:
		applyDownloadToChapterRow(row, chDL)
	case volDL != nil:
		applyDownloadToChapterRow(row, volDL)
	case searching:
		row.DownloadState = "searching"
		row.DownloadLabel = "Searching…"
	case !row.Owned && chFail != nil:
		applyDownloadToChapterRow(row, chFail)
	case !row.Owned && volFail != nil:
		applyDownloadToChapterRow(row, volFail)
	}
}

func countChaptersPerMediaFile(groups []library.VolumeGroup) map[uuid.UUID]int {
	counts := make(map[uuid.UUID]int)
	for _, g := range groups {
		for _, ch := range g.Chapters {
			if ch.MediaFileID != nil {
				counts[*ch.MediaFileID]++
			}
		}
	}
	return counts
}

func mediaFileBatchCoverage(ch *ent.Chapter, counts map[uuid.UUID]int) int {
	if ch.MediaFileID != nil && counts[*ch.MediaFileID] > 1 {
		return counts[*ch.MediaFileID]
	}
	return 1
}

func indexActiveSearches(cmds []*ent.Command) (byCh, byVol map[uuid.UUID]bool, allSeries bool) {
	byCh = make(map[uuid.UUID]bool)
	byVol = make(map[uuid.UUID]bool)
	for _, cmd := range cmds {
		if rawCh, ok := cmd.BodyJSON["chapter_id"].(string); ok {
			if id, err := uuid.Parse(rawCh); err == nil {
				byCh[id] = true
				continue
			}
		}
		if rawVol, ok := cmd.BodyJSON["volume_id"].(string); ok {
			if id, err := uuid.Parse(rawVol); err == nil {
				byVol[id] = true
				continue
			}
		}
		allSeries = true
	}

	return byCh, byVol, allSeries
}

func indexActiveDownloads(downloads []*ent.TrackedDownload) (byCh, byVol map[uuid.UUID]*ent.TrackedDownload) {
	byCh = make(map[uuid.UUID]*ent.TrackedDownload)
	byVol = make(map[uuid.UUID]*ent.TrackedDownload)
	for _, td := range downloads {
		if td.ChapterID != nil {
			if _, exists := byCh[*td.ChapterID]; !exists {
				byCh[*td.ChapterID] = td
			}
		} else if td.VolumeID != nil {
			if _, exists := byVol[*td.VolumeID]; !exists {
				byVol[*td.VolumeID] = td
			}
		}
	}

	return byCh, byVol
}

func applyDownloadToChapterRow(row *view.ChapterRowView, td *ent.TrackedDownload) {
	pct := max(0, min(100, int(math.Round(td.ProgressPct))))
	row.DownloadState = string(td.State)
	row.DownloadPct = pct

	switch td.State {
	case trackeddownload.StateQueued:
		row.DownloadLabel = "Queued"
	case trackeddownload.StateDownloading:
		switch {
		case isVerifyingStatus(td.StatusMessage):
			row.DownloadState = queueStateVerifying
			row.DownloadLabel = "Verifying…"
		case td.PagesTotal > 0:
			row.DownloadLabel = fmt.Sprintf("Downloading %d/%d", td.PagesDone, td.PagesTotal)
		case pct > 0:
			row.DownloadLabel = fmt.Sprintf("Downloading %d%%", pct)
		default:
			row.DownloadLabel = "Downloading…"
		}
	case trackeddownload.StateCompleted, trackeddownload.StateImporting:
		if isVerifyingStatus(td.StatusMessage) {
			row.DownloadState = queueStateVerifying
			row.DownloadLabel = "Verifying…"
		} else {
			row.DownloadLabel = "Importing…"
		}
	case trackeddownload.StateImportPending:
		row.DownloadLabel = "Import Pending"
	case trackeddownload.StateFailed:
		row.DownloadError = td.StatusMessage
		if isIntegrityFailure(td.StatusMessage) {
			row.DownloadLabel = "Check Failed"
		} else {
			row.DownloadLabel = "Failed"
		}
	case trackeddownload.StateImported, trackeddownload.StateCanceled:
		row.DownloadLabel = string(td.State)
	}
}

func isVerifyingStatus(msg string) bool {
	return strings.Contains(strings.ToLower(msg), "verifying")
}

func isIntegrityFailure(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "invalid image") ||
		strings.Contains(lower, "integrity") ||
		strings.Contains(lower, "sanity check") ||
		strings.Contains(lower, "verify assembled cbz") ||
		strings.Contains(lower, "0 image") ||
		strings.Contains(lower, "truncated")
}

func mapChapterRowToView(ch *ent.Chapter, qp domain.QualityProfileSpec, rp *domain.ReleaseProfileSpec, batchCoverage int) view.ChapterRowView {
	owned := ch.MediaFileID != nil
	released := ""
	if ch.ReleasedAt != nil {
		released = ch.ReleasedAt.Format("2006-01-02")
	}

	statusLabel := "Missing"
	viaVolume := ""
	isOfficial := false
	var (
		pageCount       int
		sizeBytes       int64
		sizeLabel       string
		language        string
		group           string
		hasScore        bool
		score           int
		scoreBreakdown  []view.ScoreFactorView
		scoreRejections []string
		fileLabel       string
	)
	if owned {
		statusLabel = "Owned"
		if ch.Edges.MediaFile != nil {
			mf := ch.Edges.MediaFile
			qt := domain.QualityTier(mf.QualityTier)
			isOfficial = qt.IsOfficial()
			statusLabel = strings.ToUpper(string(mf.FileFormat)) + " · " + qt.Label()
			pageCount = mf.PageCount
			sizeBytes = mf.SizeBytes
			sizeLabel = formatByteSize(mf.SizeBytes)
			language = strings.ToUpper(strings.TrimSpace(mf.LanguageCode))
			group = strings.TrimSpace(mf.ScanlatorGroup)
			fileLabel = path.Base(mf.RelativePath)
			res := scoreOwnedChapterFile(mf, qp, rp, batchCoverage)
			score = res.Score
			scoreBreakdown = mapScoreBreakdown(res.Breakdown)
			scoreRejections = res.Rejections
			hasScore = true
			if mf.IsVolumePack && mf.VolumeNumber != nil {
				viaVolume = "Via Vol. " + domain.FormatChapterNumber(*mf.VolumeNumber)
			}
		}
	}

	return view.ChapterRowView{
		ID:              ch.ID.String(),
		Kind:            string(ch.ChapterKind),
		NumberNumeric:   ch.NumberNumeric,
		NumberDisplay:   ch.NumberDisplay,
		Title:           ch.Title,
		Monitored:       ch.Monitored,
		Owned:           owned,
		IsOfficial:      isOfficial,
		StatusLabel:     statusLabel,
		ViaVolumeLabel:  viaVolume,
		Source:          string(ch.MetadataSource),
		ReleasedAt:      released,
		PageCount:       pageCount,
		SizeBytes:       sizeBytes,
		SizeLabel:       sizeLabel,
		Language:        language,
		Group:           group,
		HasScore:        hasScore,
		Score:           score,
		ScoreBreakdown:  scoreBreakdown,
		ScoreRejections: scoreRejections,
		FileLabel:       fileLabel,
	}
}

func scoreOwnedChapterFile(mf *ent.MediaFile, qp domain.QualityProfileSpec, rp *domain.ReleaseProfileSpec, batchCoverage int) domain.ScoreResult {
	return domain.EvaluateCandidate(domain.ReleaseCandidate{
		Title:          path.Base(mf.RelativePath),
		QualityTier:    domain.QualityTier(mf.QualityTier),
		LanguageCode:   strings.TrimSpace(mf.LanguageCode),
		ScanlatorGroup: strings.TrimSpace(mf.ScanlatorGroup),
		SizeBytes:      mf.SizeBytes,
		BatchCoverage:  batchCoverage,
	}, qp, rp)
}

func mapScoreBreakdown(parts []domain.ScoreComponent) []view.ScoreFactorView {
	if len(parts) == 0 {
		return nil
	}
	out := make([]view.ScoreFactorView, 0, len(parts))
	for _, p := range parts {
		out = append(out, view.ScoreFactorView{
			Label:  p.Label,
			Points: p.Points,
		})
	}
	return out
}

func applySeriesDetailSort(c echo.Context, vd *view.SeriesDetailView) {
	chCol, chDir := colKeyChapter, sortDirAsc
	filesCol, filesDir := "path", sortDirAsc

	if vd.ActiveTab == seriesTabFiles {
		filesCol, filesDir = parseTableSort(c, "path", sortDirAsc, "path", "target", colKeyGroup, colKeyQuality, colKeyLanguage, "size", "confidence")
		sortMediaFileRows(vd.MediaFiles, filesCol, filesDir)
		pageParam := strings.TrimSpace(c.QueryParam("files_page"))
		if pageParam == "" {
			pageParam = strings.TrimSpace(c.QueryParam("page"))
		}
		sliceMediaFilesPage(vd, parsePositivePage(pageParam))
	} else {
		chCol, chDir = parseChapterTableSort(c)
		sortVolumeGroupChapters(vd.VolumeGroups, chCol, chDir)
		expandMode := strings.ToLower(strings.TrimSpace(c.QueryParam("expand")))
		forceEager := expandMode == seriesExpandAll || c.QueryParam("ch_page") != "" || c.QueryParam("ch_q") != "" || c.QueryParam("sort") != ""
		prepareVolumeGroupsForInitialRender(vd.VolumeGroups, parsePositivePage(c.QueryParam("ch_page")), c.QueryParam("ch_q"), forceEager)
		applySeriesExpandState(vd, expandMode)
	}

	vd.ChapterSort = chCol
	vd.ChapterSortDir = chDir
	vd.ChapterTablePrefs.SortCol = chCol
	vd.ChapterTablePrefs.SortDir = chDir
	vd.FilesSort = filesCol
	vd.FilesSortDir = filesDir
}

func applySeriesExpandState(vd *view.SeriesDetailView, expandMode string) {
	switch expandMode {
	case seriesExpandAll:
		for i := range vd.VolumeGroups {
			vd.VolumeGroups[i].DefaultOpen = true
		}
		vd.VolumesCardOpen = true
	case seriesExpandNone:
		for i := range vd.VolumeGroups {
			vd.VolumeGroups[i].DefaultOpen = false
		}
		vd.VolumesCardOpen = false
	default:
		vd.VolumesCardOpen = true
	}

	vd.AllSectionsExpanded = computeAllSectionsExpanded(vd.VolumeGroups, vd.VolumesCardOpen)
}

func computeAllSectionsExpanded(groups []view.VolumeGroupView, volumesCardOpen bool) bool {
	if len(groups) == 0 {
		return false
	}
	hasStandalone := false
	for _, g := range groups {
		if g.VolumeID != "" && g.TotalCount == 0 && len(g.Chapters) == 0 {
			hasStandalone = true
			continue
		}
		if !g.DefaultOpen {
			return false
		}
	}
	if hasStandalone && !volumesCardOpen {
		return false
	}
	return true
}
