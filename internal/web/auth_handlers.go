package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const sessionCookieMaxAge = 7 * 24 * 60 * 60

func handleLoginGet(authSvc AuthService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if authSvc.Method() != domain.AuthForms {
			return c.Redirect(http.StatusSeeOther, "/")
		}

		hasAdmin, err := authSvc.HasAdminUser(c.Request().Context())
		if err != nil {
			return err
		}
		if !hasAdmin {
			return c.Redirect(http.StatusSeeOther, "/setup")
		}

		meta := view.PageMeta{
			Title:       "Sign In",
			ThemeChoice: ReadThemeChoice(c.Request()),
			CurrentPath: "/login",
		}
		form := view.AuthFormView{
			ReturnTo: sanitizeReturnPath(c.QueryParam("return_to")),
		}

		return Render(c, http.StatusOK, pages.LoginPage(meta, form))
	}
}

func handleLoginPost(cfg *config.Config, authSvc AuthService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if authSvc.Method() != domain.AuthForms {
			return c.Redirect(http.StatusSeeOther, "/")
		}

		username := strings.TrimSpace(c.FormValue("username"))
		password := c.FormValue("password")
		returnTo := sanitizeReturnPath(c.FormValue("return_to"))

		token, err := authSvc.AuthenticateUser(
			c.Request().Context(),
			c.RealIP(),
			username,
			password,
			c.Request().UserAgent(),
		)
		if err != nil {
			status := http.StatusUnauthorized
			msg := "Invalid username or password."
			if errors.Is(err, domain.ErrRateLimited) {
				status = http.StatusTooManyRequests
				msg = "Too many login attempts. Please wait a minute and try again."
			} else if !errors.Is(err, domain.ErrUnauthorized) {
				return err
			}

			meta := view.PageMeta{
				Title:       "Sign In",
				ThemeChoice: ReadThemeChoice(c.Request()),
				CurrentPath: "/login",
			}
			return Render(c, status, pages.LoginPage(meta, view.AuthFormView{
				Username: username,
				Error:    msg,
				ReturnTo: returnTo,
			}))
		}

		setSessionCookie(c, cfg, token, sessionCookieMaxAge)
		return c.Redirect(http.StatusSeeOther, returnTo)
	}
}

func handleLogoutPost(cfg *config.Config, authSvc AuthService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if cookie, err := c.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
			_ = authSvc.DeleteSession(c.Request().Context(), cookie.Value)
		}

		setSessionCookie(c, cfg, "", -1)
		return c.Redirect(http.StatusSeeOther, "/login")
	}
}

func handleSetupGet(authSvc AuthService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if authSvc.Method() != domain.AuthForms {
			return c.Redirect(http.StatusSeeOther, "/")
		}

		hasAdmin, err := authSvc.HasAdminUser(c.Request().Context())
		if err != nil {
			return err
		}
		if hasAdmin {
			return c.Redirect(http.StatusSeeOther, "/login")
		}

		meta := view.PageMeta{
			Title:       "Initial Setup",
			ThemeChoice: ReadThemeChoice(c.Request()),
			CurrentPath: "/setup",
		}

		return Render(c, http.StatusOK, pages.SetupPage(meta, view.AuthFormView{}))
	}
}

func handleSetupPost(cfg *config.Config, authSvc AuthService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if authSvc.Method() != domain.AuthForms {
			return c.Redirect(http.StatusSeeOther, "/")
		}

		username := strings.TrimSpace(c.FormValue("username"))
		password := c.FormValue("password")

		if err := authSvc.SetupAdmin(c.Request().Context(), username, password); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return c.Redirect(http.StatusSeeOther, "/login")
			}
			if !errors.Is(err, domain.ErrInvalidInput) {
				return err
			}

			meta := view.PageMeta{
				Title:       "Initial Setup",
				ThemeChoice: ReadThemeChoice(c.Request()),
				CurrentPath: "/setup",
			}
			return Render(c, http.StatusUnprocessableEntity, pages.SetupPage(meta, view.AuthFormView{
				Username: username,
				Error:    "Username must be 2–64 characters and password at least 10 characters.",
			}))
		}

		token, err := authSvc.AuthenticateUser(
			c.Request().Context(),
			c.RealIP(),
			username,
			password,
			c.Request().UserAgent(),
		)
		if err != nil {
			return c.Redirect(http.StatusSeeOther, "/login")
		}

		setSessionCookie(c, cfg, token, sessionCookieMaxAge)
		return c.Redirect(http.StatusSeeOther, "/")
	}
}

func setSessionCookie(c echo.Context, cfg *config.Config, value string, maxAge int) {
	http.SetCookie(c.Response(), &http.Cookie{ //nolint:gosec // local dev runs over plain HTTP; Secure is enabled for HTTPS/production.
		Name:     sessionCookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   !cfg.IsDev() && isHTTPSRequest(c.Request()),
		SameSite: http.SameSiteLaxMode,
	})
}
