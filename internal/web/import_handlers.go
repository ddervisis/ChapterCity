package web

import (
	"errors"
	"fmt"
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
		data := view.ImportExistingPageView{
			SelectedLibraryID: selectedID,
			Libraries:         toLibraryOptions(libs),
			QualityProfiles:   toQPOptions(qps),
			ReleaseProfiles:   toRPOptions(rps),
		}

		if selectedID != "" {
			if libUUID, pErr := uuid.Parse(selectedID); pErr == nil {
				folders, sErr := libSvc.ScanUnmappedFolders(ctx, libUUID)
				if sErr != nil {
					data.ScanError = "Failed scanning root folder: " + sErr.Error()
				} else {
					data.UnmappedFolders = mapUnmappedFoldersToView(folders)
				}
			}
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Import Existing Library", "add", "import")
		return Render(c, http.StatusOK, pages.ImportExistingPage(meta, data))
	}
}

func handleImportExistingSearch(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		ctx := c.Request().Context()

		query := strings.TrimSpace(c.QueryParam("q"))
		folderName := strings.TrimSpace(c.QueryParam("folder_name"))
		libID := strings.TrimSpace(c.QueryParam("library_id"))
		idx, _ := strconv.Atoi(strings.TrimSpace(c.QueryParam("index")))

		qps, err := libSvc.ListQualityProfiles(ctx)
		if err != nil {
			return err
		}
		rps, err := libSvc.ListReleaseProfiles(ctx)
		if err != nil {
			return err
		}

		var matches []view.SearchResultView
		if query != "" {
			nsfwAllowed, _ := libSvc.GetNSFWEnabled(ctx)
			hits, sErr := libSvc.SearchExternal(ctx, query, nsfwAllowed)
			if sErr == nil {
				if len(hits) > 5 {
					hits = hits[:5]
				}
				matches = mapSearchHitsToView(hits, nil)
			}
		}

		candidates := view.ImportFolderCandidatesView{
			Index:           idx,
			LibraryID:       libID,
			FolderName:      folderName,
			SearchQuery:     query,
			Matches:         matches,
			QualityProfiles: toQPOptions(qps),
			ReleaseProfiles: toRPOptions(rps),
		}

		return Render(c, http.StatusOK, pages.ImportFolderCandidates(candidates))
	}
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

func parseUUIDOrNil(raw string) uuid.UUID {
	if parsed, err := uuid.Parse(strings.TrimSpace(raw)); err == nil {
		return parsed
	}

	return uuid.Nil
}

func mapUnmappedFoldersToView(folders []library.UnmappedFolder) []view.UnmappedFolderView {
	out := make([]view.UnmappedFolderView, 0, len(folders))
	for i, f := range folders {
		hits := make([]library.ExternalSearchHit, 0, len(f.SuggestedMatches))
		for _, m := range f.SuggestedMatches {
			hits = append(hits, library.ExternalSearchHit{Result: m})
		}
		out = append(out, view.UnmappedFolderView{
			Index:            i,
			FolderName:       f.FolderName,
			SearchQuery:      f.SearchQuery,
			ComicInfoSeries:  f.ComicInfoSeries,
			ArchiveCount:     f.ArchiveCount,
			SampleFiles:      f.SampleFiles,
			SuggestedMatches: mapSearchHitsToView(hits, nil),
		})
	}

	return out
}
