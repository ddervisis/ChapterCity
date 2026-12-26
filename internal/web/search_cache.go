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
	searchCacheTTL       = 5 * time.Minute
	searchCacheMaxItems  = 32
	providerFilterAll    = ""
	providerFilterOffKey = "__official__"
)

type cachedSearchEntry struct {
	seriesID  string
	createdAt time.Time
	fullView  view.InteractiveSearchView
}

type interactiveSearchCache struct {
	mu      sync.Mutex
	entries map[string]cachedSearchEntry
}

func newInteractiveSearchCache() *interactiveSearchCache {
	return &interactiveSearchCache{
		entries: make(map[string]cachedSearchEntry),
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

func (c *interactiveSearchCache) getFiltered(seriesID, searchID, provider string) (view.InteractiveSearchView, bool) {
	c.mu.Lock()
	entry, ok := c.entries[searchID]
	if ok && time.Since(entry.createdAt) > searchCacheTTL {
		delete(c.entries, searchID)
		ok = false
	}
	c.mu.Unlock()
	if !ok || entry.seriesID != seriesID {
		return view.InteractiveSearchView{}, false
	}

	out := entry.fullView
	key := strings.TrimSpace(provider)
	out.ActiveProvider = key
	if key == providerFilterAll {
		return out, true
	}

	filtered := make([]view.SearchCandidateView, 0, len(entry.fullView.Candidates))
	for _, cand := range entry.fullView.Candidates {
		if matchesProviderFilter(cand, key) {
			filtered = append(filtered, cand)
		}
	}
	out.Candidates = filtered

	return out, true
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
