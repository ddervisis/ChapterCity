package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const sabParamMode = "mode"

// SABnzbdConfig configures a SABnzbd HTTP API client.
type SABnzbdConfig struct {
	Host           string
	Port           int
	UseSSL         bool
	URLBase        string
	APIKey         string
	Username       string
	Password       string
	Category       string
	RemotePathFrom string
	RemotePathTo   string
}

// SABnzbdClient implements ExternalClient against the SABnzbd JSON API.
type SABnzbdClient struct {
	cfg        SABnzbdConfig
	baseURL    string
	httpClient *http.Client
}

// NewSABnzbdClient constructs an SSRF-guarded local-integration SABnzbd API client.
func NewSABnzbdClient(cfg SABnzbdConfig, baseHTTP *http.Client) (*SABnzbdClient, error) {
	baseURL, err := buildClientBaseURL(cfg.Host, cfg.Port, cfg.UseSSL, cfg.URLBase)
	if err != nil {
		return nil, err
	}

	client := baseHTTP
	if client == nil {
		client = netutil.NewLocalIntegrationHTTPClient(20 * time.Second)
	}

	return &SABnzbdClient{
		cfg:        cfg,
		baseURL:    baseURL,
		httpClient: client,
	}, nil
}

// Test verifies SABnzbd connectivity and API key via `mode=version`.
func (s *SABnzbdClient) Test(ctx context.Context) error {
	var resp struct {
		Version string `json:"version"`
		Error   string `json:"error"`
	}
	if err := s.callJSON(ctx, url.Values{sabParamMode: {"version"}}, &resp); err != nil {
		return err
	}
	if resp.Error != "" {
		return fmt.Errorf("sabnzbd error: %s", resp.Error)
	}
	if strings.TrimSpace(resp.Version) == "" {
		return errors.New("sabnzbd returned empty version")
	}

	return nil
}

// Add submits an NZB URL tagged with category via `mode=addurl`.
func (s *SABnzbdClient) Add(ctx context.Context, req AddRequest) (string, error) {
	cat := strings.TrimSpace(req.Category)
	if cat == "" {
		cat = strings.TrimSpace(s.cfg.Category)
	}
	if cat == "" {
		cat = "chaptercity"
	}

	params := url.Values{
		sabParamMode: {"addurl"},
		"name":       {strings.TrimSpace(req.URL)},
		"cat":        {cat},
	}
	if strings.TrimSpace(req.Title) != "" {
		params.Set("nzbname", strings.TrimSpace(req.Title))
	}

	var resp struct {
		Status bool     `json:"status"`
		NzoIDs []string `json:"nzo_ids"`
		Error  string   `json:"error"`
	}
	if err := s.callJSON(ctx, params, &resp); err != nil {
		return "", err
	}
	if !resp.Status || resp.Error != "" {
		return "", fmt.Errorf("sabnzbd addurl failed: %s", resp.Error)
	}
	if len(resp.NzoIDs) == 0 {
		return "", errors.New("sabnzbd returned no nzo_id")
	}

	return resp.NzoIDs[0], nil
}

// List combines active `mode=queue` slots and recent `mode=history` slots filtered by category.
func (s *SABnzbdClient) List(ctx context.Context, category string) ([]Item, error) {
	cat := strings.TrimSpace(category)
	if cat == "" {
		cat = strings.TrimSpace(s.cfg.Category)
	}

	qItems, err := s.listQueue(ctx, cat)
	if err != nil {
		return nil, err
	}
	hItems, err := s.listHistory(ctx, cat)
	if err != nil {
		return nil, err
	}

	return append(qItems, hItems...), nil
}

func (s *SABnzbdClient) listQueue(ctx context.Context, cat string) ([]Item, error) {
	var resp struct {
		Queue struct {
			Slots []struct {
				NzoID      string `json:"nzo_id"`
				Filename   string `json:"filename"`
				Cat        string `json:"cat"`
				Status     string `json:"status"`
				Percentage string `json:"percentage"`
				MB         string `json:"mb"`
			} `json:"slots"`
		} `json:"queue"`
	}
	if err := s.callJSON(ctx, url.Values{sabParamMode: {"queue"}}, &resp); err != nil {
		return nil, err
	}

	var out []Item
	for _, slot := range resp.Queue.Slots {
		if cat != "" && !strings.EqualFold(slot.Cat, cat) {
			continue
		}
		pct, _ := strconv.ParseFloat(strings.TrimSpace(slot.Percentage), 64)
		mb, _ := strconv.ParseFloat(strings.TrimSpace(slot.MB), 64)
		state := StateDownloading
		if strings.EqualFold(slot.Status, "Queued") || strings.EqualFold(slot.Status, "Paused") {
			state = StateQueued
		}
		out = append(out, Item{
			ExternalID:    slot.NzoID,
			Name:          slot.Filename,
			Category:      slot.Cat,
			State:         state,
			ProgressPct:   pct,
			SizeBytes:     int64(mb * 1024 * 1024),
			StatusMessage: slot.Status,
		})
	}

	return out, nil
}

func (s *SABnzbdClient) listHistory(ctx context.Context, cat string) ([]Item, error) {
	var resp struct {
		History struct {
			Slots []struct {
				NzoID       string `json:"nzo_id"`
				Name        string `json:"name"`
				Category    string `json:"category"`
				Status      string `json:"status"`
				FailMessage string `json:"fail_message"`
				Bytes       int64  `json:"bytes"`
				Storage     string `json:"storage"`
			} `json:"slots"`
		} `json:"history"`
	}
	if err := s.callJSON(ctx, url.Values{sabParamMode: {"history"}, "limit": {"50"}}, &resp); err != nil {
		return nil, err
	}

	var out []Item
	for _, slot := range resp.History.Slots {
		if cat != "" && !strings.EqualFold(slot.Category, cat) {
			continue
		}
		state := StateCompleted
		pct := 100.0
		msg := slot.Status
		if strings.EqualFold(slot.Status, "Failed") {
			state = StateFailed
			pct = 0
			if slot.FailMessage != "" {
				msg = slot.FailMessage
			}
		}
		out = append(out, Item{
			ExternalID:    slot.NzoID,
			Name:          slot.Name,
			Category:      slot.Category,
			State:         state,
			ProgressPct:   pct,
			SizeBytes:     slot.Bytes,
			OutputPath:    MapRemotePath(slot.Storage, s.cfg.RemotePathFrom, s.cfg.RemotePathTo),
			StatusMessage: msg,
		})
	}

	return out, nil
}

// Remove deletes an NZB from SABnzbd queue and history.
func (s *SABnzbdClient) Remove(ctx context.Context, externalID string, deleteFiles bool) error {
	id := strings.TrimSpace(externalID)
	delFlag := "0"
	if deleteFiles {
		delFlag = "1"
	}

	var ignored map[string]any
	_ = s.callJSON(ctx, url.Values{sabParamMode: {"queue"}, "name": {"delete"}, "value": {id}, "del_files": {delFlag}}, &ignored)
	return s.callJSON(ctx, url.Values{sabParamMode: {"history"}, "name": {"delete"}, "value": {id}, "del_files": {delFlag}}, &ignored)
}

func (s *SABnzbdClient) callJSON(ctx context.Context, params url.Values, dst any) error {
	params.Set("output", "json")
	if strings.TrimSpace(s.cfg.APIKey) != "" {
		params.Set("apikey", strings.TrimSpace(s.cfg.APIKey))
	}

	endpoint := s.baseURL + "/api?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("build sabnzbd request: %w", indexer.RedactURLError(err))
	}
	if strings.TrimSpace(s.cfg.Username) != "" || strings.TrimSpace(s.cfg.Password) != "" {
		req.SetBasicAuth(strings.TrimSpace(s.cfg.Username), s.cfg.Password)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("sabnzbd request: %w", indexer.RedactURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxClientBodyBytes))
	if err != nil {
		return fmt.Errorf("read sabnzbd response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("sabnzbd HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("decode sabnzbd json: %w", err)
	}

	return nil
}
