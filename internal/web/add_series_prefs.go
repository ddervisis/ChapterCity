package web

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	addDefaultsCookieName   = "chaptercity_add_defaults"
	addDefaultsCookieMaxAge = 365 * 24 * 60 * 60
	addHitCacheMaxEntries   = 256
	addHitCacheTTL          = 30 * time.Minute
	decimalChoiceShow       = "show"
	decimalChoiceHide       = "hide"
)

// readAddSeriesDefaults loads the last-used Add New Series modal selections from cookie
// and resolves them against currently available libraries and profiles.
func readAddSeriesDefaults(r *http.Request, libs, qps, rps []view.SelectOption) view.AddSeriesDefaultsView {
	defs := view.AddSeriesDefaultsView{
		MonitoringMode: string(domain.MonitoringAll),
	}
	if len(libs) > 0 {
		defs.LibraryID = libs[0].ID
	}
	if len(qps) > 0 {
		defs.QualityProfileID = qps[0].ID
	}

	cookie, err := r.Cookie(addDefaultsCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return defs
	}
	vals, err := url.ParseQuery(cookie.Value)
	if err != nil {
		return defs
	}

	if v := strings.TrimSpace(vals.Get("lib")); hasSelectOption(libs, v) {
		defs.LibraryID = v
	}
	if v := strings.TrimSpace(vals.Get("qp")); hasSelectOption(qps, v) {
		defs.QualityProfileID = v
	}
	if v := strings.TrimSpace(vals.Get("rp")); v == "" || hasSelectOption(rps, v) {
		defs.ReleaseProfileID = v
	}
	if v := strings.TrimSpace(vals.Get("mon")); v != "" {
		defs.MonitoringMode = string(domain.ParseMonitoringMode(v))
	}
	if v := strings.TrimSpace(vals.Get("dec")); v == decimalChoiceShow || v == decimalChoiceHide {
		defs.HideDecimalChapters = v
	}
	defs.StartSearch = vals.Get("search") == "1"
	return defs
}

func writeAddSeriesDefaultsCookie(w http.ResponseWriter, r *http.Request, defs view.AddSeriesDefaultsView) {
	vals := url.Values{}
	if defs.LibraryID != "" {
		vals.Set("lib", defs.LibraryID)
	}
	if defs.QualityProfileID != "" {
		vals.Set("qp", defs.QualityProfileID)
	}
	if defs.ReleaseProfileID != "" {
		vals.Set("rp", defs.ReleaseProfileID)
	}
	if defs.MonitoringMode != "" {
		vals.Set("mon", defs.MonitoringMode)
	}
	if defs.HideDecimalChapters == decimalChoiceShow || defs.HideDecimalChapters == decimalChoiceHide {
		vals.Set("dec", defs.HideDecimalChapters)
	}
	if defs.StartSearch {
		vals.Set("search", "1")
	} else {
		vals.Set("search", "0")
	}
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // local dev runs over plain HTTP; Secure is enforced over HTTPS.
		Name:     addDefaultsCookieName,
		Value:    vals.Encode(),
		Path:     "/",
		MaxAge:   addDefaultsCookieMaxAge,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func hasSelectOption(opts []view.SelectOption, id string) bool {
	if id == "" {
		return false
	}
	for _, o := range opts {
		if o.ID == id {
			return true
		}
	}
	return false
}

type cachedAddHit struct {
	hit       view.SearchResultView
	createdAt time.Time
}

type addSearchHitCache struct {
	mu      sync.Mutex
	entries map[string]cachedAddHit
	order   []string
}

func newAddSearchHitCache() *addSearchHitCache {
	return &addSearchHitCache{
		entries: make(map[string]cachedAddHit),
	}
}

func (c *addSearchHitCache) store(hit view.SearchResultView) string {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	token := hex.EncodeToString(raw[:])
	hit.HitToken = token

	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.order) >= addHitCacheMaxEntries {
		evict := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, evict)
	}
	c.entries[token] = cachedAddHit{hit: hit, createdAt: time.Now()}
	c.order = append(c.order, token)
	return token
}

func (c *addSearchHitCache) get(token string) (view.SearchResultView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[strings.TrimSpace(token)]
	if !ok || time.Since(entry.createdAt) > addHitCacheTTL {
		delete(c.entries, strings.TrimSpace(token))
		return view.SearchResultView{}, false
	}
	return entry.hit, true
}

func (c *addSearchHitCache) markExisting(token, seriesID string) (view.SearchResultView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.TrimSpace(token)
	entry, ok := c.entries[key]
	if !ok {
		return view.SearchResultView{}, false
	}
	entry.hit.ExistingID = seriesID
	c.entries[key] = entry
	return entry.hit, true
}
