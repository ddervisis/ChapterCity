// Package web implements Chapter City's Echo HTTP server, HTMX helpers, auth middleware,
// /api/v1 JSON endpoints, and /opds Atom feed.
package web

import (
	"bytes"
	"net/http"

	"github.com/a-h/templ"
	"github.com/labstack/echo/v4"
)

const boolTrue = "true"

// IsHTMXPartial reports whether the request expects an HTMX fragment rather than a full HTML page.
func IsHTMXPartial(r *http.Request) bool {
	return r.Header.Get("HX-Request") == boolTrue && r.Header.Get("HX-Boosted") != boolTrue
}

// SetVaryHTMX sets Vary: HX-Request so caches never mix full pages and HTML fragments.
func SetVaryHTMX(c echo.Context) {
	c.Response().Header().Add("Vary", "HX-Request")
}

// Render renders a templ component into a buffer first so template errors do not corrupt partial responses.
func Render(c echo.Context, status int, component templ.Component) error {
	var buf bytes.Buffer
	if err := component.Render(c.Request().Context(), &buf); err != nil {
		return err
	}

	return c.HTMLBlob(status, buf.Bytes())
}
