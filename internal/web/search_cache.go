package web

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	searchCacheTTL       = 15 * time.Minute
	searchCacheMaxItems  = 32
	previewCacheMaxItems = 48
	providerFilterAll    = ""
	providerFilterOffKey = "__official__"
)

type cachedSearchEntry struct {
	seriesID  string
	createdAt time.Time
	fullView  view.InteractiveSearchView
}

type cachedPreviewImage struct {
	seriesID    string
	searchID    string
	createdAt   time.Time
	contentType string
	data        []byte
}

type interactiveSearchCache struct {
	mu       sync.Mutex
	entries  map[string]cachedSearchEntry
	previews map[string]cachedPreviewImage
}

func newInteractiveSearchCache() *interactiveSearchCache {
	return &interactiveSearchCache{
		entries:  make(map[string]cachedSearchEntry),
		previews: make(map[string]cachedPreviewImage),
	}
}

func (c *interactiveSearchCache) put(v view.InteractiveSearchView) string {
	id := uuid.NewString()
	c.putWithID(id, v)
	return id
}

func (c *interactiveSearchCache) putWithID(id string, v view.InteractiveSearchView) {
	v.SearchID = id

	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	c.entries[id] = cachedSearchEntry{
		seriesID:  v.SeriesID,
		createdAt: time.Now(),
		fullView:  v,
	}
}

func (c *interactiveSearchCache) getFilteredSorted(seriesID, searchID, provider, sortCol, sortDir string) (view.InteractiveSearchView, bool) {
	c.mu.Lock()
	entry, ok := c.entries[searchID]
	if ok && time.Since(entry.createdAt) > searchCacheTTL {
		delete(c.entries, searchID)
		ok = false
	}
	if ok && entry.seriesID == seriesID {
		entry.createdAt = time.Now()
		c.entries[searchID] = entry
	}
	c.mu.Unlock()
	if !ok || entry.seriesID != seriesID {
		return view.InteractiveSearchView{}, false
	}

	out := entry.fullView
	key := strings.TrimSpace(provider)
	out.ActiveProvider = key
	out.SortCol = sortCol
	out.SortDir = sortDir

	candidates := make([]view.SearchCandidateView, 0, len(entry.fullView.Candidates))
	for _, cand := range entry.fullView.Candidates {
		if key == providerFilterAll || matchesProviderFilter(cand, key) {
			candidates = append(candidates, cand)
		}
	}
	sortSearchCandidates(candidates, sortCol, sortDir)
	out.Candidates = candidates

	return out, true
}

func (c *interactiveSearchCache) getCandidatesByGUIDs(seriesID, searchID string, guids []string) (view.InteractiveSearchView, []view.SearchCandidateView, bool) {
	c.mu.Lock()
	entry, ok := c.entries[searchID]
	if ok && time.Since(entry.createdAt) > searchCacheTTL {
		delete(c.entries, searchID)
		ok = false
	}
	if ok && entry.seriesID == seriesID {
		entry.createdAt = time.Now()
		c.entries[searchID] = entry
	}
	c.mu.Unlock()
	if !ok || entry.seriesID != seriesID {
		return view.InteractiveSearchView{}, nil, false
	}

	byGUID := make(map[string]view.SearchCandidateView, len(entry.fullView.Candidates))
	for _, cand := range entry.fullView.Candidates {
		byGUID[cand.GUID] = cand
	}

	picked := make([]view.SearchCandidateView, 0, len(guids))
	seen := make(map[string]struct{}, len(guids))
	for _, g := range guids {
		clean := strings.TrimSpace(g)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		if cand, exists := byGUID[clean]; exists {
			seen[clean] = struct{}{}
			picked = append(picked, cand)
		}
	}
	return entry.fullView, picked, true
}

func (c *interactiveSearchCache) putPreview(seriesID, searchID, contentType string, data []byte) string {
	token := uuid.NewString()
	key := searchID + ":" + token

	c.mu.Lock()
	defer c.mu.Unlock()
	c.prunePreviewsLocked()
	c.previews[key] = cachedPreviewImage{
		seriesID:    seriesID,
		searchID:    searchID,
		createdAt:   time.Now(),
		contentType: contentType,
		data:        data,
	}
	return token
}

func (c *interactiveSearchCache) getPreview(seriesID, searchID, token string) (contentType string, data []byte, ok bool) {
	key := searchID + ":" + token
	c.mu.Lock()
	defer c.mu.Unlock()
	item, exists := c.previews[key]
	if !exists || item.seriesID != seriesID || item.searchID != searchID {
		return "", nil, false
	}
	if time.Since(item.createdAt) > searchCacheTTL {
		delete(c.previews, key)
		return "", nil, false
	}
	return item.contentType, item.data, true
}

func (c *interactiveSearchCache) prunePreviewsLocked() {
	cutoff := time.Now().Add(-searchCacheTTL)
	for k, p := range c.previews {
		if p.createdAt.Before(cutoff) {
			delete(c.previews, k)
		}
	}
	for len(c.previews) >= previewCacheMaxItems {
		var oldestKey string
		var oldestAt time.Time
		for k, p := range c.previews {
			if oldestKey == "" || p.createdAt.Before(oldestAt) {
				oldestKey = k
				oldestAt = p.createdAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(c.previews, oldestKey)
	}
}

func (c *interactiveSearchCache) pruneLocked() {
	cutoff := time.Now().Add(-searchCacheTTL)
	for id, e := range c.entries {
		if e.createdAt.Before(cutoff) {
			delete(c.entries, id)
		}
	}
	if len(c.entries) < searchCacheMaxItems {
		return
	}
	// Evict oldest entry when cap is reached.
	var oldestID string
	var oldestAt time.Time
	for id, e := range c.entries {
		if oldestID == "" || e.createdAt.Before(oldestAt) {
			oldestID = id
			oldestAt = e.createdAt
		}
	}
	if oldestID != "" {
		delete(c.entries, oldestID)
	}
}

func matchesProviderFilter(cand view.SearchCandidateView, key string) bool {
	if key == providerFilterOffKey {
		return cand.IsOfficial
	}
	return strings.EqualFold(candidateProviderName(cand), key)
}

func candidateProviderName(cand view.SearchCandidateView) string {
	if grp := strings.TrimSpace(cand.ScanlatorGroup); grp != "" {
		return grp
	}
	return strings.TrimSpace(cand.IndexerName)
}

func buildProviderFilters(candidates []view.SearchCandidateView) (officialCount int, filters []view.ProviderFilterView) {
	type agg struct {
		label      string
		count      int
		isOfficial bool
	}
	byKey := make(map[string]*agg)
	for _, cand := range candidates {
		if cand.IsOfficial {
			officialCount++
		}
		name := candidateProviderName(cand)
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		if cur, ok := byKey[lower]; ok {
			cur.count++
			if cand.IsOfficial {
				cur.isOfficial = true
			}
		} else {
			byKey[lower] = &agg{label: name, count: 1, isOfficial: cand.IsOfficial}
		}
	}

	filters = make([]view.ProviderFilterView, 0, len(byKey))
	for _, a := range byKey {
		filters = append(filters, view.ProviderFilterView{
			Key:        a.label,
			Label:      a.label,
			Count:      a.count,
			IsOfficial: a.isOfficial,
		})
	}
	slices.SortFunc(filters, func(a, b view.ProviderFilterView) int {
		if a.IsOfficial != b.IsOfficial {
			if a.IsOfficial {
				return -1
			}
			return 1
		}
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})

	return officialCount, filters
}
