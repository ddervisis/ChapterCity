package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

type mappingTargetKind string

const (
	mappingTargetUnmatched mappingTargetKind = ""
	mappingTargetChapter   mappingTargetKind = "ch"
	mappingTargetVolume    mappingTargetKind = "vol"
)

type fileMappingTarget struct {
	kind mappingTargetKind
	id   uuid.UUID
}

func parseFileMappingTarget(raw string) fileMappingTarget {
	kindStr, idStr, ok := strings.Cut(strings.TrimSpace(raw), ":")
	if !ok {
		return fileMappingTarget{kind: mappingTargetUnmatched}
	}
	parsed, err := uuid.Parse(idStr)
	if err != nil {
		return fileMappingTarget{kind: mappingTargetUnmatched}
	}

	switch mappingTargetKind(kindStr) {
	case mappingTargetChapter:
		return fileMappingTarget{kind: mappingTargetChapter, id: parsed}
	case mappingTargetVolume:
		return fileMappingTarget{kind: mappingTargetVolume, id: parsed}
	case mappingTargetUnmatched:
		return fileMappingTarget{kind: mappingTargetUnmatched}
	default:
		return fileMappingTarget{kind: mappingTargetUnmatched}
	}
}

func formatFileMappingTarget(kind mappingTargetKind, id uuid.UUID) string {
	return string(kind) + ":" + id.String()
}

func handleSeriesManageFiles(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		formParams, err := c.FormParams()
		if err != nil {
			return domain.ErrInvalidInput
		}

		returnURL := sanitizeReturnPath(c.FormValue("return_to"))
		if returnURL == "/" {
			returnURL = "/series/" + id.String()
		}

		if strings.EqualFold(strings.TrimSpace(c.FormValue("action")), "delete") {
			return handleDeleteSelectedFiles(c, libSvc, id, formParams["delete_ids"], returnURL)
		}

		mappings := parseFileMappings(formParams, loadLabelLookupIfNeeded(c, libSvc, id, formParams))
		mappedCount, err := libSvc.MapSeriesFiles(c.Request().Context(), id, mappings)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrInvalidInput) {
				return redirectWithError(c, returnURL, err.Error())
			}

			return err
		}

		msg := fmt.Sprintf("Saved file changes (%d file(s) mapped).", mappedCount)
		return redirectWithNotice(c, returnURL, msg)
	}
}

func handleDeleteSelectedFiles(c echo.Context, libSvc LibraryService, seriesID uuid.UUID, rawIDs []string, returnURL string) error {
	ids := parseUUIDSlice(rawIDs)
	if len(ids) == 0 {
		return redirectWithError(c, returnURL, "Select at least one file to delete.")
	}

	deleted, err := libSvc.DeleteMediaFiles(c.Request().Context(), seriesID, ids)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrInvalidInput) {
			return redirectWithError(c, returnURL, err.Error())
		}

		return err
	}

	return redirectWithNotice(c, returnURL, fmt.Sprintf("Removed %d file(s).", deleted))
}

type bulkFileEditSpec struct {
	field     string
	value     string
	label     string
	toastVerb string
	upd       library.BulkFileUpdate
}

func parseBulkFileEditSpec(c echo.Context) (bulkFileEditSpec, error) {
	field := strings.ToLower(strings.TrimSpace(c.FormValue("field")))
	switch field {
	case colKeyLanguage:
		code := domain.NormalizeLanguage(c.FormValue("language_code"))
		lbl := domain.LanguageLabel(code)
		return bulkFileEditSpec{
			field:     colKeyLanguage,
			value:     code,
			label:     lbl,
			toastVerb: "language set to " + lbl,
			upd:       library.BulkFileUpdate{LanguageCode: &code},
		}, nil
	case colKeyQuality:
		qt, err := domain.ParseQualityTier(c.FormValue("quality_tier"))
		if err != nil {
			return bulkFileEditSpec{}, err
		}
		return bulkFileEditSpec{
			field:     colKeyQuality,
			value:     string(qt),
			label:     qt.Label(),
			toastVerb: "quality set to " + qt.Label(),
			upd:       library.BulkFileUpdate{QualityTier: &qt},
		}, nil
	case colKeyGroup:
		grp := strings.TrimSpace(c.FormValue("scanlator_group"))
		lbl := grp
		if lbl == "" {
			lbl = "(cleared)"
		}
		return bulkFileEditSpec{
			field:     colKeyGroup,
			value:     grp,
			label:     lbl,
			toastVerb: "release group updated",
			upd:       library.BulkFileUpdate{ScanlatorGroup: &grp},
		}, nil
	default:
		return bulkFileEditSpec{}, fmt.Errorf("%w: unsupported bulk file field %q", domain.ErrInvalidInput, field)
	}
}

func handleSeriesFilesBulkUpdate(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		formParams, err := c.FormParams()
		if err != nil {
			return domain.ErrInvalidInput
		}

		returnURL := sanitizeReturnPath(c.FormValue("return_to"))
		if returnURL == "/" {
			returnURL = "/series/" + id.String()
		}

		ids := parseUUIDSlice(append(formParams["file_ids"], formParams["delete_ids"]...))
		if len(ids) == 0 {
			return respondBulkFileError(c, returnURL, "Select at least one file first.")
		}

		spec, err := parseBulkFileEditSpec(c)
		if err != nil {
			return respondBulkFileError(c, returnURL, err.Error())
		}

		updated, err := libSvc.UpdateMediaFilesBulk(c.Request().Context(), id, ids, spec.upd)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrInvalidInput) {
				return respondBulkFileError(c, returnURL, err.Error())
			}

			return err
		}

		msg := fmt.Sprintf("Updated %d file(s): %s.", updated, spec.toastVerb)
		if IsHTMXPartial(c.Request()) {
			inDialog := c.FormValue("scope") == "dlg"
			singleFileID := strings.TrimSpace(c.FormValue("single_file_id"))
			idStrs := make([]string, 0, len(ids))
			for _, u := range ids {
				idStrs = append(idStrs, u.String())
			}
			swap := view.ManageFilesBulkSwapView{
				SeriesID:           id.String(),
				InDialog:           inDialog,
				SingleFileID:       singleFileID,
				Field:              spec.field,
				FileIDs:            idStrs,
				Value:              spec.value,
				Label:              spec.label,
				LanguageOptions:    toLanguageOptions(),
				QualityTierOptions: toQualityTierOptions(),
				ToastMsg:           msg,
			}
			populateAffectedRowsForBulkFiles(c, libSvc, id, ids, &swap)
			c.Response().Header().Set("HX-Reswap", "none")
			return Render(c, http.StatusOK, pages.ManageFilesBulkSwapResponse(swap))
		}

		return redirectWithNotice(c, returnURL, msg)
	}
}

func populateAffectedRowsForBulkFiles(c echo.Context, libSvc LibraryService, seriesID uuid.UUID, fileIDs []uuid.UUID, swap *view.ManageFilesBulkSwapView) {
	detail, err := libSvc.GetSeriesDetail(c.Request().Context(), seriesID)
	if err != nil {
		return
	}
	affected := make(map[uuid.UUID]struct{}, len(fileIDs))
	for _, u := range fileIDs {
		affected[u] = struct{}{}
	}
	chPrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, "/series/"+seriesID.String())
	volPrefs := ReadTablePrefs(c.Request(), tableKeyVolumes, volumesTableDialogID, "/series/"+seriesID.String())
	vd := mapSeriesDetailToView(detail, "chapters", chPrefs)
	swap.ChapterCols = chPrefs.Columns
	swap.VolumeCols = volPrefs.Columns

	chIDs, volIDs := collectAffectedChapterAndVolumeIDs(detail, affected)
	for _, grp := range vd.VolumeGroups {
		if grp.VolumeID != "" && grp.TotalCount == 0 && len(grp.Chapters) == 0 {
			if _, ok := volIDs[grp.VolumeID]; ok {
				swap.UpdatedVolumes = append(swap.UpdatedVolumes, grp)
			}
			continue
		}
		for _, ch := range grp.Chapters {
			if _, ok := chIDs[ch.ID]; ok {
				swap.UpdatedChapters = append(swap.UpdatedChapters, ch)
			}
		}
	}
}

func collectAffectedChapterAndVolumeIDs(detail *library.SeriesDetail, affected map[uuid.UUID]struct{}) (chIDs, volIDs map[string]struct{}) {
	chIDs = make(map[string]struct{})
	volIDs = make(map[string]struct{})
	for _, g := range detail.VolumeGroups {
		for _, ch := range g.Chapters {
			if ch.MediaFileID != nil {
				if _, ok := affected[*ch.MediaFileID]; ok {
					chIDs[ch.ID.String()] = struct{}{}
				}
			}
		}
		if g.Volume != nil && len(g.Chapters) == 0 {
			for _, vf := range g.VolumeFiles {
				if _, ok := affected[vf.ID]; ok {
					volIDs[g.Volume.ID.String()] = struct{}{}
					break
				}
			}
		}
	}
	return chIDs, volIDs
}

func respondBulkFileError(c echo.Context, returnURL, msg string) error {
	if IsHTMXPartial(c.Request()) {
		c.Response().Header().Set("HX-Reswap", "none")
		return Render(c, http.StatusBadRequest, components.ToastErrorOOB(msg))
	}

	return redirectWithError(c, returnURL, msg)
}

func parseUUIDSlice(raw []string) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{}, len(raw))
	out := make([]uuid.UUID, 0, len(raw))
	for _, s := range raw {
		parsed, err := uuid.Parse(strings.TrimSpace(s))
		if err != nil {
			continue
		}
		if _, dup := seen[parsed]; dup {
			continue
		}
		seen[parsed] = struct{}{}
		out = append(out, parsed)
	}

	return out
}

func loadLabelLookupIfNeeded(c echo.Context, libSvc LibraryService, seriesID uuid.UUID, params map[string][]string) map[string]fileMappingTarget {
	if !hasUnresolvedMappingLabel(params) {
		return nil
	}

	detail, err := libSvc.GetSeriesDetail(c.Request().Context(), seriesID)
	if err != nil {
		return nil
	}

	return buildTargetLabelLookup(detail)
}

func hasUnresolvedMappingLabel(params map[string][]string) bool {
	for key, vals := range params {
		if !strings.HasPrefix(key, "map_") || len(vals) == 0 {
			continue
		}
		v := strings.TrimSpace(vals[0])
		if v != "" && parseFileMappingTarget(v).kind == mappingTargetUnmatched {
			return true
		}
	}
	return false
}

func buildTargetLabelLookup(detail *library.SeriesDetail) map[string]fileMappingTarget {
	lookup := make(map[string]fileMappingTarget, len(detail.VolumeGroups)*2)
	addTargetOptions(lookup, buildVolumeSelectOptions(detail.VolumeGroups))
	addTargetOptions(lookup, buildChapterSelectOptions(detail.VolumeGroups))
	for _, g := range detail.VolumeGroups {
		if g.Volume != nil {
			lookup[strings.ToLower("Volume "+g.Volume.VolumeDisplay)] = fileMappingTarget{kind: mappingTargetVolume, id: g.Volume.ID}
		}
		for _, ch := range g.Chapters {
			lookup[strings.ToLower("Ch. "+ch.NumberDisplay)] = fileMappingTarget{kind: mappingTargetChapter, id: ch.ID}
		}
	}
	return lookup
}

func addTargetOptions(lookup map[string]fileMappingTarget, opts []view.SelectOption) {
	for _, opt := range opts {
		if target := parseFileMappingTarget(opt.ID); target.kind != mappingTargetUnmatched {
			lookup[strings.ToLower(opt.Label)] = target
		}
	}
}

func parseFileMappings(params map[string][]string, labelLookup map[string]fileMappingTarget) []library.FileMapping {
	var out []library.FileMapping
	for key, vals := range params {
		rawID, ok := strings.CutPrefix(key, "map_")
		if !ok {
			continue
		}
		mfID, err := uuid.Parse(rawID)
		if err != nil {
			continue
		}

		val := ""
		if len(vals) > 0 {
			val = strings.TrimSpace(vals[0])
		}

		target := parseFileMappingTarget(val)
		if target.kind == mappingTargetUnmatched && val != "" && labelLookup != nil {
			if resolved, ok := labelLookup[strings.ToLower(val)]; ok {
				target = resolved
			}
		}
		m := library.FileMapping{MediaFileID: mfID}
		switch target.kind {
		case mappingTargetChapter:
			idCopy := target.id
			m.ChapterID = &idCopy
		case mappingTargetVolume:
			idCopy := target.id
			m.VolumeID = &idCopy
		case mappingTargetUnmatched:
		}

		applyMappingFormMeta(&m, params, rawID)
		out = append(out, m)
	}

	return out
}

func applyMappingFormMeta(m *library.FileMapping, params map[string][]string, rawID string) {
	if qVals := params["quality_"+rawID]; len(qVals) > 0 {
		if qt := domain.QualityTier(strings.TrimSpace(qVals[0])); qt != "" {
			m.QualityTier = &qt
		}
	}
	if gVals := params["group_"+rawID]; len(gVals) > 0 {
		grp := gVals[0]
		m.ScanlatorGroup = &grp
	}
	if lVals := params["lang_"+rawID]; len(lVals) > 0 {
		lang := lVals[0]
		m.LanguageCode = &lang
	}
}
