package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ddervisis/ChapterCity/internal/netutil"
)

type screenshotTask struct {
	name    string
	url     string
	waitJS  string
	afterJS string
	readyJS string
}

type cdpScreenshotClient struct {
	endpoint string
	http     *http.Client
	dialer   *net.Dialer
}

func newCDPScreenshotClient(endpoint string) *cdpScreenshotClient {
	return &cdpScreenshotClient{
		endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		http:     netutil.NewLocalIntegrationHTTPClient(15 * time.Second),
		dialer:   netutil.NewLocalIntegrationDialer(),
	}
}

func (c *cdpScreenshotClient) capture(ctx context.Context, baseURL string, task screenshotTask) ([]byte, error) {
	tab, err := c.openTab(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = tab.closeConn()
		c.closeTab(tab.id)
	}()

	if err := tab.prepareLightViewport(ctx, baseURL); err != nil {
		return nil, err
	}
	if err := tab.loadTask(ctx, task); err != nil {
		return nil, err
	}

	raw, err := tab.call(ctx, "Page.captureScreenshot", map[string]any{
		"format":  "jpeg",
		"quality": 92,
	})
	if err != nil {
		return nil, fmt.Errorf("captureScreenshot: %w", err)
	}
	var out struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(out.Data)
}

func (t *cdpTab) prepareLightViewport(ctx context.Context, baseURL string) error {
	if _, err := t.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             viewportWidth,
		"height":            viewportHeight,
		"deviceScaleFactor": 1.5,
		"mobile":            false,
	}); err != nil {
		return fmt.Errorf("set viewport: %w", err)
	}
	if _, err := t.call(ctx, "Network.enable", nil); err != nil {
		return fmt.Errorf("enable network: %w", err)
	}
	if _, err := t.call(ctx, "Network.setCookie", map[string]any{
		"name":  "chaptercity_theme",
		"value": "light",
		"url":   baseURL,
	}); err != nil {
		return fmt.Errorf("set light theme cookie: %w", err)
	}
	return nil
}

func (t *cdpTab) loadTask(ctx context.Context, task screenshotTask) error {
	if err := t.navigateAndWait(ctx, task.url); err != nil {
		return err
	}
	if err := t.waitForFontsAndImages(ctx); err != nil {
		return err
	}
	if task.waitJS != "" {
		if err := t.waitUntil(ctx, task.waitJS, 10*time.Second); err != nil {
			return fmt.Errorf("waitJS failed: %w", err)
		}
	}
	if task.afterJS != "" {
		if _, err := t.evalBool(ctx, task.afterJS); err != nil {
			return fmt.Errorf("afterJS failed: %w", err)
		}
	}
	if task.readyJS != "" {
		if err := t.waitUntil(ctx, task.readyJS, 15*time.Second); err != nil {
			return fmt.Errorf("readyJS failed: %w", err)
		}
	}
	return nil
}

type cdpTab struct {
	id    string
	conn  net.Conn
	br    *bufio.Reader
	seqID atomic.Int64
}

func (c *cdpScreenshotClient) openTab(ctx context.Context) (*cdpTab, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.endpoint+"/json/new?about:blank", nil)
	if err != nil {
		return nil, err
	}
	req.Host = "localhost"
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("create tab: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("create tab HTTP %d", resp.StatusCode)
	}

	var info struct {
		ID                   string `json:"id"`
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return nil, err
	}

	wsURL, err := rewriteWSURL(c.endpoint, info.WebSocketDebuggerURL)
	if err != nil {
		c.closeTab(info.ID)
		return nil, err
	}
	conn, br, err := c.dialWS(ctx, wsURL)
	if err != nil {
		c.closeTab(info.ID)
		return nil, err
	}
	tab := &cdpTab{id: info.ID, conn: conn, br: br}
	if _, err := tab.call(ctx, "Page.enable", nil); err != nil {
		_ = tab.closeConn()
		c.closeTab(info.ID)
		return nil, err
	}
	return tab, nil
}

func (c *cdpScreenshotClient) closeTab(tabID string) {
	if tabID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/json/close/"+url.PathEscape(tabID), nil)
	if err != nil {
		return
	}
	req.Host = "localhost"
	resp, err := c.http.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func rewriteWSURL(baseEndpoint, rawWS string) (string, error) {
	bu, err := url.Parse(baseEndpoint)
	if err != nil {
		return "", err
	}
	wu, err := url.Parse(rawWS)
	if err != nil {
		return "", err
	}
	wu.Scheme = "ws"
	wu.Host = bu.Host
	return wu.String(), nil
}

func (c *cdpScreenshotClient) dialWS(ctx context.Context, rawURL string) (net.Conn, *bufio.Reader, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, err
	}
	conn, err := c.dialer.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, nil, err
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	key := base64.StdEncoding.EncodeToString(nonce[:])
	reqText := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		u.RequestURI(), key)
	if _, err := io.WriteString(conn, reqText); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	br := bufio.NewReaderSize(conn, 64*1024)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("websocket upgrade read: %w", err)
	}
	if !strings.Contains(statusLine, " 101 ") {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("websocket upgrade failed: %q", strings.TrimSpace(statusLine))
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			return nil, nil, err
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	return conn, br, nil
}

func (t *cdpTab) closeConn() error {
	if t.conn == nil {
		return nil
	}
	return t.conn.Close()
}

func (t *cdpTab) sendJSON(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeWSFrame(t.conn, 0x1, payload)
}

func (t *cdpTab) recvJSON(dst any) error {
	for {
		op, payload, err := readWSFrame(t.br)
		if err != nil {
			return err
		}
		switch op {
		case 0x1:
			return json.Unmarshal(payload, dst)
		case 0x9: // ping -> pong
			_ = writeWSFrame(t.conn, 0xA, payload)
		case 0x8:
			return io.EOF
		}
	}
}

func (t *cdpTab) call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	id := t.seqID.Add(1)
	if dl, ok := ctx.Deadline(); ok {
		_ = t.conn.SetDeadline(dl)
	}
	if err := t.sendJSON(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		var msg struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := t.recvJSON(&msg); err != nil {
			return nil, err
		}
		if msg.ID != id {
			continue
		}
		if msg.Error != nil {
			return nil, errors.New(msg.Error.Message)
		}
		return msg.Result, nil
	}
}

func (t *cdpTab) navigateAndWait(ctx context.Context, targetURL string) error {
	id := t.seqID.Add(1)
	if dl, ok := ctx.Deadline(); ok {
		_ = t.conn.SetDeadline(dl)
	}
	if err := t.sendJSON(map[string]any{
		"id":     id,
		"method": "Page.navigate",
		"params": map[string]any{"url": targetURL},
	}); err != nil {
		return err
	}
	gotResp, gotLoad := false, false
	for !gotResp || !gotLoad {
		var msg struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		if err := t.recvJSON(&msg); err != nil {
			return err
		}
		if msg.ID == id {
			gotResp = true
		}
		if msg.Method == "Page.loadEventFired" {
			gotLoad = true
		}
	}
	return nil
}

func (t *cdpTab) waitForFontsAndImages(ctx context.Context) error {
	script := `(async () => {
		if (document.fonts && document.fonts.ready) { await document.fonts.ready; }
		const imgs = Array.from(document.images);
		await Promise.all(imgs.map(img => img.complete ? Promise.resolve() : new Promise(r => { img.onload = r; img.onerror = r; })));
		return true;
	})()`
	_, err := t.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    script,
		"awaitPromise":  true,
		"returnByValue": true,
	})
	return err
}

func (t *cdpTab) evalBool(ctx context.Context, expr string) (bool, error) {
	raw, err := t.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"awaitPromise":  true,
		"returnByValue": true,
	})
	if err != nil {
		return false, err
	}
	var res struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return false, err
	}
	b, _ := res.Result.Value.(bool)
	return b, nil
}

func (t *cdpTab) waitUntil(ctx context.Context, expr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ok, err := t.evalBool(ctx, expr)
		if err == nil && ok {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", expr)
}

func writeWSFrame(w io.Writer, opcode byte, payload []byte) error {
	var header [14]byte
	header[0] = 0x80 | opcode
	n := len(payload)
	idx := 2
	switch {
	case n < 126:
		header[1] = 0x80 | byte(n)
	case n <= 65535:
		header[1] = 0x80 | 126
		binary.BigEndian.PutUint16(header[2:4], uint16(n))
		idx = 4
	default:
		header[1] = 0x80 | 127
		binary.BigEndian.PutUint64(header[2:10], uint64(n))
		idx = 10
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	copy(header[idx:idx+4], mask[:])
	idx += 4

	masked := make([]byte, n)
	for i := range n {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := w.Write(header[:idx]); err != nil {
		return err
	}
	_, err := w.Write(masked)
	return err
}

func readWSFrame(r *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode := hdr[0] & 0x0f
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return opcode, payload, nil
}
