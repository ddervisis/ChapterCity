package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/web/templates/components"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

type apiResponseError struct {
	status    int
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

func (e *apiResponseError) Error() string  { return e.Message }
func (e *apiResponseError) GetStatus() int { return e.status }

func newHTTPErrorHandler(logger *slog.Logger) echo.HTTPErrorHandler {
	return func(err error, c echo.Context) {
		if c.Response().Committed {
			return
		}

		status, code, message := classifyError(err)

		if status >= http.StatusInternalServerError {
			logger.Error("http request failed",
				slog.Int("status", status),
				slog.String("method", c.Request().Method),
				slog.String("path", c.Request().URL.Path),
				slog.String("error", err.Error()),
			)
		}

		reqID := c.Response().Header().Get(echo.HeaderXRequestID)
		path := c.Request().URL.Path

		if strings.HasPrefix(path, "/api/") {
			_ = c.JSON(status, apiResponseError{
				Code:      code,
				Message:   message,
				RequestID: reqID,
			})
			return
		}

		SetVaryHTMX(c)

		if IsHTMXPartial(c.Request()) {
			c.Response().Header().Set("HX-Reswap", "none")
			_ = Render(c, status, components.ToastErrorOOB(message))
			return
		}

		meta := view.PageMeta{
			Title:       http.StatusText(status),
			ThemeChoice: ReadThemeChoice(c.Request()),
			CurrentPath: path,
		}
		_ = Render(c, status, pages.ErrorPage(meta, status, message))
	}
}

func classifyError(err error) (status int, code, message string) {
	// Check domain sentinel errors BEFORE *echo.HTTPError because slog-echo wraps
	// non-HTTPError handler errors in echo.NewHTTPError(500).SetInternal(err).
	switch {
	case errors.Is(err, domain.ErrUnauthorized):
		return http.StatusUnauthorized, "unauthorized", "Authentication required."
	case errors.Is(err, domain.ErrForbidden):
		return http.StatusForbidden, "forbidden", "Access denied."
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound, "not_found", "Resource not found."
	case errors.Is(err, domain.ErrInvalidInput):
		return http.StatusBadRequest, "invalid_input", "Invalid request input."
	case errors.Is(err, domain.ErrRateLimited):
		return http.StatusTooManyRequests, "rate_limited", "Too many attempts. Please wait and try again."
	case errors.Is(err, domain.ErrConflict):
		return http.StatusConflict, "conflict", "Resource conflict."
	}

	if he, ok := errors.AsType[*echo.HTTPError](err); ok {
		status = he.Code
		if msg, ok := he.Message.(string); ok && msg != "" {
			message = msg
		} else {
			message = http.StatusText(status)
		}
		return status, statusToCode(status), message
	}

	return http.StatusInternalServerError, "internal_error", "Internal server error."
}

func statusToCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusConflict:
		return "conflict"
	case http.StatusUnprocessableEntity:
		return "unprocessable_entity"
	case http.StatusTooManyRequests:
		return "rate_limited"
	default:
		if status >= http.StatusInternalServerError {
			return "internal_error"
		}

		return "request_error"
	}
}
