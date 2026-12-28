package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	posterCookieName   = "chaptercity_posters"
	posterCookieMaxAge = 365 * 24 * 60 * 60
	posterSizeSmall    = "small"
	posterSizeMedium   = "medium"
	posterSizeLarge    = "large"
)

// DefaultPosterPrefs returns the out-of-the-box Series Index poster options.
func DefaultPosterPrefs(returnTo string) view.PosterPrefsView {
	return view.PosterPrefsView{
		Size:                posterSizeMedium,
		DetailedProgressBar: false,
		ShowTitle:           true,
		ShowMonitored:       true,
		ShowRootFolder:      true,
		ShowFormat:          true,
		ShowQualityProfile:  false,
		ShowSearch:          false,
		ReturnTo:            sanitizeReturnPath(returnTo),
	}
}

// ReadPosterPrefs parses the validated poster display preference cookie against defaults.
func ReadPosterPrefs(r *http.Request, returnTo string) view.PosterPrefsView {
	prefs := DefaultPosterPrefs(returnTo)
	cookie, err := r.Cookie(posterCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return prefs
	}

	vals, err := url.ParseQuery(cookie.Value)
	if err != nil {
		return prefs
	}

	prefs.Size = normalizePosterSize(vals.Get("size"))
	prefs.DetailedProgressBar = parseCookieBool(vals, "dpb", prefs.DetailedProgressBar)
	prefs.ShowTitle = parseCookieBool(vals, "title", prefs.ShowTitle)
	prefs.ShowMonitored = parseCookieBool(vals, "mon", prefs.ShowMonitored)
	prefs.ShowRootFolder = parseCookieBool(vals, "root", prefs.ShowRootFolder)
	prefs.ShowFormat = parseCookieBool(vals, "fmt", prefs.ShowFormat)
	prefs.ShowQualityProfile = parseCookieBool(vals, "qp", prefs.ShowQualityProfile)
	prefs.ShowSearch = parseCookieBool(vals, "search", prefs.ShowSearch)
	return prefs
}

func handlePosterPrefsPost(cfg *config.Config, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		returnTo := sanitizeReturnPath(c.FormValue("return_to"))

		var prefs view.PosterPrefsView
		if c.FormValue("action") == "reset" {
			prefs = DefaultPosterPrefs(returnTo)
		} else {
			prefs = view.PosterPrefsView{
				Size:                normalizePosterSize(c.FormValue("poster_size")),
				DetailedProgressBar: formCheckboxEnabled(c, "detailed_progress_bar"),
				ShowTitle:           formCheckboxEnabled(c, "show_title"),
				ShowMonitored:       formCheckboxEnabled(c, "show_monitored"),
				ShowRootFolder:      formCheckboxEnabled(c, "show_root_folder"),
				ShowFormat:          formCheckboxEnabled(c, "show_format"),
				ShowQualityProfile:  formCheckboxEnabled(c, "show_quality_profile"),
				ShowSearch:          formCheckboxEnabled(c, "show_search"),
				ReturnTo:            returnTo,
			}
		}

		writePosterPrefsCookie(c, cfg, encodePosterPrefs(prefs))

		if IsHTMXPartial(c.Request()) && libSvc != nil {
			queryVals := parseReturnQuery(returnTo)
			data, err := buildSeriesIndexView(c.Request().Context(), libSvc, queryVals, prefs)
			if err != nil {
				return err
			}
			msg := "Poster options saved."
			if c.FormValue("action") == "reset" {
				msg = "Poster options reset to defaults."
			}
			return Render(c, http.StatusOK, pages.SeriesPosterPrefsSwapResponse(data, msg))
		}

		return c.Redirect(http.StatusSeeOther, returnTo)
	}
}

func normalizePosterSize(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case posterSizeSmall:
		return posterSizeSmall
	case posterSizeLarge:
		return posterSizeLarge
	default:
		return posterSizeMedium
	}
}

func formCheckboxEnabled(c echo.Context, name string) bool {
	val := strings.TrimSpace(c.FormValue(name))
	return val == boolTrue || val == "1" || val == "on"
}

func parseCookieBool(vals url.Values, key string, fallback bool) bool {
	if !vals.Has(key) {
		return fallback
	}
	return vals.Get(key) == "1"
}

func encodePosterPrefs(p view.PosterPrefsView) string {
	vals := url.Values{}
	vals.Set("size", normalizePosterSize(p.Size))
	vals.Set("dpb", boolDigit(p.DetailedProgressBar))
	vals.Set("title", boolDigit(p.ShowTitle))
	vals.Set("mon", boolDigit(p.ShowMonitored))
	vals.Set("root", boolDigit(p.ShowRootFolder))
	vals.Set("fmt", boolDigit(p.ShowFormat))
	vals.Set("qp", boolDigit(p.ShowQualityProfile))
	vals.Set("search", boolDigit(p.ShowSearch))
	return vals.Encode()
}

func boolDigit(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func writePosterPrefsCookie(c echo.Context, cfg *config.Config, value string) {
	http.SetCookie(c.Response(), &http.Cookie{ //nolint:gosec // local dev runs over plain HTTP; Secure is enforced when not dev or over HTTPS.
		Name:     posterCookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   posterCookieMaxAge,
		HttpOnly: true,
		Secure:   !cfg.IsDev() && isHTTPSRequest(c.Request()),
		SameSite: http.SameSiteLaxMode,
	})
}

func parseReturnQuery(returnTo string) url.Values {
	u, err := url.Parse(returnTo)
	if err != nil {
		return url.Values{}
	}
	return u.Query()
}
