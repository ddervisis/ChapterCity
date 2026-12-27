// Command chaptercity runs the Chapter City self-hosted manga automation server.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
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
	"github.com/ddervisis/ChapterCity/internal/netutil"
	"github.com/ddervisis/ChapterCity/internal/sysops"
	"github.com/ddervisis/ChapterCity/internal/version"
)

const (
	maxPort            = 65535
	healthcheckTimeout = 3 * time.Second
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("chaptercity", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	showVersion := fs.Bool("version", false, "print Chapter City version metadata and exit")
	healthcheck := fs.Bool("healthcheck", false, "probe local /readyz endpoint and exit 0 when healthy")
	restoreZip := fs.String("restore", "", "verify and restore a Chapter City SQLite backup ZIP before startup, then exit")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *showVersion {
		_, err := fmt.Fprintln(stdout, version.Summary())
		return err
	}

	if *healthcheck {
		if err := runHealthcheck(config.ResolveAddr(os.Getenv)); err != nil {
			return fmt.Errorf("healthcheck failed: %w", err)
		}

		return nil
	}

	if zipPath := strings.TrimSpace(*restoreZip); zipPath != "" {
		cfg, err := config.Load(os.Getenv)
		if err != nil {
			return fmt.Errorf("load config for restore: %w", err)
		}
		if err := sysops.RestoreFromZipCLI(context.Background(), zipPath, cfg.DBPath()); err != nil {
			return fmt.Errorf("restore backup %q failed: %w", zipPath, err)
		}
		_, _ = fmt.Fprintf(stdout, "Restored %s into %s (PRAGMA integrity_check OK).\n", zipPath, cfg.DBPath())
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

	client := netutil.NewLocalIntegrationHTTPClient(healthcheckTimeout)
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
		return config.DefaultPort
	}

	_, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return config.DefaultPort
	}

	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > maxPort {
		return config.DefaultPort
	}

	return port
}
