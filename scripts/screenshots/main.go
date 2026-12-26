// Command screenshots boots an isolated temporary Chapter City instance seeded with strictly fictional
// series and captures repeatable 1600x900 Light-mode screenshots into docs/images/ via headless Chromium CDP.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ddervisis/ChapterCity/internal/app"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	defaultCDPEndpoint = "http://browser:9222"
	defaultOutDir      = "docs/images"
	viewportWidth      = 1600
	viewportHeight     = 900
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "screenshots failed: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	cdpEndpoint := envOrDefault("BROWSER_CDP_URL", defaultCDPEndpoint)
	outDir := filepath.Clean(envOrDefault("SCREENSHOTS_OUT_DIR", defaultOutDir))
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		return fmt.Errorf("create output dir %q: %w", outDir, err)
	}

	tmpRoot, err := os.MkdirTemp("", "chaptercity-screenshots-*")
	if err != nil {
		return fmt.Errorf("create temp sandbox: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpRoot) }()

	cfgDir := filepath.Join(tmpRoot, "config")
	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		return err
	}

	mockSrv, mockBaseURL, err := startMockIndexers(ctx)
	if err != nil {
		return fmt.Errorf("start mock indexers: %w", err)
	}
	defer shutdownHTTPServer(mockSrv)

	application, appPort, starlightID, err := bootDemoApp(ctx, cfgDir, mockBaseURL)
	if err != nil {
		return err
	}
	defer shutdownDemoApp(application)

	return captureAllShots(ctx, cdpEndpoint, outDir, appPort, starlightID)
}

func bootDemoApp(ctx context.Context, cfgDir, mockBaseURL string) (*app.App, int, string, error) {
	appPort, err := pickFreePort(ctx)
	if err != nil {
		return nil, 0, "", err
	}

	env := map[string]string{
		"CONFIG_DIR":              cfgDir,
		"APP_ADDR":                fmt.Sprintf("0.0.0.0:%d", appPort),
		"APP_ENV":                 "development",
		"LOG_LEVEL":               "warn",
		"CHAPTERCITY_AUTH_METHOD": "none",
	}
	application, err := app.New(ctx, func(k string) string { return env[k] })
	if err != nil {
		return nil, 0, "", fmt.Errorf("boot temporary app: %w", err)
	}

	starlightID, err := seedDemoDatabase(ctx, cfgDir, "/data/manga", mockBaseURL)
	if err != nil {
		_ = application.Shutdown(context.Background())
		return nil, 0, "", fmt.Errorf("seed demo data: %w", err)
	}

	go func() {
		_ = application.Server().Start()
	}()

	localBase := fmt.Sprintf("http://127.0.0.1:%d", appPort)
	if err := waitReady(ctx, localBase+"/readyz"); err != nil {
		_ = application.Shutdown(context.Background())
		return nil, 0, "", err
	}

	return application, appPort, starlightID, nil
}

func captureAllShots(ctx context.Context, cdpEndpoint, outDir string, appPort int, starlightID string) error {
	reachableHost, err := resolveContainerIP()
	if err != nil {
		return fmt.Errorf("resolve container IP for browser: %w", err)
	}
	browserBase := fmt.Sprintf("http://%s:%d", reachableHost, appPort)

	client := newCDPScreenshotClient(cdpEndpoint)
	shots := []screenshotTask{
		{
			name:   "series-index.jpg",
			url:    browserBase + "/",
			waitJS: `(() => { const imgs = Array.from(document.querySelectorAll('img[src*="/media/covers/"]')); return imgs.length >= 6 && imgs.every(i => i.complete && i.naturalWidth > 0); })()`,
		},
		{
			name:   "series-detail.jpg",
			url:    browserBase + "/series/" + starlightID,
			waitJS: `document.querySelectorAll('.volume-group-card').length >= 1`,
		},
		{
			name:    "interactive-search.jpg",
			url:     browserBase + "/series/" + starlightID,
			waitJS:  `document.querySelectorAll('.volume-group-card').length >= 1`,
			afterJS: `(() => { const btn = document.querySelector('button[popovertarget="interactive-search-dialog"]'); if (btn) btn.click(); return true; })()`,
			readyJS: `document.body.innerText.includes('8 candidate(s)') && !document.querySelector('#interactive-search-panel[hx-trigger]')`,
		},
		{
			name:   "activity-queue.jpg",
			url:    browserBase + "/activity/queue",
			waitJS: `document.body.innerText.includes('Starlight Almanac Ch. 13')`,
		},
	}

	for _, shot := range shots {
		outPath := filepath.Join(outDir, shot.name)
		data, err := client.capture(ctx, browserBase, shot)
		if err != nil {
			return fmt.Errorf("capture %s: %w", shot.name, err)
		}
		if err := os.WriteFile(outPath, data, 0o600); err != nil {
			return fmt.Errorf("write %s: %w", outPath, err)
		}
		fmt.Printf("Saved %s (%d KB)\n", outPath, len(data)/1024)
	}

	return nil
}

func pickFreePort(ctx context.Context) (int, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("listen ephemeral port: %w", err)
	}
	defer func() { _ = ln.Close() }()

	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("unexpected listener address type")
	}
	return tcpAddr.Port, nil
}

func shutdownHTTPServer(srv *http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func shutdownDemoApp(application *app.App) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = application.Shutdown(ctx)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func waitReady(ctx context.Context, readyURL string) error {
	httpClient := netutil.NewLocalIntegrationHTTPClient(2 * time.Second)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, readyURL, nil)
		if err != nil {
			return err
		}
		resp, err := httpClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("temporary server did not become ready at %s", readyURL)
}

func resolveContainerIP() (string, error) {
	if override := strings.TrimSpace(os.Getenv("SCREENSHOTS_APP_HOST")); override != "" {
		return override, nil
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			if v4 := ipNet.IP.To4(); v4 != nil {
				return v4.String(), nil
			}
		}
	}
	return "127.0.0.1", nil
}
