package web

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleSeriesIndex(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		filter := library.SeriesListFilter{
			Query:  strings.TrimSpace(c.QueryParam("q")),
			Status: strings.TrimSpace(c.QueryParam("status")),
			Sort:   strings.TrimSpace(c.QueryParam("sort")),
		}
		libParam := strings.TrimSpace(c.QueryParam("library_id"))
		if libParam != "" {
			if parsed, err := uuid.Parse(libParam); err == nil {
				filter.LibraryID = &parsed
			}
		}

		viewMode := strings.TrimSpace(c.QueryParam("view"))
		if viewMode != "table" {
			viewMode = "grid"
		}

		items, err := libSvc.ListSeries(ctx, filter)
		if err != nil {
			return err
		}

		libs, err := libSvc.ListLibraries(ctx)
		if err != nil {
			return err
		}

		cards := make([]view.SeriesCardView, 0, len(items))
		for _, it := range items {
			pct := 0
			if it.TotalChapters > 0 {
				pct = (it.OwnedChapters * 100) / it.TotalChapters
			}
			yearStr := ""
			if it.StartYear != nil {
				yearStr = strconv.Itoa(*it.StartYear)
			}
			cards = append(cards, view.SeriesCardView{
				ID:                it.ID.String(),
				TitleCanonical:    it.TitleCanonical,
				TitleRomaji:       it.TitleRomaji,
				LibraryName:       it.LibraryName,
				MediaType:         it.MediaType,
				PublicationStatus: it.PublicationStatus,
				Monitored:         it.Monitored,
				IsAdult:           it.IsAdult,
				CoverURL:          media.PublicURL(it.CoverKey),
				StartYear:         yearStr,
				OwnedChapters:     it.OwnedChapters,
				TotalChapters:     it.TotalChapters,
				MissingMonitored:  it.MissingMonitored,
				ProgressPct:       pct,
			})
		}

		data := view.SeriesIndexView{
			Query:      filter.Query,
			LibraryID:  libParam,
			Status:     filter.Status,
			Sort:       filter.Sort,
			ViewMode:   viewMode,
			Libraries:  toLibraryOptions(libs),
			Series:     cards,
			TotalCount: len(cards),
		}

		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, pages.SeriesResultsFragment(data))
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Series", "series", "")
		return Render(c, http.StatusOK, pages.SeriesIndexPage(meta, data))
	}
}

func handleAddSeriesGet(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		nsfwAllowed, err := libSvc.GetNSFWEnabled(ctx)
		if err != nil {
			return err
		}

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

		query := strings.TrimSpace(c.QueryParam("q"))
		includeNSFW := nsfwAllowed && c.QueryParam("nsfw") == boolTrue

		data := view.AddSeriesPageView{
			Query:           query,
			NSFWAllowed:     nsfwAllowed,
			IncludeNSFW:     includeNSFW,
			HasSearched:     query != "",
			Libraries:       toLibraryOptions(libs),
			QualityProfiles: toQPOptions(qps),
			ReleaseProfiles: toRPOptions(rps),
		}

		if query != "" {
			hits, sErr := libSvc.SearchExternal(ctx, query, includeNSFW)
			if sErr != nil {
				data.SearchError = "Metadata lookup failed: " + sErr.Error()
			} else {
				data.Results = mapSearchHitsToView(hits)
			}
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Add New", "add", "")
		return Render(c, http.StatusOK, pages.AddSeriesPage(meta, data))
	}
}

func handleAddSeriesPost(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		in, errMsg := parseAddSeriesForm(c)
		if errMsg != "" {
			return redirectWithError(c, "/add", errMsg)
		}

		created, err := libSvc.AddSeries(c.Request().Context(), in)
		if err != nil {
			if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrForbidden) {
				return redirectWithError(c, "/add", err.Error())
			}

			return err
		}

		return redirectWithNotice(c, "/series/"+created.ID.String(), "Series added to library.")
	}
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
		AniListID:        parseOptionalInt(c.FormValue("anilist_id")),
		MangaDexID:       strings.TrimSpace(c.FormValue("mangadex_id")),
		MangaUpdatesID:   parseOptionalInt64(c.FormValue("mangaupdates_id")),
		TitleHint:        strings.TrimSpace(c.FormValue("title_hint")),
		DisplayTitle:     strings.TrimSpace(c.FormValue("display_title")),
		LibraryID:        libID,
		QualityProfileID: qpID,
		ReleaseProfileID: parseOptionalUUID(c.FormValue("release_profile_id")),
		MonitoringMode:   domain.ParseMonitoringMode(c.FormValue("monitoring_mode")),
	}, ""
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
		viewData := mapSeriesDetailToView(detail, activeTab, tablePrefs)
		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, pages.SeriesTabPanel(viewData, true))
		}

		meta := buildPageMeta(c, authSvc, libSvc, viewData.TitleCanonical, "series", "")
		return Render(c, http.StatusOK, pages.SeriesDetailPage(meta, viewData))
	}
}

func normalizeSeriesTab(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "files":
		return "files"
	case "details":
		return "details"
	default:
		return "chapters"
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
	return Render(c, http.StatusOK, pages.SeriesRefreshSwapResponse(mapSeriesDetailToView(detail, activeTab, tablePrefs), wanted, toastMsg))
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

func findVolumeGroupContainingChapter(groups []view.VolumeGroupView, chapterID string) (view.VolumeGroupView, bool) {
	for _, g := range groups {
		for _, ch := range g.Chapters {
			if ch.ID == chapterID {
				return g, true
			}
		}
	}

	return view.VolumeGroupView{}, false
}

func findChapterRowView(groups []view.VolumeGroupView, chapterID string) (view.ChapterRowView, bool) {
	for _, g := range groups {
		for _, ch := range g.Chapters {
			if ch.ID == chapterID {
				return ch, true
			}
		}
	}

	return view.ChapterRowView{}, false
}

func mapSearchHitsToView(hits []library.ExternalSearchHit) []view.SearchResultView {
	out := make([]view.SearchResultView, 0, len(hits))
	for _, h := range hits {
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

		out = append(out, view.SearchResultView{
			AniListID:       alStr,
			MangaDexID:      r.MangaDexID,
			MangaUpdatesID:  muStr,
			TitleCanonical:  r.TitleCanonical,
			TitleRomaji:     r.TitleRomaji,
			TitleNative:     r.TitleNative,
			MediaType:       string(r.MediaType),
			Status:          string(r.Status),
			StartDate:       r.StartDate,
			StartYear:       yearStr,
			IsAdult:         r.IsAdult,
			CoverURL:        r.CoverURL,
			Description:     r.DescriptionHTML,
			Genres:          r.Genres,
			Authors:         r.Authors,
			Artists:         r.Artists,
			AniListScore:    scoreStr,
			LatestChapter:   r.LatestChapter,
			Sources:         r.Sources,
			ExistingID:      existingID,
			TitleCandidates: candidates,
		})
	}

	return out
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

	return view.SeriesDetailView{
		ID:                 s.ID.String(),
		ActiveTab:          activeTab,
		TitleCanonical:     s.TitleCanonical,
		TitleRomaji:        s.TitleRomaji,
		TitleNative:        s.TitleNative,
		LibraryName:        libName,
		DiskPath:           diskPath,
		DiskSizeLabel:      formatByteSize(totalBytes),
		QualityProfileName: profileNameOrEmpty(d.QualityProfile),
		ReleaseProfileName: releaseProfileNameOrEmpty(d.ReleaseProfile),
		MediaType:          string(s.MediaType),
		ReadingMode:        string(s.ReadingMode),
		PublicationStatus:  string(s.PublicationStatus),
		StartDate:          s.StartDate,
		Monitored:          s.Monitored,
		IsAdult:            s.IsAdult,
		CoverURL:           media.PublicURL(s.CoverKey),
		Synopsis:           s.SynopsisHTML,
		Genres:             s.GenresJSON,
		Authors:            s.ExtraMetaJSON.Authors,
		Artists:            s.ExtraMetaJSON.Artists,
		Themes:             s.ExtraMetaJSON.Themes,
		FormatTags:         s.ExtraMetaJSON.FormatTags,
		ExternalLinks:      s.ExtraMetaJSON.ExternalLinks,
		AniListURL:         alURL,
		MangaDexURL:        mdURL,
		MangaUpdatesURL:    muURL,
		AniListScore:       scoreStr,
		Aliases:            mapAliasesToView(d.Aliases),
		VolumeGroups:       mapVolumeGroupsToView(d.VolumeGroups),
		ChapterTablePrefs:  tablePrefs,
		MediaFiles:         mapMediaFilesToView(d),
		UnmatchedFiles:     d.UnmatchedFiles,
		VolumeOptions:      buildVolumeSelectOptions(d.VolumeGroups),
		ChapterOptions:     buildChapterSelectOptions(d.VolumeGroups),
		QualityTierOptions: toQualityTierOptions(),
		LanguageOptions:    toLanguageOptions(),
		OwnedChapters:      d.OwnedChapters,
		TotalChapters:      d.TotalChapters,
		MissingMonitored:   d.MissingMonitored,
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
		isManualVol := mf.MatchSource == mediafile.MatchSourceManual && mf.IsVolumePack && target != ""
		matched := len(linked) > 0 || isManualVol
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
		muURL = fmt.Sprintf("https://www.mangaupdates.com/series.html?id=%d", *s.MangaupdatesID)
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

func mapVolumeGroupsToView(groups []library.VolumeGroup) []view.VolumeGroupView {
	out := make([]view.VolumeGroupView, 0, len(groups))
	for _, g := range groups {
		vg := view.VolumeGroupView{Heading: "Unassigned Chapters"}
		if g.Volume != nil {
			vg.VolumeID = g.Volume.ID.String()
			vg.VolumeDisplay = g.Volume.VolumeDisplay
			vg.Heading = "Volume " + g.Volume.VolumeDisplay
			vg.Monitored = g.Volume.Monitored
		}

		for _, ch := range g.Chapters {
			row := mapChapterRowToView(ch)
			if row.Owned {
				vg.OwnedCount++
			}
			vg.Chapters = append(vg.Chapters, row)
		}
		vg.TotalCount = len(vg.Chapters)
		out = append(out, vg)
	}

	return out
}

func mapChapterRowToView(ch *ent.Chapter) view.ChapterRowView {
	owned := ch.MediaFileID != nil
	released := ""
	if ch.ReleasedAt != nil {
		released = ch.ReleasedAt.Format("2006-01-02")
	}

	statusLabel := "Missing"
	viaVolume := ""
	var (
		pageCount int
		sizeLabel string
		language  string
		group     string
		fileLabel string
	)
	if owned {
		statusLabel = "Owned"
		if ch.Edges.MediaFile != nil {
			mf := ch.Edges.MediaFile
			statusLabel = strings.ToUpper(string(mf.FileFormat)) + " · " + domain.QualityTier(mf.QualityTier).Label()
			pageCount = mf.PageCount
			sizeLabel = formatByteSize(mf.SizeBytes)
			language = strings.ToUpper(strings.TrimSpace(mf.LanguageCode))
			group = strings.TrimSpace(mf.ScanlatorGroup)
			fileLabel = path.Base(mf.RelativePath)
			if mf.IsVolumePack && mf.VolumeNumber != nil {
				viaVolume = "Via Vol. " + domain.FormatChapterNumber(*mf.VolumeNumber)
			}
		}
	}

	return view.ChapterRowView{
		ID:             ch.ID.String(),
		Kind:           string(ch.ChapterKind),
		NumberDisplay:  ch.NumberDisplay,
		Title:          ch.Title,
		Monitored:      ch.Monitored,
		Owned:          owned,
		StatusLabel:    statusLabel,
		ViaVolumeLabel: viaVolume,
		Source:         string(ch.MetadataSource),
		ReleasedAt:     released,
		PageCount:      pageCount,
		SizeLabel:      sizeLabel,
		Language:       language,
		Group:          group,
		FileLabel:      fileLabel,
	}
}
