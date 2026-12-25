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

func handleSeriesRescan(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		res, err := libSvc.RescanSeriesDisk(c.Request().Context(), id)
		if err != nil {
			return redirectWithError(c, "/series/"+id.String(), "Disk scan failed: "+err.Error())
		}

		msg := fmt.Sprintf("Disk scan complete: %d file(s) found, %d chapter(s) matched.", res.FilesFound, res.ChaptersMatched)
		if res.UnmatchedFiles > 0 {
			msg = fmt.Sprintf("Disk scan complete: %d file(s) found, %d chapter(s) matched, %d unmatched — open Manage Files to map them.", res.FilesFound, res.ChaptersMatched, res.UnmatchedFiles)
		}
		return redirectWithNotice(c, "/series/"+id.String(), msg)
	}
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
			returnURL = "/series/" + id.String() + "?tab=files"
		}

		if strings.EqualFold(strings.TrimSpace(c.FormValue("action")), "delete") {
			return handleDeleteSelectedFiles(c, libSvc, id, formParams["delete_ids"], returnURL)
		}

		mappings := parseFileMappings(formParams)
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
			c.Response().Header().Set("HX-Reswap", "none")
			return Render(c, http.StatusOK, pages.ManageFilesBulkSwapResponse(view.ManageFilesBulkSwapView{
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
			}))
		}

		return redirectWithNotice(c, returnURL, msg)
	}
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

func parseFileMappings(params map[string][]string) []library.FileMapping {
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
			val = vals[0]
		}

		target := parseFileMappingTarget(val)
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

func handleChapterDeleteFile(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		target := seriesReturnPath(c.FormValue("series_id"))
		if err := libSvc.DeleteChapterFile(ctx, id); err != nil {
			if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrInvalidInput) {
				if IsHTMXPartial(c.Request()) {
					return err
				}
				return redirectWithError(c, target, err.Error())
			}

			return err
		}

		if detail, wanted, ok := loadDetailForHTMX(c, libSvc); ok {
			chCol, chDir := parseChapterTableSort(c)
			groups := mapVolumeGroupsWithActivity(detail)
			sortVolumeGroupChapters(groups, chCol, chDir)
			tablePrefs := ReadTablePrefs(c.Request(), tableKeyChapters, chaptersTableDialogID, target)
			tablePrefs.SortCol = chCol
			tablePrefs.SortDir = chDir
			oob := view.ChapterSwapOOB{
				WantedCount: wanted,
				Owned:       detail.OwnedChapters,
				Total:       detail.TotalChapters,
				UpdateOwned: true,
				ToastMsg:    "Chapter file removed.",
			}
			if grp, found := findVolumeGroupContainingChapter(groups, id.String()); found && grp.VolumeID != "" {
				c.Response().Header().Set("HX-Retarget", "#volume-group-"+grp.VolumeID)
				c.Response().Header().Set("HX-Reswap", "outerHTML")
				return Render(c, http.StatusOK, pages.VolumeGroupSwapResponse(detail.Series.ID.String(), grp, tablePrefs, oob))
			}
			if row, found := findChapterRowView(groups, id.String()); found {
				return Render(c, http.StatusOK, pages.ChapterRowSwapResponse(detail.Series.ID.String(), row, tablePrefs.Columns, oob))
			}
		}

		return redirectWithNotice(c, target, "Chapter file removed.")
	}
}
