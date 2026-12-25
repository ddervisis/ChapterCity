package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/notify"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleConnectionsGet(authSvc AuthService, libSvc LibraryService, notifySvc NotifyService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		var rows []view.ConnectionRowView
		if notifySvc != nil {
			list, err := notifySvc.ListConnections(c.Request().Context())
			if err != nil {
				return err
			}
			rows = make([]view.ConnectionRowView, 0, len(list))
			for _, cn := range list {
				rows = append(rows, view.ConnectionRowView{
					ID:            cn.ID.String(),
					Name:          cn.Name,
					Kind:          string(cn.Kind),
					KindLabel:     cn.Kind.Label(),
					Enabled:       cn.Enabled,
					OnGrab:        cn.OnGrab,
					OnImport:      cn.OnImport,
					OnUpgrade:     cn.OnUpgrade,
					OnHealthIssue: cn.OnHealthIssue,
					URL:           cn.URL,
					LibraryID:     cn.LibraryID,
					Topic:         cn.Topic,
					Username:      cn.Username,
					HasSecret:     cn.HasSecret,
				})
			}
		}

		meta := buildPageMeta(c, authSvc, libSvc, "Settings — Connections", "settings", "connections")
		return Render(c, http.StatusOK, pages.ConnectionsPage(meta, view.ConnectionsPageView{
			Connections: rows,
		}))
	}
}

func handleConnectionsCreate(notifySvc NotifyService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if notifySvc == nil {
			return domain.ErrNotFound
		}
		if _, err := notifySvc.CreateConnection(c.Request().Context(), parseConnectionForm(c)); err != nil {
			return redirectWithError(c, "/settings/connections", err.Error())
		}
		return redirectWithNotice(c, "/settings/connections", "Connection added.")
	}
}

func handleConnectionsUpdate(notifySvc NotifyService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if notifySvc == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if _, err := notifySvc.UpdateConnection(c.Request().Context(), id, parseConnectionForm(c)); err != nil {
			return redirectWithError(c, "/settings/connections", err.Error())
		}
		return redirectWithNotice(c, "/settings/connections", "Connection updated.")
	}
}

func handleConnectionsDelete(notifySvc NotifyService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if notifySvc == nil {
			return domain.ErrNotFound
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		if err := notifySvc.DeleteConnection(c.Request().Context(), id); err != nil {
			return redirectWithError(c, "/settings/connections", err.Error())
		}
		return redirectWithNotice(c, "/settings/connections", "Connection deleted.")
	}
}

func handleConnectionsTest(notifySvc NotifyService) echo.HandlerFunc {
	return handleIDTestAction("/settings/connections", "Connection test succeeded.", func(ctx context.Context, id uuid.UUID) error {
		if notifySvc == nil {
			return domain.ErrNotFound
		}
		return notifySvc.TestConnection(ctx, id)
	})
}

func parseConnectionForm(c echo.Context) notify.ConnectionInput {
	return notify.ConnectionInput{
		Name:          strings.TrimSpace(c.FormValue("name")),
		Kind:          notify.ConnectionKind(strings.TrimSpace(c.FormValue("kind"))),
		Enabled:       c.FormValue("enabled") == boolTrue,
		OnGrab:        c.FormValue("on_grab") == boolTrue,
		OnImport:      c.FormValue("on_import") == boolTrue,
		OnUpgrade:     c.FormValue("on_upgrade") == boolTrue,
		OnHealthIssue: c.FormValue("on_health_issue") == boolTrue,
		URL:           strings.TrimSpace(c.FormValue("url")),
		LibraryID:     strings.TrimSpace(c.FormValue("library_id")),
		Topic:         strings.TrimSpace(c.FormValue("topic")),
		Username:      strings.TrimSpace(c.FormValue("username")),
		Secret:        strings.TrimSpace(c.FormValue("secret")),
	}
}
