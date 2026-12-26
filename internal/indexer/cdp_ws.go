package indexer

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6455 §1.3 WebSocket handshake requires SHA-1 over Sec-WebSocket-Key.
	"crypto/tls"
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
	"time"

	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	wsGUID        = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsOpCont      = 0x0
	wsOpText      = 0x1
	wsOpClose     = 0x8
	wsOpPing      = 0x9
	wsOpPong      = 0xA
	wsHeaderFin   = 0x80
	wsHeaderMask  = 0x80
	wsLen16Marker = 126
	wsLen64Marker = 127
)

// cdpWSConn is a minimal RFC 6455 WebSocket client for Chrome DevTools Protocol JSON-RPC.
// Unlike golang.org/x/net/websocket, it omits the Origin header so unmodified Chrome >= 111
// (chromedp/headless-shell) accepts local CDP connections without --remote-allow-origins.
type cdpWSConn struct {
	conn net.Conn
	br   *bufio.Reader
}

func dialCDPWebSocket(ctx context.Context, wsURL string) (*cdpWSConn, error) {
	u, err := url.Parse(wsURL)
	if err != nil {
		return nil, err
	}
	rawConn, err := dialCDPRawConn(ctx, u)
	if err != nil {
		return nil, err
	}

	wsKey, err := generateWSKey()
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	if err := writeWSHandshake(rawConn, u, wsKey); err != nil {
		_ = rawConn.Close()
		return nil, err
	}

	br := bufio.NewReaderSize(rawConn, 64*1024)
	if err := readWSHandshake(br, wsKey); err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	return &cdpWSConn{conn: rawConn, br: br}, nil
}

func dialCDPRawConn(ctx context.Context, u *url.URL) (net.Conn, error) {
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	rawConn, err := netutil.NewLocalIntegrationDialer().DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "wss" {
		tlsConn := tls.Client(rawConn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return nil, err
		}
		rawConn = tlsConn
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = rawConn.SetDeadline(dl)
	}
	return rawConn, nil
}

func generateWSKey() (string, error) {
	var keyBytes [16]byte
	if _, err := io.ReadFull(rand.Reader, keyBytes[:]); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(keyBytes[:]), nil
}

func writeWSHandshake(conn net.Conn, u *url.URL, wsKey string) error {
	reqPath := u.RequestURI()
	if reqPath == "" {
		reqPath = "/"
	}
	handshake := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		reqPath, wsKey,
	)
	_, err := io.WriteString(conn, handshake)
	return err
}

func readWSHandshake(br *bufio.Reader, wsKey string) error {
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		return fmt.Errorf("read websocket handshake: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("websocket upgrade rejected: HTTP %d", resp.StatusCode)
	}
	if !verifyWSAccept(wsKey, resp.Header.Get("Sec-WebSocket-Accept")) {
		return errors.New("invalid Sec-WebSocket-Accept header")
	}
	return nil
}

func verifyWSAccept(key, got string) bool {
	sum := sha1.Sum([]byte(key + wsGUID)) //nolint:gosec // RFC 6455 §1.3 handshake verification.
	return strings.TrimSpace(got) == base64.StdEncoding.EncodeToString(sum[:])
}

func (w *cdpWSConn) SetDeadline(t time.Time) error {
	return w.conn.SetDeadline(t)
}

func (w *cdpWSConn) Close() error {
	return w.conn.Close()
}

func (w *cdpWSConn) SendJSON(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return w.writeFrame(wsOpText, payload)
}

func (w *cdpWSConn) RecvJSON(dst any) error {
	for {
		opcode, payload, err := w.readMessage()
		if err != nil {
			return err
		}
		switch opcode {
		case wsOpText:
			return json.Unmarshal(payload, dst)
		case wsOpPing:
			_ = w.writeFrame(wsOpPong, payload)
		case wsOpClose:
			return io.EOF
		}
	}
}

func (w *cdpWSConn) writeFrame(opcode byte, payload []byte) error {
	var mask [4]byte
	if _, err := io.ReadFull(rand.Reader, mask[:]); err != nil {
		return err
	}

	header := make([]byte, 0, 14)
	header = append(header, wsHeaderFin|opcode)
	n := len(payload)
	switch {
	case n < wsLen16Marker:
		header = append(header, wsHeaderMask|byte(n))
	case n <= 65535:
		header = append(header, wsHeaderMask|wsLen16Marker)
		header = binary.BigEndian.AppendUint16(header, uint16(n))
	default:
		var lenBuf [8]byte
		binary.BigEndian.PutUint64(lenBuf[:], uint64(n))
		header = append(header, wsHeaderMask|wsLen64Marker)
		header = append(header, lenBuf[:]...)
	}
	header = append(header, mask[:]...)

	masked := make([]byte, n)
	for i, b := range payload {
		masked[i] = b ^ mask[i&3]
	}
	if _, err := w.conn.Write(header); err != nil {
		return err
	}
	if len(masked) > 0 {
		if _, err := w.conn.Write(masked); err != nil {
			return err
		}
	}
	return nil
}

func (w *cdpWSConn) readMessage() (byte, []byte, error) {
	var msgOp byte
	var out []byte

	for {
		fin, op, frame, err := w.readFrame()
		if err != nil {
			return 0, nil, err
		}
		if op == wsOpPing || op == wsOpPong || op == wsOpClose {
			return op, frame, nil
		}
		if op != wsOpCont {
			msgOp = op
		}
		if len(out)+len(frame) > cdpMaxEvalBytes {
			return 0, nil, fmt.Errorf("CDP message exceeds %d byte cap", cdpMaxEvalBytes)
		}
		out = append(out, frame...)
		if fin {
			return msgOp, out, nil
		}
	}
}

func (w *cdpWSConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err = io.ReadFull(w.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&wsHeaderFin != 0
	opcode = hdr[0] & 0x0F
	masked := hdr[1]&wsHeaderMask != 0
	length := uint64(hdr[1] & 0x7F)

	switch length {
	case wsLen16Marker:
		var ext [2]byte
		if _, err = io.ReadFull(w.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case wsLen64Marker:
		var ext [8]byte
		if _, err = io.ReadFull(w.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > uint64(cdpMaxEvalBytes) {
		return false, 0, nil, fmt.Errorf("CDP frame exceeds %d byte cap", cdpMaxEvalBytes)
	}

	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(w.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}

	payload = make([]byte, int(length))
	if _, err = io.ReadFull(w.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return fin, opcode, payload, nil
}
