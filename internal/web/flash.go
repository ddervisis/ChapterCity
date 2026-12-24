package web

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

const (
	flashCookieName   = "chaptercity_flash"
	flashCookieMaxAge = 60
	flashPrefixNotice = "notice|"
	flashPrefixError  = "error|"
)

func setFlashCookie(c echo.Context, kindPrefix, message string) {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(kindPrefix + message))
	http.SetCookie(c.Response(), &http.Cookie{ //nolint:gosec // Secure enabled on HTTPS/production; local dev runs on plain HTTP.
		Name:     flashCookieName,
		Value:    encoded,
		Path:     "/",
		MaxAge:   flashCookieMaxAge,
		HttpOnly: true,
		Secure:   isHTTPSRequest(c.Request()),
		SameSite: http.SameSiteLaxMode,
	})
}

func popFlash(c echo.Context) (notice, errMsg string) {
	cookie, err := c.Cookie(flashCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return "", ""
	}

	// Expire immediately so F5 / browser refresh never replays old notifications.
	http.SetCookie(c.Response(), &http.Cookie{ //nolint:gosec // Secure enabled on HTTPS/production; local dev runs on plain HTTP.
		Name:     flashCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPSRequest(c.Request()),
		SameSite: http.SameSiteLaxMode,
	})

	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return "", ""
	}

	text := string(raw)
	if msg, ok := strings.CutPrefix(text, flashPrefixNotice); ok {
		return msg, ""
	}
	if msg, ok := strings.CutPrefix(text, flashPrefixError); ok {
		return "", msg
	}

	return "", ""
}
