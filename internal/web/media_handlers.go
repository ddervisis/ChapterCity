package web

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func handleCoverServe(covers CoverReader) echo.HandlerFunc {
	return func(c echo.Context) error {
		if covers == nil {
			return domain.ErrNotFound
		}

		rc, err := covers.Open(c.Param("key"))
		if err != nil {
			if errors.Is(err, media.ErrInvalidKey) || errors.Is(err, domain.ErrNotFound) {
				return domain.ErrNotFound
			}

			return err
		}
		defer func() { _ = rc.Close() }()

		c.Response().Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		c.Response().Header().Set(echo.HeaderContentType, "image/webp")
		c.Response().WriteHeader(http.StatusOK)
		_, _ = io.Copy(c.Response().Writer, rc)

		return nil
	}
}

func toLibraryOptions(libs []library.Summary) []view.SelectOption {
	out := make([]view.SelectOption, 0, len(libs))
	for _, l := range libs {
		out = append(out, view.SelectOption{ID: l.Entity.ID.String(), Label: l.Entity.Name})
	}

	return out
}

func toQPOptions(qps []*ent.QualityProfile) []view.SelectOption {
	out := make([]view.SelectOption, 0, len(qps))
	for _, qp := range qps {
		out = append(out, view.SelectOption{ID: qp.ID.String(), Label: qp.Name})
	}

	return out
}

func toRPOptions(rps []*ent.ReleaseProfile) []view.SelectOption {
	out := make([]view.SelectOption, 0, len(rps))
	for _, rp := range rps {
		out = append(out, view.SelectOption{ID: rp.ID.String(), Label: rp.Name})
	}

	return out
}

func parseOptionalUUID(raw string) *uuid.UUID {
	if parsed, err := uuid.Parse(strings.TrimSpace(raw)); err == nil {
		return &parsed
	}

	return nil
}

func parseOptionalInt(raw string) *int {
	if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
		return &n
	}

	return nil
}

func parseOptionalInt64(raw string) *int64 {
	if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil && n > 0 {
		return &n
	}

	return nil
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}

	return out
}

func uniqueNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t == "" {
			continue
		}
		key := strings.ToLower(t)
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			out = append(out, t)
		}
	}

	return out
}

func redirectWithNotice(c echo.Context, target, notice string) error {
	setFlashCookie(c, flashPrefixNotice, notice)
	return c.Redirect(http.StatusSeeOther, target)
}

func redirectWithError(c echo.Context, target, errMsg string) error {
	setFlashCookie(c, flashPrefixError, errMsg)
	return c.Redirect(http.StatusSeeOther, target)
}

func seriesReturnPath(seriesID string) string {
	if parsed, err := uuid.Parse(strings.TrimSpace(seriesID)); err == nil {
		return "/series/" + parsed.String()
	}

	return "/"
}
