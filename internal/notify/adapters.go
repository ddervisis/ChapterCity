package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	maxRespBytes  = 1 << 20 // 1 MiB cap for external notification/reader API responses
	notifyTimeout = 15 * time.Second
)

type sender interface {
	Test(ctx context.Context) error
	Send(ctx context.Context, ev Event) error
}

type adapterConfig struct {
	URL       string
	LibraryID string
	Topic     string
	Username  string
	Secret    string
}

func buildAdapter(kind ConnectionKind, cfg adapterConfig, publicHTTP, localHTTP *http.Client) (sender, error) {
	switch kind {
	case KindKomga:
		return &komgaAdapter{cfg: cfg, client: withTimeout(localHTTP, false)}, nil
	case KindKavita:
		return &kavitaAdapter{cfg: cfg, client: withTimeout(localHTTP, false)}, nil
	case KindDiscord:
		return &discordAdapter{cfg: cfg, client: withTimeout(publicHTTP, true)}, nil
	case KindNtfy:
		return &ntfyAdapter{cfg: cfg, client: withTimeout(localHTTP, false)}, nil
	case KindWebhook:
		return &webhookAdapter{cfg: cfg, client: withTimeout(localHTTP, false)}, nil
	default:
		return nil, fmt.Errorf("unsupported connection kind %q", kind)
	}
}

func withTimeout(base *http.Client, publicOnly bool) *http.Client {
	if base == nil {
		if publicOnly {
			return netutil.NewPublicHTTPClient(notifyTimeout)
		}
		return netutil.NewLocalIntegrationHTTPClient(notifyTimeout)
	}
	cloned := *base
	if cloned.Timeout == 0 || cloned.Timeout > notifyTimeout {
		cloned.Timeout = notifyTimeout
	}
	return &cloned
}

func trimBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// redactTransportError scrubs sensitive query parameters (e.g. Kavita ?apiKey=) and Discord webhook
// path tokens from *url.Error before returning or logging transport failures.
func redactTransportError(err error) error {
	var uErr *url.Error
	if !errors.As(err, &uErr) || uErr == nil {
		return err
	}
	redacted := *uErr
	redacted.URL = MaskSecretURL(uErr.URL)
	return &redacted
}

// MaskSecretURL masks query secret parameters (apiKey/token/key/password) and Discord webhook tokens.
func MaskSecretURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "REDACTED_URL"
	}
	if parsed.User != nil {
		parsed.User = url.User("REDACTED")
	}
	if q := parsed.Query(); len(q) > 0 {
		for k := range q {
			lower := strings.ToLower(k)
			if strings.Contains(lower, "key") || strings.Contains(lower, "token") || strings.Contains(lower, "pass") || strings.Contains(lower, "secret") {
				q.Set(k, "REDACTED")
			}
		}
		parsed.RawQuery = q.Encode()
	}
	// Mask Discord webhook path token: /api/webhooks/<id>/<token> -> /api/webhooks/<id>/REDACTED
	parts := strings.Split(parsed.Path, "/")
	for i := 0; i+2 < len(parts); i++ {
		if strings.EqualFold(parts[i], "webhooks") && parts[i+1] != "" && parts[i+2] != "" {
			parts[i+2] = "REDACTED"
			parsed.Path = strings.Join(parts, "/")
			break
		}
	}
	return parsed.String()
}

func doAndRead(client *http.Client, req *http.Request, serviceName string) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s request failed: %w", serviceName, redactTransportError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 160 {
			msg = msg[:160] + "…"
		}
		if msg != "" {
			return nil, fmt.Errorf("%s HTTP %d: %s", serviceName, resp.StatusCode, msg)
		}
		return nil, fmt.Errorf("%s HTTP %d", serviceName, resp.StatusCode)
	}
	return body, nil
}

// --- Komga ---

type komgaAdapter struct {
	cfg    adapterConfig
	client *http.Client
}

func (k *komgaAdapter) applyAuth(req *http.Request) {
	if k.cfg.Username != "" {
		req.SetBasicAuth(k.cfg.Username, k.cfg.Secret)
	} else if k.cfg.Secret != "" {
		req.Header.Set("X-API-Key", k.cfg.Secret)
	}
}

func (k *komgaAdapter) listLibraryIDs(ctx context.Context) ([]string, error) {
	endpoint := trimBaseURL(k.cfg.URL) + "/api/v1/libraries"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, err
	}
	k.applyAuth(req)
	req.Header.Set("Accept", "application/json")

	body, err := doAndRead(k.client, req, "komga")
	if err != nil {
		return nil, err
	}

	var libs []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &libs); err != nil {
		return nil, fmt.Errorf("komga libraries decode: %w", err)
	}
	out := make([]string, 0, len(libs))
	for _, l := range libs {
		if l.ID != "" {
			out = append(out, l.ID)
		}
	}
	return out, nil
}

func (k *komgaAdapter) Test(ctx context.Context) error {
	_, err := k.listLibraryIDs(ctx)
	return err
}

func (k *komgaAdapter) Send(ctx context.Context, ev Event) error {
	if ev.Kind != EventImport && ev.Kind != EventUpgrade && ev.Kind != EventTest {
		return nil
	}
	var ids []string
	if libID := strings.TrimSpace(k.cfg.LibraryID); libID != "" {
		ids = []string{libID}
	} else {
		var err error
		ids, err = k.listLibraryIDs(ctx)
		if err != nil {
			return err
		}
	}
	for _, id := range ids {
		endpoint := fmt.Sprintf("%s/api/v1/libraries/%s/scan", trimBaseURL(k.cfg.URL), url.PathEscape(id))
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, http.NoBody)
		if err != nil {
			return err
		}
		k.applyAuth(req)
		if _, err := doAndRead(k.client, req, "komga scan"); err != nil {
			return err
		}
	}
	return nil
}

// --- Kavita ---

type kavitaAdapter struct {
	cfg    adapterConfig
	client *http.Client
}

func (k *kavitaAdapter) authenticate(ctx context.Context) (string, error) {
	if strings.TrimSpace(k.cfg.Secret) == "" {
		return "", errors.New("kavita API key is required")
	}
	endpoint := fmt.Sprintf("%s/api/Plugin/authenticate?apiKey=%s&pluginName=ChapterCity",
		trimBaseURL(k.cfg.URL),
		url.QueryEscape(k.cfg.Secret),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, http.NoBody)
	if err != nil {
		return "", redactTransportError(err)
	}
	req.Header.Set("Accept", "application/json")
	body, err := doAndRead(k.client, req, "kavita auth")
	if err != nil {
		return "", err
	}
	var authResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &authResp); err != nil || strings.TrimSpace(authResp.Token) == "" {
		return "", errors.New("kavita authenticate returned empty token")
	}
	return authResp.Token, nil
}

func (k *kavitaAdapter) Test(ctx context.Context) error {
	token, err := k.authenticate(ctx)
	if err != nil {
		return err
	}
	endpoint := trimBaseURL(k.cfg.URL) + "/api/Library/libraries"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	_, err = doAndRead(k.client, req, "kavita libraries")
	return err
}

func (k *kavitaAdapter) Send(ctx context.Context, ev Event) error {
	if ev.Kind != EventImport && ev.Kind != EventUpgrade && ev.Kind != EventTest {
		return nil
	}
	token, err := k.authenticate(ctx)
	if err != nil {
		return err
	}
	endpoint := trimBaseURL(k.cfg.URL) + "/api/Library/scan-all"
	if libID := strings.TrimSpace(k.cfg.LibraryID); libID != "" {
		endpoint = fmt.Sprintf("%s/api/Library/scan?libraryId=%s", trimBaseURL(k.cfg.URL), url.QueryEscape(libID))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	_, err = doAndRead(k.client, req, "kavita scan")
	return err
}

// --- Discord ---

type discordAdapter struct {
	cfg    adapterConfig
	client *http.Client
}

func (d *discordAdapter) Test(ctx context.Context) error {
	return d.Send(ctx, Event{
		Kind:       EventTest,
		Message:    "Test notification from Chapter City.",
		OccurredAt: time.Now().UTC(),
	})
}

func (d *discordAdapter) Send(ctx context.Context, ev Event) error {
	type embedField struct {
		Name   string `json:"name"`
		Value  string `json:"value"`
		Inline bool   `json:"inline"`
	}
	var fields []embedField
	if ev.SeriesTitle != "" {
		fields = append(fields, embedField{Name: "Series", Value: ev.SeriesTitle, Inline: true})
	}
	if ev.QualityLabel != "" {
		fields = append(fields, embedField{Name: "Quality", Value: ev.QualityLabel, Inline: true})
	}
	if ev.ReleaseTitle != "" {
		fields = append(fields, embedField{Name: "Release", Value: ev.ReleaseTitle, Inline: false})
	}

	payload := map[string]any{
		"username": "Chapter City",
		"embeds": []map[string]any{{
			"title":       eventTitle(ev),
			"description": ev.Message,
			"color":       discordColor(ev.Kind),
			"fields":      fields,
			"timestamp":   eventTimestamp(ev).Format(time.RFC3339),
		}},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(d.cfg.URL), bytes.NewReader(raw))
	if err != nil {
		return redactTransportError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	_, err = doAndRead(d.client, req, "discord")
	return err
}

func discordColor(kind EventKind) int {
	switch kind {
	case EventImport, EventUpgrade:
		return 0x57B87D
	case EventGrab:
		return 0x6D68E8
	case EventHealthIssue:
		return 0xE05263
	case EventTest:
		return 0xF5C84B
	default:
		return 0xF5C84B
	}
}

// --- Ntfy ---

type ntfyAdapter struct {
	cfg    adapterConfig
	client *http.Client
}

func (n *ntfyAdapter) Test(ctx context.Context) error {
	return n.Send(ctx, Event{
		Kind:       EventTest,
		Message:    "Test notification from Chapter City.",
		OccurredAt: time.Now().UTC(),
	})
}

func (n *ntfyAdapter) Send(ctx context.Context, ev Event) error {
	endpoint := trimBaseURL(n.cfg.URL)
	if topic := strings.Trim(strings.TrimSpace(n.cfg.Topic), "/"); topic != "" {
		endpoint = endpoint + "/" + url.PathEscape(topic)
	}
	bodyText := ev.Message
	if ev.ReleaseTitle != "" {
		bodyText = fmt.Sprintf("%s\n%s", ev.Message, ev.ReleaseTitle)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(bodyText))
	if err != nil {
		return err
	}
	req.Header.Set("Title", eventTitle(ev))
	req.Header.Set("Tags", ntfyTags(ev.Kind))
	if n.cfg.Username != "" {
		req.SetBasicAuth(n.cfg.Username, n.cfg.Secret)
	} else if n.cfg.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+n.cfg.Secret)
	}

	_, err = doAndRead(n.client, req, "ntfy")
	return err
}

func ntfyTags(kind EventKind) string {
	switch kind {
	case EventImport, EventUpgrade:
		return "books,white_check_mark"
	case EventGrab:
		return "books,arrow_down"
	case EventHealthIssue:
		return "warning"
	case EventTest:
		return "books"
	default:
		return "books"
	}
}

// --- Generic JSON Webhook ---

type webhookAdapter struct {
	cfg    adapterConfig
	client *http.Client
}

func (w *webhookAdapter) Test(ctx context.Context) error {
	return w.Send(ctx, Event{
		Kind:       EventTest,
		Message:    "Test webhook from Chapter City.",
		OccurredAt: time.Now().UTC(),
	})
}

func (w *webhookAdapter) Send(ctx context.Context, ev Event) error {
	ev.OccurredAt = eventTimestamp(ev)
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(w.cfg.URL), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if w.cfg.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+w.cfg.Secret)
	}
	_, err = doAndRead(w.client, req, "webhook")
	return err
}

func eventTitle(ev Event) string {
	prefix := "Chapter City"
	switch ev.Kind {
	case EventGrab:
		prefix = "Grabbed"
	case EventImport:
		prefix = "Imported"
	case EventUpgrade:
		prefix = "Upgraded"
	case EventHealthIssue:
		prefix = "Health Issue"
	case EventTest:
		prefix = "Chapter City Test"
	}
	if ev.SeriesTitle != "" {
		return prefix + " — " + ev.SeriesTitle
	}
	return prefix
}

func eventTimestamp(ev Event) time.Time {
	if ev.OccurredAt.IsZero() {
		return time.Now().UTC()
	}
	return ev.OccurredAt.UTC()
}
