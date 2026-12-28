package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	seriesChaptersPageSize       = 50
	seriesFilesPageSize          = 50
	manageFilesDatalistThreshold = 200
)

func parsePositivePage(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// prepareVolumeGroupsForInitialRender keeps small chapter lists expanded and collapses
// large chapter groups (> seriesChaptersPageSize) for HTMX lazy-loading on first open.
func prepareVolumeGroupsForInitialRender(groups []view.VolumeGroupView, eagerPage int, query string, forceEager bool) {
	for i := range groups {
		total := len(groups[i].Chapters)
		groups[i].FilteredCount = total
		if total <= seriesChaptersPageSize {
			groups[i].ChapterPage = 1
			groups[i].ChapterTotalPages = 1
			if total > 0 {
				groups[i].ChapterPageStart = 1
				groups[i].ChapterPageEnd = total
			}
			continue
		}

		if forceEager {
			groups[i].DefaultOpen = true
			sliceVolumeGroupPage(&groups[i], eagerPage, query)
			continue
		}

		groups[i].DefaultOpen = false
		groups[i].LazyChapters = true
		groups[i].ChapterPage = 1
		groups[i].ChapterTotalPages = (total + seriesChaptersPageSize - 1) / seriesChaptersPageSize
		groups[i].Chapters = nil
	}
}

func sliceVolumeGroupPage(grp *view.VolumeGroupView, page int, rawQuery string) {
	query := strings.TrimSpace(rawQuery)
	filtered := filterChapterRows(grp.Chapters, query)
	total := len(filtered)
	totalPages := max(1, (total+seriesChaptersPageSize-1)/seriesChaptersPageSize)
	page = min(max(page, 1), totalPages)

	start := (page - 1) * seriesChaptersPageSize
	end := min(start+seriesChaptersPageSize, total)

	grp.LazyChapters = false
	grp.ChapterQuery = query
	grp.FilteredCount = total
	grp.ChapterPage = page
	grp.ChapterTotalPages = totalPages
	if total > 0 {
		grp.ChapterPageStart = start + 1
		grp.ChapterPageEnd = end
		grp.Chapters = filtered[start:end]
	} else {
		grp.ChapterPageStart = 0
		grp.ChapterPageEnd = 0
		grp.Chapters = nil
	}
}

func filterChapterRows(rows []view.ChapterRowView, query string) []view.ChapterRowView {
	if query == "" {
		return rows
	}
	needle := strings.ToLower(query)
	out := make([]view.ChapterRowView, 0, min(len(rows), seriesChaptersPageSize))
	for _, ch := range rows {
		if strings.Contains(strings.ToLower(ch.NumberDisplay), needle) ||
			strings.Contains(strings.ToLower("ch. "+ch.NumberDisplay), needle) ||
			strings.Contains(strings.ToLower(ch.Title), needle) {
			out = append(out, ch)
		}
	}
	return out
}

func sliceMediaFilesPage(vd *view.SeriesDetailView, page int) {
	total := len(vd.MediaFiles)
	vd.TotalMediaFiles = total
	vd.UseTargetDatalist = len(vd.VolumeOptions)+len(vd.ChapterOptions) > manageFilesDatalistThreshold

	totalPages := max(1, (total+seriesFilesPageSize-1)/seriesFilesPageSize)
	page = min(max(page, 1), totalPages)
	start := (page - 1) * seriesFilesPageSize
	end := min(start+seriesFilesPageSize, total)

	vd.FilesPage = page
	vd.FilesTotalPages = totalPages
	if total > 0 {
		vd.FilesPageStart = start + 1
		vd.FilesPageEnd = end
		vd.MediaFiles = vd.MediaFiles[start:end]
		if vd.UseTargetDatalist {
			populateMediaFileOptionLabels(vd)
		}
	} else {
		vd.FilesPageStart = 0
		vd.FilesPageEnd = 0
		vd.MediaFiles = nil
	}
}

func populateMediaFileOptionLabels(vd *view.SeriesDetailView) {
	labelByID := make(map[string]string, len(vd.VolumeOptions)+len(vd.ChapterOptions))
	for _, opt := range vd.VolumeOptions {
		labelByID[opt.ID] = opt.Label
	}
	for _, opt := range vd.ChapterOptions {
		labelByID[opt.ID] = opt.Label
	}
	for i := range vd.MediaFiles {
		if lbl, ok := labelByID[vd.MediaFiles[i].CurrentTarget]; ok {
			vd.MediaFiles[i].CurrentTargetOptionLabel = lbl
		}
	}
}

// handleSeriesChaptersPage serves paginated, filterable, sortable chapter rows for one
// VolumeGroupCard (used for both HTMX lazy-load on first <details> open and Prev/Next paging).
func handleSeriesChaptersPage(libSvc LibraryService) echo.HandlerFunc {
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

		chCol, chDir := parseChapterTableSort(c)
		groups := mapVolumeGroupsWithActivity(detail)
		sortVolumeGroupChapters(groups, chCol, chDir)

		volID := strings.TrimSpace(c.QueryParam("volume_id"))
		grp, found := findVolumeGroupView(groups, volID)
		if !found {
			return domain.ErrNotFound
		}

		page := parsePositivePage(c.QueryParam("page"))
		query := strings.TrimSpace(c.QueryParam("q"))
		sliceVolumeGroupPage(&grp, page, query)

		tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, "/series/"+id.String()+"?tab=chapters")
		tablePrefs.SortCol = chCol
		tablePrefs.SortDir = chDir

		if c.QueryParam("append") == "1" {
			return Render(c, http.StatusOK, pages.VolumeChapterRowsChunk(id.String(), grp, tablePrefs))
		}

		return Render(c, http.StatusOK, pages.VolumeChaptersTableBody(id.String(), grp, tablePrefs))
	}
}

// handleSeriesManageFilesDialog lazy-loads paginated Manage Files rows into #manage-files-dialog-body
// so initial GET /series/:id stays lightweight even with hundreds of files and 1,000+ chapters.
func handleSeriesManageFilesDialog(libSvc LibraryService) echo.HandlerFunc {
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

		tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, "/series/"+id.String())
		viewData := mapSeriesDetailToView(detail, seriesTabFiles, tablePrefs)
		applyManageFilesScope(c, detail, &viewData)
		applySeriesDetailSort(c, &viewData)

		return Render(c, http.StatusOK, pages.SeriesManageFilesBody(viewData, true))
	}
}

func applyManageFilesScope(c echo.Context, detail *library.SeriesDetail, vd *view.SeriesDetailView) {
	scope := normalizeSearchScope(c.QueryParam("scope"))
	volID := strings.TrimSpace(c.QueryParam("volume_id"))

	if volID != "" {
		vd.FilesVolumeID = volID
		targetVol, chTargets := collectVolumeFileTargets(detail, volID)
		if targetVol != "" {
			vd.FilesScopeHeading = "Manage Files — " + targetVol
		}
		var filtered []view.MediaFileRowView
		for _, mf := range vd.MediaFiles {
			if mf.CurrentTarget == "volume:"+volID || chTargets[mf.CurrentTarget] {
				filtered = append(filtered, mf)
			}
		}
		vd.MediaFiles = filtered
		return
	}

	switch scope {
	case tableKeyChapters:
		vd.FilesScope = tableKeyChapters
		vd.FilesScopeHeading = "Manage Files — Chapters"
		var filtered []view.MediaFileRowView
		for _, mf := range vd.MediaFiles {
			if !mf.IsVolumePack {
				filtered = append(filtered, mf)
			}
		}
		vd.MediaFiles = filtered
	case tableKeyVolumes:
		vd.FilesScope = tableKeyVolumes
		vd.FilesScopeHeading = "Manage Files — Volumes"
		var filtered []view.MediaFileRowView
		for _, mf := range vd.MediaFiles {
			if mf.IsVolumePack {
				filtered = append(filtered, mf)
			}
		}
		vd.MediaFiles = filtered
	}
}

func collectVolumeFileTargets(detail *library.SeriesDetail, volID string) (heading string, chTargets map[string]bool) {
	chTargets = make(map[string]bool)
	for _, g := range detail.VolumeGroups {
		if g.Volume != nil && g.Volume.ID.String() == volID {
			heading = "Volume " + g.Volume.VolumeDisplay
			for _, ch := range g.Chapters {
				chTargets["chapter:"+ch.ID.String()] = true
			}
			break
		}
	}
	return heading, chTargets
}
