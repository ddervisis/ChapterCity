package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent/downloadclient"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleDownloadClientsGet(authSvc AuthService, libSvc LibraryService, acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		var rows []acquisition.DownloadClientSummary
		if acq != nil {
			var err error
			if rows, err = acq.ListDownloadClients(c.Request().Context()); err != nil {
				return err
			}
		}

		items := make([]view.DownloadClientRowView, 0, len(rows))
		for _, r := range rows {
			e := r.Entity
			items = append(items, view.DownloadClientRowView{
				ID:                     e.ID.String(),
				Name:                   e.Name,
				Kind:                   string(e.Kind),
				KindLabel:              downloadClientKindLabel(e.Kind),
				Enabled:                e.Enabled,
				Priority:               e.Priority,
				Host:                   e.Host,
				Port:                   e.Port,
				UseSSL:                 e.UseSsl,
				URLBase:                e.URLBase,
				Username:               e.Username,
				HasPassword:            r.HasPassword,
				HasAPIKey:              r.HasAPIKey,
				Category:               e.Category,
				PostImportCategory:     e.PostImportCategory,
				InitialState:           string(e.InitialState),
				SequentialOrder:        e.SequentialOrder,
				FirstAndLastFirst:      e.FirstAndLastFirst,
				ContentLayout:          string(e.ContentLayout),
				RemotePathFrom:         e.RemotePathMappingFrom,
				RemotePathTo:           e.RemotePathMappingTo,
				MaxConcurrentDownloads: e.MaxConcurrentDownloads,
				PageDelayMS:            e.PageDelayMs,
			})
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Settings — Download Clients", "settings", "downloaders")
		return Render(c, http.StatusOK, pages.DownloadClientsPage(meta, view.DownloadClientsPageView{
			Clients: items,
		}))
	}
}

func handleDownloadClientsCreate(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}

		if _, err := acq.CreateDownloadClient(c.Request().Context(), parseDownloadClientForm(c)); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) {
				return redirectWithError(c, "/settings/downloaders", err.Error())
			}
			return err
		}

		return redirectWithNotice(c, "/settings/downloaders", "Download client added.")
	}
}

func handleDownloadClientsUpdate(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		if _, err := acq.UpdateDownloadClient(c.Request().Context(), id, parseDownloadClientForm(c)); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) {
				return redirectWithError(c, "/settings/downloaders", err.Error())
			}
			return err
		}

		return redirectWithNotice(c, "/settings/downloaders", "Download client updated.")
	}
}

func handleDownloadClientsDelete(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}

		if err := acq.DeleteDownloadClient(c.Request().Context(), id); err != nil {
			return err
		}

		return redirectWithNotice(c, "/settings/downloaders", "Download client deleted.")
	}
}

func handleDownloadClientsTestDraft(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}
		err := acq.TestDownloadClientInput(c.Request().Context(), nil, parseDownloadClientForm(c))
		return renderDownloadClientTestResult(c, err)
	}
}

func handleDownloadClientsTest(acq AcquisitionService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		if acq == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if strings.TrimSpace(c.FormValue("kind")) != "" {
			return renderDownloadClientTestResult(c, acq.TestDownloadClientInput(c.Request().Context(), &id, parseDownloadClientForm(c)))
		}
		return renderDownloadClientTestResult(c, acq.TestDownloadClient(c.Request().Context(), id))
	}
}

func renderDownloadClientTestResult(c echo.Context, err error) error {
	if IsHTMXPartial(c.Request()) {
		c.Response().Header().Set("HX-Reswap", "none")
		if err != nil {
			return Render(c, http.StatusOK, components.ToastErrorOOB("Test failed: "+err.Error()))
		}
		return Render(c, http.StatusOK, components.ToastOOB("Download client test succeeded."))
	}
	if err != nil {
		return redirectWithError(c, "/settings/downloaders", "Test failed: "+err.Error())
	}
	return redirectWithNotice(c, "/settings/downloaders", "Download client test succeeded.")
}

func parseDownloadClientForm(c echo.Context) acquisition.DownloadClientInput {
	prio, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("priority")))
	port, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("port")))
	maxConc, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("max_concurrent_downloads")))
	delayMS, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("page_delay_ms")))

	return acquisition.DownloadClientInput{
		Name:                   c.FormValue("name"),
		Kind:                   downloadclient.Kind(strings.TrimSpace(c.FormValue("kind"))),
		Enabled:                c.FormValue("enabled") == boolTrue,
		Priority:               prio,
		Host:                   c.FormValue("host"),
		Port:                   port,
		UseSSL:                 c.FormValue("use_ssl") == boolTrue,
		URLBase:                c.FormValue("url_base"),
		Username:               c.FormValue("username"),
		Password:               c.FormValue("password"),
		APIKey:                 c.FormValue("api_key"),
		Category:               c.FormValue("category"),
		PostImportCategory:     c.FormValue("post_import_category"),
		InitialState:           downloadclient.InitialState(strings.TrimSpace(c.FormValue("initial_state"))),
		SequentialOrder:        c.FormValue("sequential_order") == boolTrue,
		FirstAndLastFirst:      c.FormValue("first_and_last_first") == boolTrue,
		ContentLayout:          downloadclient.ContentLayout(strings.TrimSpace(c.FormValue("content_layout"))),
		RemotePathFrom:         c.FormValue("remote_path_from"),
		RemotePathTo:           c.FormValue("remote_path_to"),
		MaxConcurrentDownloads: maxConc,
		PageDelayMS:            delayMS,
	}
}

func downloadClientKindLabel(k downloadclient.Kind) string {
	switch k {
	case downloadclient.KindBuiltinCbz:
		return "Built-in CBZ"
	case downloadclient.KindQbittorrent:
		return "qBittorrent"
	case downloadclient.KindSabnzbd:
		return "SABnzbd"
	default:
		return string(k)
	}
}
