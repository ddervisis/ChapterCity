package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/web/templates/layouts"
)

const (
	themeCookieName        = "chaptercity_theme"
	showAdvancedCookieName = "chaptercity_show_advanced"
)

// ReadShowAdvanced reads whether the user enabled Advanced settings display.
func ReadShowAdvanced(r *http.Request) bool {
	cookie, err := r.Cookie(showAdvancedCookieName)
	return err == nil && cookie.Value == "1"
}

func handleSetShowAdvanced(cfg *config.Config) echo.HandlerFunc {
	return func(c echo.Context) error {
		val := "0"
		if c.FormValue("show_advanced") == boolTrue || c.FormValue("show_advanced") == "1" {
			val = "1"
		}

		http.SetCookie(c.Response(), &http.Cookie{ //nolint:gosec // local dev runs over plain HTTP; Secure is enforced when not dev or over HTTPS.
			Name:     showAdvancedCookieName,
			Value:    val,
			Path:     "/",
			MaxAge:   365 * 24 * 60 * 60,
			HttpOnly: true,
			Secure:   !cfg.IsDev() && isHTTPSRequest(c.Request()),
			SameSite: http.SameSiteLaxMode,
		})

		target := sanitizeReturnPath(c.FormValue("return_to"))
		return c.Redirect(http.StatusSeeOther, target)
	}
}

// ReadThemeChoice reads the validated theme preference from request cookies.
func ReadThemeChoice(r *http.Request) domain.ThemeChoice {
	cookie, err := r.Cookie(themeCookieName)
	if err != nil {
		return domain.ThemeAuto
	}

	return domain.ParseThemeChoice(cookie.Value)
}

func handleSetTheme(cfg *config.Config) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		choice := domain.ParseThemeChoice(c.FormValue("theme"))

		http.SetCookie(c.Response(), &http.Cookie{ //nolint:gosec // local dev runs over plain HTTP; Secure is enforced when not dev or over HTTPS.
			Name:     themeCookieName,
			Value:    string(choice),
			Path:     "/",
			MaxAge:   365 * 24 * 60 * 60,
			HttpOnly: true,
			Secure:   !cfg.IsDev() && isHTTPSRequest(c.Request()),
			SameSite: http.SameSiteLaxMode,
		})

		target := sanitizeReturnPath(c.FormValue("return_to"))

		if IsHTMXPartial(c.Request()) {
			return Render(c, http.StatusOK, layouts.ThemeSwitchOOB(choice, target))
		}

		return c.Redirect(http.StatusSeeOther, target)
	}
}

func sanitizeReturnPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
		return "/"
	}
	if len(trimmed) > 1 && (trimmed[1] == '/' || trimmed[1] == '\\') {
		return "/"
	}
	if u, err := url.Parse(trimmed); err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}

	return trimmed
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}

	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
