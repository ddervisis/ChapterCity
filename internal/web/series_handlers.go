package web

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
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

		viewData := mapSeriesDetailToView(detail)
		meta := buildPageMeta(c, authSvc, libSvc, viewData.TitleCanonical, "series", "")

		return Render(c, http.StatusOK, pages.SeriesDetailPage(meta, viewData))
	}
}

func handleSeriesToggleMonitor(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if _, err := libSvc.ToggleSeriesMonitored(c.Request().Context(), id); err != nil {
			return err
		}

		return c.Redirect(http.StatusSeeOther, "/series/"+id.String())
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

func handleVolumeToggleMonitor(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if _, err := libSvc.ToggleVolumeMonitored(c.Request().Context(), id); err != nil {
			return err
		}

		return c.Redirect(http.StatusSeeOther, seriesReturnPath(c.FormValue("series_id")))
	}
}

func handleChapterToggleMonitor(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if _, err := libSvc.ToggleChapterMonitored(c.Request().Context(), id); err != nil {
			return err
		}

		return c.Redirect(http.StatusSeeOther, seriesReturnPath(c.FormValue("series_id")))
	}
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

func mapSeriesDetailToView(d *library.SeriesDetail) view.SeriesDetailView {
	s := d.Series
	libName, diskPath := resolveLibraryPathInfo(d.Library, s.FolderName)
	alURL, mdURL, muURL := buildTrackingLinks(s)

	scoreStr := ""
	if s.ExtraMetaJSON.AniListScore != nil {
		scoreStr = strconv.Itoa(*s.ExtraMetaJSON.AniListScore)
	}

	return view.SeriesDetailView{
		ID:                 s.ID.String(),
		TitleCanonical:     s.TitleCanonical,
		TitleRomaji:        s.TitleRomaji,
		TitleNative:        s.TitleNative,
		LibraryName:        libName,
		DiskPath:           diskPath,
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
		OwnedChapters:      d.OwnedChapters,
		TotalChapters:      d.TotalChapters,
		MissingMonitored:   d.MissingMonitored,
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
	if owned {
		statusLabel = "Owned"
		if ch.Edges.MediaFile != nil {
			statusLabel = strings.ToUpper(string(ch.Edges.MediaFile.FileFormat)) + " · " + domain.QualityTier(ch.Edges.MediaFile.QualityTier).Label()
		}
	}

	return view.ChapterRowView{
		ID:            ch.ID.String(),
		Kind:          string(ch.ChapterKind),
		NumberDisplay: ch.NumberDisplay,
		Title:         ch.Title,
		Monitored:     ch.Monitored,
		Owned:         owned,
		StatusLabel:   statusLabel,
		Source:        string(ch.MetadataSource),
		ReleasedAt:    released,
	}
}
