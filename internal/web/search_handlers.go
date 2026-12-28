package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"golang.org/x/sync/errgroup"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/decision"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent/command"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/jobs"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleSeriesInteractiveSearch(acq AcquisitionService, cache *interactiveSearchCache, runs *interactiveSearchTracker) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}

		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		req := acquisition.SearchRequest{
			SeriesID:  seriesID,
			VolumeID:  parseOptionalUUID(c.QueryParam("volume_id")),
			ChapterID: parseOptionalUUID(c.QueryParam("chapter_id")),
			Scope:     normalizeSearchScope(c.QueryParam("scope")),
		}

		if IsHTMXPartial(c.Request()) && runs != nil {
			run := runs.start(c.Request().Context(), acq, cache, seriesID, req)
			return Render(c, http.StatusOK, pages.InteractiveSearchResults(run.view()))
		}

		resp, err := acq.InteractiveSearch(c.Request().Context(), req)
		if err != nil {
			return err
		}

		v := buildInteractiveSearchView(seriesID, req, resp)
		if cache != nil {
			v.SearchID = cache.put(v)
		}

		return Render(c, http.StatusOK, pages.InteractiveSearchResults(v))
	}
}

func handleSeriesInteractiveSearchPoll(runs *interactiveSearchTracker) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if runs == nil {
			return domain.ErrNotFound
		}
		seriesID := strings.TrimSpace(c.Param("id"))
		searchID := strings.TrimSpace(c.Param("searchID"))
		run, ok := runs.get(seriesID, searchID)
		if !ok {
			return Render(c, http.StatusOK, pages.InteractiveSearchResults(view.InteractiveSearchView{
				SeriesID:  seriesID,
				ChapterID: strings.TrimSpace(c.QueryParam("chapter_id")),
				VolumeID:  strings.TrimSpace(c.QueryParam("volume_id")),
				Expired:   true,
			}))
		}
		return Render(c, http.StatusOK, pages.InteractiveSearchResults(run.view()))
	}
}

func handleSeriesInteractiveSearchFilter(cache *interactiveSearchCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if cache == nil {
			return domain.ErrNotFound
		}
		seriesID := strings.TrimSpace(c.Param("id"))
		searchID := strings.TrimSpace(c.Param("searchID"))
		provider := strings.TrimSpace(c.QueryParam("provider"))
		sortCol, sortDir := parseInteractiveSearchSort(c.QueryParam("sort"), c.QueryParam("dir"))

		v, ok := cache.getFilteredSorted(seriesID, searchID, provider, sortCol, sortDir)
		if !ok {
			return Render(c, http.StatusOK, pages.InteractiveSearchResults(view.InteractiveSearchView{
				SeriesID:  seriesID,
				ChapterID: strings.TrimSpace(c.QueryParam("chapter_id")),
				VolumeID:  strings.TrimSpace(c.QueryParam("volume_id")),
				Expired:   true,
			}))
		}

		return Render(c, http.StatusOK, pages.InteractiveSearchResults(v))
	}
}

const maxCompareCandidates = 3

func handleSeriesInteractiveSearchCompare(acq AcquisitionService, cache *interactiveSearchCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil || cache == nil {
			return domain.ErrNotFound
		}

		seriesID := strings.TrimSpace(c.Param("id"))
		searchID := strings.TrimSpace(c.Param("searchID"))
		guids := collectCompareGUIDs(c)
		if len(guids) == 0 {
			return Render(c, http.StatusOK, pages.CompareCandidatesFragment(view.CompareCandidatesView{
				SeriesID: seriesID,
				Error:    "Select at least one direct release checkbox to compare, or click Inspect on a single row.",
			}))
		}
		if len(guids) > maxCompareCandidates {
			guids = guids[:maxCompareCandidates]
		}

		baseView, picked, ok := cache.getCandidatesByGUIDs(seriesID, searchID, guids)
		if !ok {
			return Render(c, http.StatusOK, pages.CompareCandidatesFragment(view.CompareCandidatesView{
				SeriesID: seriesID,
				Error:    "Search session expired; please run Interactive Search again.",
			}))
		}
		if len(picked) == 0 {
			return Render(c, http.StatusOK, pages.CompareCandidatesFragment(view.CompareCandidatesView{
				SeriesID: seriesID,
				Error:    "None of the selected releases could be found in this search session.",
			}))
		}

		items := inspectCandidatesConcurrently(c, acq, cache, seriesID, searchID, picked)
		return Render(c, http.StatusOK, pages.CompareCandidatesFragment(view.CompareCandidatesView{
			SeriesID:  seriesID,
			ChapterID: baseView.ChapterID,
			VolumeID:  baseView.VolumeID,
			Items:     items,
		}))
	}
}

func collectCompareGUIDs(c echo.Context) []string {
	if single := strings.TrimSpace(c.QueryParam("guid")); single != "" {
		return []string{single}
	}
	params, _ := c.FormParams()
	return params["candidate_guid"]
}

func inspectCandidatesConcurrently(
	c echo.Context,
	acq AcquisitionService,
	cache *interactiveSearchCache,
	seriesID, searchID string,
	picked []view.SearchCandidateView,
) []view.CompareCandidateView {
	ctx := c.Request().Context()
	items := make([]view.CompareCandidateView, len(picked))
	var (
		mu sync.Mutex
		eg errgroup.Group
	)
	eg.SetLimit(maxCompareCandidates)

	for i, cand := range picked {
		slot := i
		itemCand := cand
		eg.Go(func() error {
			res := inspectOneCandidate(ctx, acq, cache, seriesID, searchID, itemCand)
			mu.Lock()
			items[slot] = res
			mu.Unlock()
			return nil
		})
	}
	_ = eg.Wait()
	return items
}

func inspectOneCandidate(
	ctx context.Context,
	acq AcquisitionService,
	cache *interactiveSearchCache,
	seriesID, searchID string,
	cand view.SearchCandidateView,
) view.CompareCandidateView {
	out := view.CompareCandidateView{
		Candidate:       cand,
		FormatLabel:     "—",
		ResolutionLabel: "—",
		EstSizeLabel:    cand.SizeLabel,
	}
	if cand.Protocol != string(domain.ProtocolDirect) {
		out.Error = "Live page preview is only available for direct scanlator chapters."
		return out
	}
	idxID, err := uuid.Parse(cand.IndexerID)
	if err != nil {
		out.Error = "Indexer reference unavailable."
		return out
	}

	insp, err := acq.InspectDirectCandidate(ctx, idxID, cand.DownloadURL)
	if err != nil {
		out.Error = indexer.RedactURLError(err).Error()
		return out
	}
	out.PageCount = insp.PageCount
	out.FormatLabel = insp.FormatLabel
	out.ResolutionLabel = insp.ResolutionLabel
	out.SampleError = insp.SampleError
	if insp.EstSizeBytes > 0 {
		out.EstSizeLabel = "~" + formatByteSize(insp.EstSizeBytes)
	}
	for _, sm := range insp.Samples {
		token := cache.putPreview(seriesID, searchID, sm.ContentType, sm.Data)
		resLabel := "—"
		if sm.Width > 0 && sm.Height > 0 {
			resLabel = fmt.Sprintf("%d×%d", sm.Width, sm.Height)
		}
		out.Samples = append(out.Samples, view.CompareSampleView{
			Label:      sm.Label,
			ImageURL:   fmt.Sprintf("/series/%s/search/preview/%s/%s", seriesID, searchID, token),
			Format:     sm.Format,
			Resolution: resLabel,
			SizeLabel:  formatByteSize(sm.SizeBytes),
		})
	}
	return out
}

func handleSeriesInteractiveSearchPreview(cache *interactiveSearchCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		if cache == nil {
			return domain.ErrNotFound
		}
		seriesID := strings.TrimSpace(c.Param("id"))
		searchID := strings.TrimSpace(c.Param("searchID"))
		token := strings.TrimSpace(c.Param("token"))
		ct, data, ok := cache.getPreview(seriesID, searchID, token)
		if !ok || len(data) == 0 {
			return domain.ErrNotFound
		}
		c.Response().Header().Set("X-Content-Type-Options", "nosniff")
		c.Response().Header().Set("Cache-Control", "private, max-age=300")
		return c.Blob(http.StatusOK, ct, data)
	}
}

func buildInteractiveSearchView(seriesID uuid.UUID, req acquisition.SearchRequest, resp *acquisition.SearchResponse) view.InteractiveSearchView {
	now := time.Now()
	chIDStr := ""
	if req.ChapterID != nil {
		chIDStr = req.ChapterID.String()
	}
	volIDStr := ""
	if req.VolumeID != nil {
		volIDStr = req.VolumeID.String()
	}

	v := view.InteractiveSearchView{
		SeriesID:        seriesID.String(),
		ChapterID:       chIDStr,
		VolumeID:        volIDStr,
		SeriesTitle:     resp.SeriesTitle,
		TargetLabel:     resp.TargetLabel,
		EnabledIndexers: resp.EnabledIndexers,
		SortCol:         colKeyScore,
		SortDir:         sortDirDesc,
		Warnings:        resp.Warnings,
	}
	for _, cand := range resp.Candidates {
		v.Candidates = append(v.Candidates, buildSearchCandidateView(now, cand, resp.IndexerPriorities))
	}
	v.TotalCandidates = len(v.Candidates)
	v.OfficialCount, v.ProviderFilters = buildProviderFilters(v.Candidates)
	return v
}

func buildSearchCandidateView(now time.Time, cand decision.EvaluatedRelease, priorities map[string]int) view.SearchCandidateView {
	sizeLbl := "—"
	if cand.Release.SizeBytes > 0 {
		sizeLbl = formatByteSize(cand.Release.SizeBytes)
	}
	ageLbl := "—"
	var publishedUnix int64
	if cand.Release.PublishedAt != nil && !cand.Release.PublishedAt.IsZero() {
		ageLbl = toTimestampView(now, cand.Release.PublishedAt, "—").Relative
		publishedUnix = cand.Release.PublishedAt.Unix()
	}
	prio := 25
	if p, ok := priorities[cand.Release.IndexerID]; ok && p > 0 {
		prio = p
	}
	breakdown := mapScoreBreakdown(cand.Score.Breakdown)
	breakdown = append(breakdown, view.ScoreFactorView{
		Label: fmt.Sprintf("Tie-breaker · Priority %d", prio),
	})
	isOfficial := cand.Release.IsOfficial ||
		cand.Parsed.QualityTier == domain.QualityTierOfficialDigitalChapter ||
		cand.Parsed.QualityTier == domain.QualityTierOfficialDigitalVolume
	row := view.SearchCandidateView{
		GUID:            cand.Release.GUID,
		Title:           cand.Release.Title,
		IndexerID:       cand.Release.IndexerID,
		IndexerName:     cand.Release.IndexerName,
		IndexerPriority: prio,
		Protocol:        string(cand.Release.Protocol),
		DownloadURL:     cand.Release.DownloadURL,
		InfoURL:         cand.Release.InfoURL,
		Coverage:        cand.Coverage,
		IsVolumePack:    cand.Parsed.IsVolumePack,
		IsComplete:      cand.Parsed.IsComplete,
		QualityTier:     string(cand.Parsed.QualityTier),
		QualityLabel:    cand.QualityStr,
		QualityRank:     cand.QualityRank,
		LanguageCode:    cand.Parsed.LanguageCode,
		LanguageLabel:   domain.LanguageLabel(cand.Parsed.LanguageCode),
		ScanlatorGroup:  cand.Parsed.ScanlatorGroup,
		IsOfficial:      isOfficial,
		AgeLabel:        ageLbl,
		PublishedAtUnix: publishedUnix,
		SizeLabel:       sizeLbl,
		SizeBytes:       cand.Release.SizeBytes,
		Seeders:         cand.Release.Seeders,
		PageCount:       cand.Release.PageCount,
		Score:           cand.Score.Score,
		ScoreBreakdown:  breakdown,
		Accepted:        cand.Score.Accepted,
		Rejections:      cand.Score.Rejections,
	}
	applyCandidateRangeSortKeys(&row, cand.Parsed)
	return row
}

func applyCandidateRangeSortKeys(row *view.SearchCandidateView, parsed domain.ParsedRelease) {
	if parsed.VolumeStart != nil {
		row.HasVolumeStart = true
		row.VolumeStart = *parsed.VolumeStart
		row.VolumeEnd = row.VolumeStart
		if parsed.VolumeEnd != nil {
			row.VolumeEnd = *parsed.VolumeEnd
		}
	}
	if parsed.ChapterStart != nil {
		row.HasChapterStart = true
		row.ChapterStart = *parsed.ChapterStart
		row.ChapterEnd = row.ChapterStart
		if parsed.ChapterEnd != nil {
			row.ChapterEnd = *parsed.ChapterEnd
		}
	}
}

func handleSeriesAutoSearch(libSvc LibraryService, tasks TaskQueueService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if tasks == nil {
			return domain.ErrNotFound
		}

		ctx := c.Request().Context()
		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		cmdName := command.NameSeriesSearch
		body := map[string]any{jsonKeySeriesID: seriesID.String()}
		dedup := "search:series:" + seriesID.String()
		label := colKeySeries

		var (
			chID  *uuid.UUID
			volID *uuid.UUID
		)
		if parsedCh := parseOptionalUUID(c.FormValue("chapter_id")); parsedCh != nil {
			chID = parsedCh
			cmdName = command.NameChapterSearch
			body["chapter_id"] = parsedCh.String()
			dedup = "search:chapter:" + parsedCh.String()
			label = colKeyChapter
		} else if parsedVol := parseOptionalUUID(c.FormValue("volume_id")); parsedVol != nil {
			volID = parsedVol
			cmdName = command.NameVolumeSearch
			body["volume_id"] = parsedVol.String()
			dedup = "search:volume:" + parsedVol.String()
			label = "volume"
		} else if scope := normalizeSearchScope(c.FormValue("scope")); scope != "" {
			body["scope"] = scope
			dedup = "search:series:" + seriesID.String() + ":" + scope
			label = scope
		}

		_, created, err := tasks.Enqueue(ctx, jobs.EnqueueInput{
			Name:     cmdName,
			DedupKey: dedup,
			Body:     body,
		})
		if err != nil {
			return err
		}

		msg := fmt.Sprintf("Queued automatic %s search.", label)
		if !created {
			msg = fmt.Sprintf("Automatic %s search is already running.", label)
		}

		if IsHTMXPartial(c.Request()) {
			return renderSeriesActivityOOB(c, libSvc, seriesID, chID, volID, msg)
		}

		return redirectWithNotice(c, "/series/"+seriesID.String(), msg)
	}
}

func normalizeSearchScope(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case tableKeyChapters:
		return tableKeyChapters
	case tableKeyVolumes:
		return tableKeyVolumes
	default:
		return ""
	}
}

func renderSeriesActivityOOB(c echo.Context, libSvc LibraryService, seriesID uuid.UUID, targetChapterID, targetVolumeID *uuid.UUID, msg string) error {
	c.Response().Header().Set("HX-Reswap", "none")

	viewData, pollUpd, queueCount := loadSeriesActivityPollData(c, libSvc, seriesID, targetChapterID, targetVolumeID)
	return Render(c, http.StatusOK, pages.SeriesGrabSwapResponse(viewData, pollUpd, queueCount, msg))
}

func loadSeriesActivityPollData(
	c echo.Context,
	libSvc LibraryService,
	seriesID uuid.UUID,
	targetChapterID, targetVolumeID *uuid.UUID,
) (*view.SeriesDetailView, view.SeriesPollUpdate, int) {
	if libSvc == nil {
		return nil, view.SeriesPollUpdate{}, 0
	}
	ctx := c.Request().Context()
	queueCount, _ := libSvc.CountActiveDownloads(ctx)
	detail, err := libSvc.GetSeriesDetail(ctx, seriesID)
	if err != nil {
		return nil, view.SeriesPollUpdate{}, queueCount
	}
	tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, "/series/"+seriesID.String())
	volPrefs := ReadTablePrefs(c.Request(), tableKeyVolumes, volumesTableDialogID, "/series/"+seriesID.String())
	vd := mapSeriesDetailToView(detail, "chapters", tablePrefs)
	vd.VolumeTablePrefs = volPrefs
	pollUpd := collectSeriesPollUpdate(vd, optionalUUIDSlice(targetChapterID), optionalUUIDSlice(targetVolumeID))
	return &vd, pollUpd, queueCount
}

func optionalUUIDSlice(id *uuid.UUID) []string {
	if id == nil {
		return nil
	}
	return []string{id.String()}
}

func handleSeriesChaptersPoll(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		detail, err := libSvc.GetSeriesDetail(ctx, id)
		if err != nil {
			return err
		}

		tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, "/series/"+id.String())
		volPrefs := ReadTablePrefs(c.Request(), tableKeyVolumes, volumesTableDialogID, "/series/"+id.String())
		viewData := mapSeriesDetailToView(detail, "chapters", tablePrefs)
		viewData.VolumeTablePrefs = volPrefs
		wanted, _ := libSvc.CountMissingMonitored(ctx)
		queueCount, _ := libSvc.CountActiveDownloads(ctx)

		prevWatchCh := splitCSVParam(c.QueryParam("watch"))
		prevWatchVol := splitCSVParam(c.QueryParam("watch_vol"))
		pollUpd := collectSeriesPollUpdate(viewData, prevWatchCh, prevWatchVol)

		return Render(c, http.StatusOK, pages.SeriesChaptersPollResponse(viewData, pollUpd, wanted, queueCount))
	}
}

func splitCSVParam(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func collectSeriesPollUpdate(vd view.SeriesDetailView, extraWatchCh, extraWatchVol []string) view.SeriesPollUpdate {
	chRows, nextCh := collectWatchedChapters(vd.VolumeGroups, extraWatchCh)
	volRows, nextVol := collectWatchedVolumes(vd.VolumeGroups, extraWatchVol)
	return view.SeriesPollUpdate{
		WatchChapters:     chRows,
		NextWatchChapters: nextCh,
		WatchVolumes:      volRows,
		NextWatchVolumes:  nextVol,
	}
}

func collectWatchedChapters(groups []view.VolumeGroupView, extraWatchIDs []string) (rows []view.ChapterRowView, nextWatchIDs []string) {
	want := make(map[string]struct{}, len(extraWatchIDs))
	for _, id := range extraWatchIDs {
		want[id] = struct{}{}
	}
	seen := make(map[string]struct{})
	for _, grp := range groups {
		for _, ch := range grp.Chapters {
			isActive := ch.DownloadState != ""
			_, isWatched := want[ch.ID]
			if !isActive && !isWatched {
				continue
			}
			if _, dup := seen[ch.ID]; dup {
				continue
			}
			seen[ch.ID] = struct{}{}
			rows = append(rows, ch)
			if isActive && len(nextWatchIDs) < 64 {
				nextWatchIDs = append(nextWatchIDs, ch.ID)
			}
		}
	}
	return rows, nextWatchIDs
}

func collectWatchedVolumes(groups []view.VolumeGroupView, extraWatchIDs []string) (rows []view.VolumeGroupView, nextWatchIDs []string) {
	want := make(map[string]struct{}, len(extraWatchIDs))
	for _, id := range extraWatchIDs {
		want[id] = struct{}{}
	}
	seen := make(map[string]struct{})
	for _, grp := range groups {
		if grp.VolumeID == "" || grp.TotalCount > 0 || len(grp.Chapters) > 0 {
			continue
		}
		isActive := grp.DownloadState != ""
		_, isWatched := want[grp.VolumeID]
		if !isActive && !isWatched {
			continue
		}
		if _, dup := seen[grp.VolumeID]; dup {
			continue
		}
		seen[grp.VolumeID] = struct{}{}
		rows = append(rows, grp)
		if isActive && len(nextWatchIDs) < 64 {
			nextWatchIDs = append(nextWatchIDs, grp.VolumeID)
		}
	}
	return rows, nextWatchIDs
}

func handleSeriesGrab(libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}

		ctx := c.Request().Context()
		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		chID := parseOptionalUUID(c.FormValue("chapter_id"))
		volID := parseOptionalUUID(c.FormValue("volume_id"))
		title := strings.TrimSpace(c.FormValue("release_title"))
		err = acq.GrabRelease(ctx, acquisition.GrabInput{
			SeriesID:       seriesID,
			ChapterID:      chID,
			VolumeID:       volID,
			IndexerID:      parseOptionalUUID(c.FormValue("indexer_id")),
			ReleaseTitle:   title,
			IndexerName:    c.FormValue("indexer_name"),
			Protocol:       domain.Protocol(strings.TrimSpace(c.FormValue("protocol"))),
			DownloadURL:    c.FormValue("download_url"),
			QualityTier:    c.FormValue("quality_tier"),
			LanguageCode:   c.FormValue("language_code"),
			ScanlatorGroup: c.FormValue("scanlator_group"),
		})
		if err != nil {
			if IsHTMXPartial(c.Request()) {
				c.Response().Header().Set("HX-Reswap", "none")
				return Render(c, http.StatusBadRequest, components.ToastErrorOOB("Grab failed: "+err.Error()))
			}
			return redirectWithError(c, "/series/"+seriesID.String(), "Grab failed: "+err.Error())
		}

		msg := fmt.Sprintf("Grabbed %q — downloading in Activity Queue.", title)
		if IsHTMXPartial(c.Request()) {
			return renderSeriesActivityOOB(c, libSvc, seriesID, chID, volID, msg)
		}

		return redirectWithNotice(c, "/series/"+seriesID.String(), msg)
	}
}
