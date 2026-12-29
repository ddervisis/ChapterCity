package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	maxClientBodyBytes = 10 << 20
	qbitTimeout        = 20 * time.Second
)

// QBittorrentConfig configures a qBittorrent Web API v2 client.
type QBittorrentConfig struct {
	Host              string
	Port              int
	UseSSL            bool
	URLBase           string
	APIKey            string
	Username          string
	Password          string
	Category          string
	InitialState      string // "started" | "force_started" | "stopped"
	SequentialOrder   bool
	FirstAndLastFirst bool
	ContentLayout     string // "default" | "original" | "subfolder"
	RemotePathFrom    string
	RemotePathTo      string
}

// QBittorrentClient implements ExternalClient against qBittorrent Web API v2.
type QBittorrentClient struct {
	cfg        QBittorrentConfig
	baseURL    string
	httpClient *http.Client

	mu       sync.Mutex
	loggedIn bool
}

// NewQBittorrentClient builds a cookie-jar-backed qBittorrent Web API v2 client using an SSRF-guarded local transport.
func NewQBittorrentClient(cfg QBittorrentConfig, baseHTTP *http.Client) (*QBittorrentClient, error) {
	baseURL, err := buildClientBaseURL(cfg.Host, cfg.Port, cfg.UseSSL, cfg.URLBase)
	if err != nil {
		return nil, err
	}

	jar, _ := cookiejar.New(nil)
	client := netutil.NewLocalIntegrationHTTPClient(qbitTimeout)
	if baseHTTP != nil {
		cloned := *baseHTTP
		client = &cloned
	}
	client.Jar = jar

	return &QBittorrentClient{
		cfg:        cfg,
		baseURL:    baseURL,
		httpClient: client,
	}, nil
}

// Test authenticates and fetches `/api/v2/app/version`.
func (q *QBittorrentClient) Test(ctx context.Context) error {
	if err := q.ensureAuth(ctx); err != nil {
		return err
	}
	body, err := q.doRequest(ctx, http.MethodGet, "/api/v2/app/version", nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(body)) == "" {
		return errors.New("qbittorrent returned empty version")
	}

	return nil
}

// Add submits a torrent URL or magnet link tagged with Category.
func (q *QBittorrentClient) Add(ctx context.Context, req AddRequest) (string, error) {
	if err := q.ensureAuth(ctx); err != nil {
		return "", err
	}

	cat := strings.TrimSpace(req.Category)
	if cat == "" {
		cat = strings.TrimSpace(q.cfg.Category)
	}
	if cat == "" {
		cat = "chaptercity"
	}

	form := url.Values{}
	form.Set("urls", strings.TrimSpace(req.URL))
	form.Set("category", cat)
	q.applyAddOptions(form)

	body, err := q.doRequest(ctx, http.MethodPost, "/api/v2/torrents/add", form)
	if err != nil {
		return "", err
	}
	if strings.EqualFold(strings.TrimSpace(string(body)), "fails.") {
		return "", errors.New("qbittorrent rejected torrent add")
	}

	if hash := extractMagnetBTIH(req.URL); hash != "" {
		return hash, nil
	}

	// Best-effort match against newly queued torrent by title in category.
	if items, lErr := q.List(ctx, cat); lErr == nil {
		normTitle := domain.NormalizeTitle(req.Title)
		for _, it := range items {
			if normTitle != "" && domain.NormalizeTitle(it.Name) == normTitle {
				return it.ExternalID, nil
			}
		}
	}

	return strings.TrimSpace(req.Title), nil
}

type qbitTorrentDTO struct {
	Hash        string  `json:"hash"`
	Name        string  `json:"name"`
	Category    string  `json:"category"`
	State       string  `json:"state"`
	Progress    float64 `json:"progress"`
	Size        int64   `json:"size"`
	ContentPath string  `json:"content_path"`
	SavePath    string  `json:"save_path"`
}

// List polls `/api/v2/torrents/info` filtered by category.
func (q *QBittorrentClient) List(ctx context.Context, category string) ([]Item, error) {
	if err := q.ensureAuth(ctx); err != nil {
		return nil, err
	}

	cat := strings.TrimSpace(category)
	if cat == "" {
		cat = strings.TrimSpace(q.cfg.Category)
	}
	endpoint := "/api/v2/torrents/info"
	if cat != "" {
		endpoint += "?category=" + url.QueryEscape(cat)
	}

	body, err := q.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var rows []qbitTorrentDTO
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("decode qbittorrent torrents: %w", err)
	}

	out := make([]Item, 0, len(rows))
	for _, r := range rows {
		rawPath := strings.TrimSpace(r.ContentPath)
		if rawPath == "" {
			rawPath = strings.TrimSpace(r.SavePath)
		}
		out = append(out, Item{
			ExternalID:    r.Hash,
			Name:          r.Name,
			Category:      r.Category,
			State:         mapQBitState(r.State, r.Progress),
			ProgressPct:   r.Progress * 100,
			SizeBytes:     r.Size,
			OutputPath:    MapRemotePath(rawPath, q.cfg.RemotePathFrom, q.cfg.RemotePathTo),
			StatusMessage: r.State,
		})
	}

	return out, nil
}

// Remove deletes a torrent from qBittorrent (preserving files on disk unless deleteFiles is true).
func (q *QBittorrentClient) Remove(ctx context.Context, externalID string, deleteFiles bool) error {
	if err := q.ensureAuth(ctx); err != nil {
		return err
	}

	form := url.Values{}
	form.Set("hashes", strings.TrimSpace(externalID))
	if deleteFiles {
		form.Set("deleteFiles", "true")
	} else {
		form.Set("deleteFiles", "false")
	}

	_, err := q.doRequest(ctx, http.MethodPost, "/api/v2/torrents/delete", form)
	return err
}

// SetCategory updates a torrent's category in qBittorrent (used for Post-Import Category).
func (q *QBittorrentClient) SetCategory(ctx context.Context, externalID, category string) error {
	if strings.TrimSpace(externalID) == "" || strings.TrimSpace(category) == "" {
		return nil
	}
	if err := q.ensureAuth(ctx); err != nil {
		return err
	}

	form := url.Values{}
	form.Set("hashes", strings.TrimSpace(externalID))
	form.Set("category", strings.TrimSpace(category))

	_, err := q.doRequest(ctx, http.MethodPost, "/api/v2/torrents/setCategory", form)
	return err
}

func (q *QBittorrentClient) applyAddOptions(form url.Values) {
	switch strings.ToLower(strings.TrimSpace(q.cfg.InitialState)) {
	case "force_started":
		form.Set("forced", "true")
	case "stopped":
		form.Set("stopped", "true")
		form.Set("paused", "true")
	}
	if q.cfg.SequentialOrder {
		form.Set("sequentialDownload", "true")
	}
	if q.cfg.FirstAndLastFirst {
		form.Set("firstLastPiecePrio", "true")
	}
	switch strings.ToLower(strings.TrimSpace(q.cfg.ContentLayout)) {
	case "original":
		form.Set("contentLayout", "Original")
	case "subfolder":
		form.Set("contentLayout", "Subfolder")
	}
}

func (q *QBittorrentClient) ensureAuth(ctx context.Context) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if strings.TrimSpace(q.cfg.APIKey) != "" {
		return nil
	}
	if q.loggedIn || (strings.TrimSpace(q.cfg.Username) == "" && strings.TrimSpace(q.cfg.Password) == "") {
		return nil
	}

	form := url.Values{}
	form.Set("username", q.cfg.Username)
	form.Set("password", q.cfg.Password)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.baseURL+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("create qbittorrent login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", q.baseURL)

	resp, err := q.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("qbittorrent login: %w", indexer.RedactURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	trimmed := strings.TrimSpace(string(body))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (trimmed != "" && !strings.EqualFold(trimmed, "ok.")) {
		return fmt.Errorf("qbittorrent login failed (HTTP %d)", resp.StatusCode)
	}
	q.loggedIn = true

	return nil
}

func (q *QBittorrentClient) doRequest(ctx context.Context, method, relPath string, form url.Values) ([]byte, error) {
	var bodyReader io.Reader
	if form != nil {
		bodyReader = strings.NewReader(form.Encode())
	}

	req, err := http.NewRequestWithContext(ctx, method, q.baseURL+relPath, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("build qbittorrent request: %w", err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Referer", q.baseURL)
	if apiKey := strings.TrimSpace(q.cfg.APIKey); apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := q.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("qbittorrent request: %w", indexer.RedactURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		q.mu.Lock()
		q.loggedIn = false
		q.mu.Unlock()
		return nil, fmt.Errorf("qbittorrent authentication rejected (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("qbittorrent HTTP %d", resp.StatusCode)
	}

	return io.ReadAll(io.LimitReader(resp.Body, maxClientBodyBytes))
}

func mapQBitState(raw string, progress float64) ClientState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "error", "missingfiles":
		return StateFailed
	case "uploading", "stalledup", "queuedup", "checkingup", "forcedup", "pausedup", "stoppedup":
		return StateCompleted
	case "queueddl", "metadl", "allocating", "checkingdl":
		return StateQueued
	default:
		if progress >= 0.9999 {
			return StateCompleted
		}
		return StateDownloading
	}
}

func extractMagnetBTIH(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "magnet") {
		return ""
	}
	for _, xt := range u.Query()["xt"] {
		if hash, ok := strings.CutPrefix(strings.ToLower(xt), "urn:btih:"); ok && hash != "" {
			return hash
		}
	}

	return ""
}

func buildClientBaseURL(host string, port int, useSSL bool, urlBase string) (string, error) {
	h := strings.TrimSpace(host)
	if h == "" {
		return "", fmt.Errorf("%w: download client host is required", domain.ErrInvalidInput)
	}
	if strings.HasPrefix(h, "http://") || strings.HasPrefix(h, "https://") {
		if err := domain.ValidateHTTPURL(h); err != nil {
			return "", err
		}
		base := strings.TrimRight(h, "/")
		if cleanSub := strings.Trim(strings.TrimSpace(urlBase), "/"); cleanSub != "" {
			base += "/" + cleanSub
		}
		return base, nil
	}

	scheme := "http"
	if useSSL {
		scheme = "https"
	}
	authority := h
	if port > 0 {
		authority = fmt.Sprintf("%s:%d", h, port)
	}
	full := scheme + "://" + authority
	if cleanSub := strings.Trim(strings.TrimSpace(urlBase), "/"); cleanSub != "" {
		full += "/" + cleanSub
	}
	if err := domain.ValidateHTTPURL(full); err != nil {
		return "", err
	}

	return full, nil
}
