// Command chaptercity runs the Chapter City self-hosted manga automation server.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ddervisis/ChapterCity/internal/app"
	"github.com/ddervisis/ChapterCity/internal/config"
)

const (
	defaultPort        = 8080
	maxPort            = 65535
	healthcheckTimeout = 3 * time.Second
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func run() error {
	healthcheck := flag.Bool("healthcheck", false, "probe local /readyz endpoint and exit 0 when healthy")
	flag.Parse()

	if *healthcheck {
		if err := runHealthcheck(config.ResolveAddr(os.Getenv)); err != nil {
			return fmt.Errorf("healthcheck failed: %w", err)
		}

		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	application, err := app.New(ctx, os.Getenv)
	if err != nil {
		return fmt.Errorf("chaptercity startup failed: %w", err)
	}

	if err := application.Run(ctx); err != nil {
		return fmt.Errorf("chaptercity exited with error: %w", err)
	}

	return nil
}

func runHealthcheck(addr string) error {
	port := parsePort(addr)
	probeURL := fmt.Sprintf("http://127.0.0.1:%d/readyz", port)

	ctx, cancel := context.WithTimeout(context.Background(), healthcheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return err
	}

	client := &http.Client{Timeout: healthcheckTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	return nil
}

func parsePort(addr string) int {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return defaultPort
	}

	_, pStr, err := net.SplitHostPort(trimmed)
	if err != nil || pStr == "" {
		return defaultPort
	}

	p, err := strconv.Atoi(pStr)
	if err != nil || p < 1 || p > maxPort {
		return defaultPort
	}

	return p
}
