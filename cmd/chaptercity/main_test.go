package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/version"
)

func TestRunVersionFlag(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	if err := run([]string{"--version"}, &buf); err != nil {
		t.Fatalf("run(--version) unexpected error: %v", err)
	}

	got := strings.TrimSpace(buf.String())
	want := version.Summary()
	if got != want {
		t.Fatalf("run(--version) = %q, want %q", got, want)
	}
}

func TestParsePort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		addr string
		want int
	}{
		{name: "empty defaults to config.DefaultPort", addr: "", want: config.DefaultPort},
		{name: "explicit port", addr: ":8484", want: 8484},
		{name: "host and port", addr: "127.0.0.1:9191", want: 9191},
		{name: "invalid addr falls back", addr: "invalid", want: config.DefaultPort},
		{name: "out of range falls back", addr: ":99999", want: config.DefaultPort},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := parsePort(tc.addr); got != tc.want {
				t.Fatalf("parsePort(%q) = %d, want %d", tc.addr, got, tc.want)
			}
		})
	}
}
