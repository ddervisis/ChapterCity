package indexer_test

import (
	"bufio"
	"context"
	"crypto/sha1" //nolint:gosec // RFC 6455 §1.3 WebSocket handshake requires SHA-1.
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ddervisis/ChapterCity/internal/indexer"
)

const cdpResultKey = "result"

func newMockCDPServer(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/json/version":
			_ = json.NewEncoder(w).Encode(map[string]string{"Browser": "HeadlessChrome/130.0"})
		case r.URL.Path == "/json/new":
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/page/tab1"
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "tab1", "webSocketDebuggerUrl": wsURL})
		case strings.HasPrefix(r.URL.Path, "/json/close/"):
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/devtools/page/tab1":
			serveMockCDPWebSocket(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func serveMockCDPWebSocket(w http.ResponseWriter, r *http.Request) {
	serveCustomMockCDPWebSocket(w, r, handleMockCDPMethod)
}

func handleMockCDPMethod(w *bufio.Writer, id int64, method string, params map[string]any) {
	switch method {
	case "Page.enable":
		writeMockWSJSON(w, map[string]any{"id": id, cdpResultKey: map[string]any{}})
	case "Page.navigate":
		writeMockWSJSON(w, map[string]any{"id": id, cdpResultKey: map[string]any{"frameId": "f1"}})
		writeMockWSJSON(w, map[string]any{"method": "Page.loadEventFired", "params": map[string]any{}})
	case "Runtime.evaluate":
		expr, _ := params["expression"].(string)
		val := `{"items":[{"title":"Starlight Almanac"}]}`
		if strings.Contains(expr, "outerHTML") {
			val = `<html><body><div class="ok">Rendered</div></body></html>`
		}
		writeMockWSJSON(w, map[string]any{
			"id": id,
			cdpResultKey: map[string]any{
				cdpResultKey: map[string]any{"type": "string", "value": val},
			},
		})
	}
}

func readMockWSFrame(r *bufio.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(hdr[1] & 0x7F)
	if n == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil, err
		}
		n = int(binary.BigEndian.Uint16(ext[:]))
	}
	var mask [4]byte
	if hdr[1]&0x80 != 0 {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return nil, err
		}
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	if hdr[1]&0x80 != 0 {
		for i := range buf {
			buf[i] ^= mask[i&3]
		}
	}
	return buf, nil
}

func writeMockWSJSON(w *bufio.Writer, v any) {
	data, _ := json.Marshal(v)
	_ = w.WriteByte(0x81)
	switch n := len(data); {
	case n < 126:
		_ = w.WriteByte(byte(n))
	case n <= 65535:
		_ = w.WriteByte(126)
		var ext [2]byte
		binary.BigEndian.PutUint16(ext[:], uint16(n))
		_, _ = w.Write(ext[:])
	}
	_, _ = w.Write(data)
	_ = w.Flush()
}

func TestCDPClientPingFetchHTMLAndEvalJSON(t *testing.T) {
	t.Parallel()

	srv := newMockCDPServer(t)
	cdp := &indexer.CDPClient{
		Endpoint:            srv.URL,
		HTTPClient:          srv.Client(),
		AllowPrivateTargets: true,
	}
	if err := cdp.Ping(t.Context()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	html, err := cdp.FetchHTML(t.Context(), "https://example.test/page", 0, false)
	if err != nil || !strings.Contains(string(html), "Rendered") {
		t.Fatalf("FetchHTML = %q, err=%v", string(html), err)
	}
	out, err := cdp.EvalJSON(t.Context(), "https://example.test", `(() => JSON.stringify({items:[]}))()`, 0)
	if err != nil || !strings.Contains(string(out), "Starlight Almanac") {
		t.Fatalf("EvalJSON = %q, err=%v", string(out), err)
	}

	// Production SSRF guard inside CDPClient and FlareSolverrClient blocks private targets directly.
	strictCDP := &indexer.CDPClient{Endpoint: srv.URL, HTTPClient: srv.Client()}
	if _, err := strictCDP.FetchHTML(t.Context(), "http://127.0.0.1/secret", 0, false); err == nil {
		t.Fatal("expected strict CDPClient.FetchHTML to block loopback target")
	}
	if _, err := strictCDP.EvalJSON(t.Context(), "http://169.254.169.254/", "1", 0); err == nil {
		t.Fatal("expected strict CDPClient.EvalJSON to block metadata target")
	}
	strictFlare := &indexer.FlareSolverrClient{Endpoint: srv.URL, HTTPClient: srv.Client()}
	if _, err := strictFlare.FetchHTMLWithWait(t.Context(), "http://127.0.0.1/secret", 0); err == nil {
		t.Fatal("expected strict FlareSolverrClient to block loopback target")
	}
}

func TestCDPClientSkipsRetryOnTimeoutClampsDeadlineAndRedactsErrors(t *testing.T) {
	t.Parallel()

	var createCalls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/json/new":
			createCalls.Add(1)
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/page/stall"
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "stall", "webSocketDebuggerUrl": wsURL})
		case strings.HasPrefix(r.URL.Path, "/json/close/"):
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/devtools/page/stall":
			serveCustomMockCDPWebSocket(w, r, func(rw *bufio.Writer, id int64, method string, _ map[string]any) {
				switch method {
				case "Page.enable":
					writeMockWSJSON(rw, map[string]any{"id": id, cdpResultKey: map[string]any{}})
				case "Page.navigate":
					writeMockWSJSON(rw, map[string]any{"id": id, cdpResultKey: map[string]any{"frameId": "f1"}})
					writeMockWSJSON(rw, map[string]any{"method": "Page.loadEventFired", "params": map[string]any{}})
				case "Runtime.evaluate":
					// Intentionally stall beyond CallTimeout to simulate a hanging script.
					time.Sleep(500 * time.Millisecond)
				}
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	// Parent context has a generous 10s deadline; CallTimeout must clamp it to 150ms.
	parentCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	cdp := &indexer.CDPClient{
		Endpoint:            srv.URL,
		HTTPClient:          srv.Client(),
		CallTimeout:         150 * time.Millisecond,
		AllowPrivateTargets: true,
	}

	start := time.Now()
	_, err := cdp.EvalJSON(parentCtx, "https://timeout-regression.example", `new Promise(() => {})`, 0)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error from stalled EvalJSON")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected CallTimeout to clamp 10s parent context, took %v", elapsed)
	}
	if got := createCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 /json/new call (no retry after timeout), got %d", got)
	}
	if !strings.Contains(err.Error(), "CDP recv Runtime.evaluate") {
		t.Fatalf("expected preserved attempt-1 eval error, got %q", err.Error())
	}
	hostPort := strings.TrimPrefix(srv.URL, "http://")
	if strings.Contains(err.Error(), hostPort) || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("CDP error leaked internal endpoint %q: %q", hostPort, err.Error())
	}
}

func TestCDPClientTrimsJSStackTrace(t *testing.T) {
	t.Parallel()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/json/new":
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/page/errtab"
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "errtab", "webSocketDebuggerUrl": wsURL})
		case strings.HasPrefix(r.URL.Path, "/json/close/"):
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/devtools/page/errtab":
			serveCustomMockCDPWebSocket(w, r, func(rw *bufio.Writer, id int64, method string, _ map[string]any) {
				switch method {
				case "Page.enable":
					writeMockWSJSON(rw, map[string]any{"id": id, cdpResultKey: map[string]any{}})
				case "Page.navigate":
					writeMockWSJSON(rw, map[string]any{"id": id, cdpResultKey: map[string]any{"frameId": "f1"}})
					writeMockWSJSON(rw, map[string]any{"method": "Page.loadEventFired", "params": map[string]any{}})
				case "Runtime.evaluate":
					writeMockWSJSON(rw, map[string]any{
						"id": id,
						cdpResultKey: map[string]any{
							"exceptionDetails": map[string]any{
								"text": "Uncaught (in promise)",
								"exception": map[string]any{
									"description": "Error: Upstream WAF captcha cooldown (HTTP 403)\n    at fetchPage (<anonymous>:43:15)\n    at async <anonymous>:48:17",
								},
							},
						},
					})
				}
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	cdp := &indexer.CDPClient{
		Endpoint:            srv.URL,
		HTTPClient:          srv.Client(),
		AllowPrivateTargets: true,
	}
	_, err := cdp.EvalJSON(t.Context(), "https://stack-regression.example", `throw new Error("boom")`, 0)
	if err == nil {
		t.Fatal("expected JS exception error")
	}
	if !strings.Contains(err.Error(), "Error: Upstream WAF captcha cooldown (HTTP 403)") {
		t.Fatalf("missing clean JS error line: %q", err.Error())
	}
	if strings.Contains(err.Error(), "at fetchPage") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("expected JS stack trace lines to be stripped, got %q", err.Error())
	}
}

func TestProxyErrorsRedactInternalHosts(t *testing.T) {
	t.Parallel()

	closedSrv := httptest.NewServer(http.NotFoundHandler())
	deadURL := closedSrv.URL
	closedSrv.Close()
	deadHost := strings.TrimPrefix(deadURL, "http://")

	deadCDP := &indexer.CDPClient{Endpoint: deadURL, HTTPClient: closedSrv.Client(), AllowPrivateTargets: true}
	if pErr := deadCDP.Ping(t.Context()); pErr == nil || strings.Contains(pErr.Error(), deadHost) {
		t.Fatalf("dead CDP Ping error leaked internal host %q: %v", deadHost, pErr)
	}
	if _, eErr := deadCDP.FetchHTML(t.Context(), "https://dead-cdp.example", 0, false); eErr == nil || strings.Contains(eErr.Error(), deadHost) {
		t.Fatalf("dead CDP FetchHTML error leaked internal host %q: %v", deadHost, eErr)
	}

	deadFlare := &indexer.FlareSolverrClient{Endpoint: deadURL + "/v1", HTTPClient: closedSrv.Client(), AllowPrivateTargets: true}
	if fErr := deadFlare.Test(t.Context()); fErr == nil || strings.Contains(fErr.Error(), deadHost) {
		t.Fatalf("dead FlareSolverr Test error leaked internal host %q: %v", deadHost, fErr)
	}
	if _, fErr := deadFlare.FetchHTMLWithWait(t.Context(), "https://dead-flare.example", 0); fErr == nil || strings.Contains(fErr.Error(), deadHost) {
		t.Fatalf("dead FlareSolverr FetchHTML error leaked internal host %q: %v", deadHost, fErr)
	}
}

func serveCustomMockCDPWebSocket(w http.ResponseWriter, r *http.Request, onMethod func(*bufio.Writer, int64, string, map[string]any)) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()

	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11")) //nolint:gosec // RFC 6455 test server handshake.
	accept := base64.StdEncoding.EncodeToString(sum[:])
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
	_ = rw.Flush()

	for {
		payload, err := readMockWSFrame(rw.Reader)
		if err != nil {
			return
		}
		var req struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return
		}
		onMethod(rw.Writer, req.ID, req.Method, req.Params)
	}
}
