package view

import "net/url"

// SortHeader configures a reusable clickable sortable <th> cell (zero custom JS).
type SortHeader struct {
	Label      string
	Column     string
	ActiveCol  string
	ActiveDir  string
	Href       string
	Class      string
	RightAlign bool
	HXTarget   string
	HXSwap     string
	HXPushURL  bool
}

// NextSortDir returns the next sort direction when clicking column col given the current active sort.
func NextSortDir(col, activeCol, activeDir, defaultDir string) string {
	if col == activeCol {
		if activeDir == "asc" {
			return "desc"
		}
		return "asc"
	}
	if defaultDir == "desc" {
		return "desc"
	}
	return "asc"
}

// SortURL builds a path with preserved query parameters plus the toggled sort and dir parameters.
func SortURL(basePath string, params [][2]string, col, activeCol, activeDir, defaultDir string) string {
	q := url.Values{}
	for _, kv := range params {
		if kv[0] != "" && kv[1] != "" {
			q.Set(kv[0], kv[1])
		}
	}
	q.Set("sort", col)
	q.Set("dir", NextSortDir(col, activeCol, activeDir, defaultDir))

	return basePath + "?" + q.Encode()
}

// QueryURL builds a path with optional non-empty query parameters.
func QueryURL(basePath string, params [][2]string) string {
	q := url.Values{}
	for _, kv := range params {
		if kv[0] != "" && kv[1] != "" {
			q.Set(kv[0], kv[1])
		}
	}
	if len(q) == 0 {
		return basePath
	}
	return basePath + "?" + q.Encode()
}
