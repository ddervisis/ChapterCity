package indexer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	cdpDefaultTimeout  = 45 * time.Second
	cdpMaxWaitMS       = 15000
	cdpWarmTabIdleTTL  = 3 * time.Minute
	cdpMaxEvalBytes    = MaxHTTPResponseBytes
	cdpScrollAllScript = `(async () => {
		const step = Math.max(window.innerHeight || 800, 600);
		for (let i = 0; i < 60; i++) {
			window.scrollBy(0, step);
			await new Promise(r => setTimeout(r, 120));
			if (window.scrollY + window.innerHeight >= document.body.scrollHeight - 4) break;
		}
		await new Promise(r => setTimeout(r, 300));
		return document.documentElement.outerHTML;
	})()`
)

// CDPClient talks to an external headless Chromium DevTools Protocol endpoint
// (e.g. chromedp/headless-shell at http://browser:9222) over local-integration HTTP + WebSocket.
type CDPClient struct {
	Endpoint            string
	HTTPClient          *http.Client
	CallTimeout         time.Duration // Optional per-call timeout cap (defaults to cdpDefaultTimeout).
	AllowPrivateTargets bool          // Test-only override; production always enforces netutil.ValidatePublicURL.
}

type cdpTargetInfo struct {
	ID                   string `json:"id"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type cdpVersionInfo struct {
	Browser string `json:"Browser"`
}

type cdpRPCRequest struct {
	ID     int64          `json:"id"`
	Method string         `json:"method"`
	Params map[string]any `json:"params,omitempty"`
}

type cdpRPCMessage struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type cdpEvalResult struct {
	Result struct {
		Type  string `json:"type"`
		Value any    `json:"value"`
	} `json:"result"`
	ExceptionDetails *struct {
		Text      string `json:"text"`
		Exception *struct {
			Description string `json:"description"`
		} `json:"exception"`
	} `json:"exceptionDetails"`
}

// Ping checks whether the configured headless browser endpoint responds on /json/version.
func (c *CDPClient) Ping(ctx context.Context) error {
	if c == nil || strings.TrimSpace(c.Endpoint) == "" {
		return errors.New("headless browser URL is not configured")
	}
	client := c.httpClient(10 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseEndpoint()+"/json/version", nil)
	if err != nil {
		return err
	}
	req.Host = "localhost"
	resp, err := client.Do(req)
	if err != nil {
		return sanitizeProxyError("headless browser", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("headless browser returned HTTP %d", resp.StatusCode)
	}
	var ver cdpVersionInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ver); err != nil {
		return fmt.Errorf("decode headless browser version: %w", err)
	}
	if strings.TrimSpace(ver.Browser) == "" {
		return errors.New("headless browser did not return a version")
	}
	return nil
}

// FetchHTML navigates a fresh browser tab to targetURL, waits for load + waitMS, optionally scrolls the full page,
// and returns document.documentElement.outerHTML.
func (c *CDPClient) FetchHTML(ctx context.Context, targetURL string, waitMS int, scrollAll bool) ([]byte, error) {
	if c == nil || strings.TrimSpace(c.Endpoint) == "" {
		return nil, errors.New("headless browser URL is not configured")
	}
	if !c.AllowPrivateTargets {
		if err := netutil.ValidatePublicURL(ctx, targetURL); err != nil {
			return nil, err
		}
	}
	callCtx, cancel := clampDeadline(ctx, c.callTimeout())
	defer cancel()

	tab, err := c.openTab(callCtx)
	if err != nil {
		return nil, err
	}
	defer c.closeTab(tab.id)

	if err := tab.navigateAndWait(callCtx, targetURL, clampWaitMS(waitMS)); err != nil {
		return nil, err
	}

	expr := "document.documentElement.outerHTML"
	awaitPromise := false
	if scrollAll {
		expr = cdpScrollAllScript
		awaitPromise = true
	}

	out, err := tab.evaluateString(callCtx, expr, awaitPromise)
	if err != nil {
		return nil, err
	}
	return []byte(out), nil
}

// EvalJSON runs an async/sync JS snippet inside a warm browser tab loaded on baseURL and returns its string/JSON result.
func (c *CDPClient) EvalJSON(ctx context.Context, baseURL, script string, waitMS int) ([]byte, error) {
	if c == nil || strings.TrimSpace(c.Endpoint) == "" {
		return nil, errors.New("headless browser URL is not configured")
	}
	if !c.AllowPrivateTargets {
		if err := netutil.ValidatePublicURL(ctx, baseURL); err != nil {
			return nil, err
		}
	}
	callCtx, cancel := clampDeadline(ctx, c.callTimeout())
	defer cancel()

	originKey := c.baseEndpoint() + "|" + extractOrigin(baseURL)
	slot := globalCDPPool.acquire(originKey)
	slot.mu.Lock()
	defer slot.mu.Unlock()

	if slot.tab != nil && time.Since(slot.lastUsed) > cdpWarmTabIdleTTL {
		c.closeTab(slot.tab.id)
		_ = slot.tab.closeConn()
		slot.tab = nil
	}

	out, err := c.evalOnSlot(callCtx, slot, baseURL, script, waitMS)
	if err != nil && slot.tab != nil {
		// Always discard the poisoned warm tab; only retry on a fresh tab when the call context
		// is still alive and attempt 1 did not time out (so the real error is never overwritten).
		c.closeTab(slot.tab.id)
		_ = slot.tab.closeConn()
		slot.tab = nil
		if callCtx.Err() == nil && !isCDPTimeoutError(err) {
			out, err = c.evalOnSlot(callCtx, slot, baseURL, script, waitMS)
		}
	}
	if err != nil {
		return nil, err
	}

	slot.lastUsed = time.Now()
	return []byte(out), nil
}

func (c *CDPClient) evalOnSlot(ctx context.Context, slot *cdpWarmSlot, baseURL, script string, waitMS int) (string, error) {
	if slot.tab == nil {
		tab, err := c.openTab(ctx)
		if err != nil {
			return "", err
		}
		if err := tab.navigateAndWait(ctx, baseURL, clampWaitMS(waitMS)); err != nil {
			c.closeTab(tab.id)
			_ = tab.closeConn()
			return "", err
		}
		slot.tab = tab
	}

	return slot.tab.evaluateString(ctx, script, true)
}

func (c *CDPClient) baseEndpoint() string {
	return strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
}

func (c *CDPClient) httpClient(timeout time.Duration) *http.Client {
	if c.HTTPClient != nil {
		cloned := *c.HTTPClient
		if cloned.Timeout < timeout {
			cloned.Timeout = timeout
		}
		return &cloned
	}
	return netutil.NewLocalIntegrationHTTPClient(timeout)
}

func (c *CDPClient) openTab(ctx context.Context) (*cdpTabConn, error) {
	target, err := c.createTarget(ctx)
	if err != nil {
		return nil, err
	}
	wsURL, err := rewriteCDPWebSocketURL(c.baseEndpoint(), target.WebSocketDebuggerURL)
	if err != nil {
		c.closeTab(target.ID)
		return nil, err
	}

	conn, err := dialCDPWebSocket(ctx, wsURL)
	if err != nil {
		c.closeTab(target.ID)
		return nil, sanitizeProxyError("dial headless browser websocket", err)
	}
	tab := &cdpTabConn{id: target.ID, ws: conn}
	if _, err := tab.call(ctx, "Page.enable", nil); err != nil {
		_ = tab.closeConn()
		c.closeTab(target.ID)
		return nil, err
	}
	return tab, nil
}

func (c *CDPClient) createTarget(ctx context.Context) (cdpTargetInfo, error) {
	client := c.httpClient(15 * time.Second)
	endpoint := c.baseEndpoint() + "/json/new?about:blank"

	for _, method := range []string{http.MethodPut, http.MethodGet} {
		req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
		if err != nil {
			return cdpTargetInfo{}, err
		}
		req.Host = "localhost"
		resp, err := client.Do(req)
		if err != nil {
			return cdpTargetInfo{}, sanitizeProxyError("headless browser create tab", err)
		}
		if resp.StatusCode == http.StatusMethodNotAllowed && method == http.MethodPut {
			_ = resp.Body.Close()
			continue
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return cdpTargetInfo{}, fmt.Errorf("CDP create tab returned HTTP %d", resp.StatusCode)
		}
		var info cdpTargetInfo
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
			return cdpTargetInfo{}, fmt.Errorf("decode CDP target: %w", err)
		}
		if info.ID == "" || info.WebSocketDebuggerURL == "" {
			return cdpTargetInfo{}, errors.New("CDP create tab returned empty target info")
		}
		return info, nil
	}

	return cdpTargetInfo{}, errors.New("CDP create tab failed")
}

func (c *CDPClient) closeTab(tabID string) {
	if tabID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseEndpoint()+"/json/close/"+url.PathEscape(tabID), nil)
	if err != nil {
		return
	}
	req.Host = "localhost"
	resp, err := c.httpClient(5 * time.Second).Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func rewriteCDPWebSocketURL(baseEndpoint, rawWS string) (string, error) {
	baseU, err := url.Parse(baseEndpoint)
	if err != nil {
		return "", err
	}
	wsU, err := url.Parse(rawWS)
	if err != nil {
		return "", err
	}
	if baseU.Scheme == "https" {
		wsU.Scheme = "wss"
	} else {
		wsU.Scheme = "ws"
	}
	wsU.Host = baseU.Host
	return wsU.String(), nil
}

type cdpTabConn struct {
	id    string
	ws    *cdpWSConn
	seqID atomic.Int64
}

func (t *cdpTabConn) closeConn() error {
	if t == nil || t.ws == nil {
		return nil
	}
	return t.ws.Close()
}

func (t *cdpTabConn) call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	id := t.seqID.Add(1)
	if dl, ok := ctx.Deadline(); ok {
		_ = t.ws.SetDeadline(dl)
	}
	if err := t.ws.SendJSON(cdpRPCRequest{ID: id, Method: method, Params: params}); err != nil {
		return nil, sanitizeProxyError("CDP send "+method, err)
	}
	for {
		var msg cdpRPCMessage
		if err := t.ws.RecvJSON(&msg); err != nil {
			return nil, sanitizeProxyError("CDP recv "+method, err)
		}
		if msg.ID != id {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("CDP %s error %d: %s", method, msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	}
}

func (t *cdpTabConn) navigateAndWait(ctx context.Context, targetURL string, waitMS int) error {
	id := t.seqID.Add(1)
	if dl, ok := ctx.Deadline(); ok {
		_ = t.ws.SetDeadline(dl)
	}
	if err := t.ws.SendJSON(cdpRPCRequest{
		ID:     id,
		Method: "Page.navigate",
		Params: map[string]any{"url": targetURL},
	}); err != nil {
		return sanitizeProxyError("CDP Page.navigate", err)
	}

	gotResp := false
	gotLoad := false
	for !gotResp || !gotLoad {
		var msg cdpRPCMessage
		if err := t.ws.RecvJSON(&msg); err != nil {
			return sanitizeProxyError("CDP wait load", err)
		}
		if msg.ID == id {
			if msg.Error != nil {
				return fmt.Errorf("CDP Page.navigate error: %s", msg.Error.Message)
			}
			gotResp = true
		}
		if msg.Method == "Page.loadEventFired" {
			gotLoad = true
		}
	}

	if waitMS > 0 {
		timer := time.NewTimer(time.Duration(waitMS) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

func (t *cdpTabConn) evaluateString(ctx context.Context, expr string, awaitPromise bool) (string, error) {
	raw, err := t.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"awaitPromise":  awaitPromise,
		"returnByValue": true,
	})
	if err != nil {
		return "", err
	}
	var res cdpEvalResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("decode CDP eval: %w", err)
	}
	if res.ExceptionDetails != nil {
		detail := res.ExceptionDetails.Text
		if res.ExceptionDetails.Exception != nil && res.ExceptionDetails.Exception.Description != "" {
			detail = res.ExceptionDetails.Exception.Description
		}
		return "", fmt.Errorf("CDP script error: %s", trimJSErrorDetail(detail))
	}
	if s, ok := res.Result.Value.(string); ok {
		return s, nil
	}
	encoded, err := json.Marshal(res.Result.Value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

type cdpWarmSlot struct {
	mu       sync.Mutex
	tab      *cdpTabConn
	lastUsed time.Time
}

type cdpTabPool struct {
	mu    sync.Mutex
	slots map[string]*cdpWarmSlot
}

var globalCDPPool = &cdpTabPool{
	slots: make(map[string]*cdpWarmSlot),
}

func (p *cdpTabPool) acquire(key string) *cdpWarmSlot {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.slots[key]; ok {
		return s
	}
	s := &cdpWarmSlot{}
	p.slots[key] = s
	return s
}

func (c *CDPClient) callTimeout() time.Duration {
	if c != nil && c.CallTimeout > 0 {
		return c.CallTimeout
	}
	return cdpDefaultTimeout
}

func clampDeadline(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if limit <= 0 {
		limit = cdpDefaultTimeout
	}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= limit {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, limit)
}

func isCDPTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func trimJSErrorDetail(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if idx := strings.Index(s, " at "); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	const maxLen = 240
	runes := []rune(s)
	if len(runes) > maxLen {
		return string(runes[:maxLen-1]) + "…"
	}
	return s
}

func clampWaitMS(ms int) int {
	if ms < 0 {
		return 0
	}
	if ms > cdpMaxWaitMS {
		return cdpMaxWaitMS
	}
	return ms
}

func extractOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimSpace(raw)
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}
