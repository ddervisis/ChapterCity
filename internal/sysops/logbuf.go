// Package sysops implements Chapter City's System operations: structured log ring buffer + file sink,
// SQLite online VACUUM INTO backups with SHA-256 manifests and integrity-checked restore,
// and runtime/disk/health diagnostics.
package sysops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	defaultLogRingCap = 1000
	maxLogFileBytes   = 20 << 20 // 20 MiB single-file rotation cap
)

// LogEntry represents one parsed structured log line for System -> Logs.
type LogEntry struct {
	Timestamp time.Time
	Time      string
	Level     string
	Message   string
	Attrs     string
	Raw       string
}

// LogStore tees slog output to an in-memory ring buffer and ${CONFIG_DIR}/logs/chaptercity.log.
type LogStore struct {
	mu      sync.Mutex
	logDir  string
	logPath string
	file    *os.File
	entries []LogEntry
	maxCap  int
}

// NewLogStore creates a LogStore writing to stdout (via caller MultiWriter), an in-memory ring,
// and ${configDir}/logs/chaptercity.log.
func NewLogStore(configDir string) (*LogStore, error) {
	logDir := filepath.Join(configDir, "logs")
	if err := os.MkdirAll(logDir, 0o750); err != nil {
		return nil, fmt.Errorf("create logs dir: %w", err)
	}
	logPath := filepath.Join(logDir, "chaptercity.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // logPath is strictly under configDir/logs.
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}

	return &LogStore{
		logDir:  logDir,
		logPath: logPath,
		file:    f,
		entries: make([]LogEntry, 0, 256),
		maxCap:  defaultLogRingCap,
	}, nil
}

// Write implements io.Writer for slog handlers, recording each line into the ring buffer and disk file.
func (l *LogStore) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.file != nil {
		_, _ = l.file.Write(p)
		if st, err := l.file.Stat(); err == nil && st.Size() > maxLogFileBytes {
			l.rotateLocked()
		}
	}

	for line := range bytes.SplitSeq(p, []byte{'\n'}) {
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			continue
		}
		l.entries = append(l.entries, parseLogLine(trimmed))
		if len(l.entries) > l.maxCap {
			l.entries = l.entries[len(l.entries)-l.maxCap:]
		}
	}

	return len(p), nil
}

func (l *LogStore) rotateLocked() {
	_ = l.file.Close()
	_ = os.Rename(l.logPath, l.logPath+".1")
	if f, err := os.OpenFile(l.logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
		l.file = f
	} else {
		l.file = nil
	}
}

// RecentEntries returns up to limit log entries (newest first), optionally filtered by level ("INFO"|"WARN"|"ERROR").
func (l *LogStore) RecentEntries(levelFilter string, limit int) []LogEntry {
	if limit <= 0 || limit > defaultLogRingCap {
		limit = 200
	}
	wantLevel := strings.ToUpper(strings.TrimSpace(levelFilter))

	l.mu.Lock()
	snapshot := make([]LogEntry, len(l.entries))
	copy(snapshot, l.entries)
	l.mu.Unlock()

	var out []LogEntry
	for i := len(snapshot) - 1; i >= 0 && len(out) < limit; i-- {
		if wantLevel != "" && !strings.EqualFold(snapshot[i].Level, wantLevel) {
			continue
		}
		out = append(out, snapshot[i])
	}
	return out
}

// ReadLogFile returns up to maxLogFileBytes from the active structured log file for download.
func (l *LogStore) ReadLogFile() ([]byte, error) {
	l.mu.Lock()
	logDir := l.logDir
	l.mu.Unlock()

	root, err := os.OpenRoot(logDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open("chaptercity.log")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	return io.ReadAll(io.LimitReader(f, maxLogFileBytes))
}

// Shutdown implements do.ShutdownerWithContextAndError to flush and close the structured log file cleanly.
func (l *LogStore) Shutdown(_ context.Context) error {
	return l.Close()
}

// Close closes the underlying log file handle.
func (l *LogStore) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		err := l.file.Close()
		l.file = nil
		return err
	}
	return nil
}

func parseLogLine(raw string) LogEntry {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err == nil {
		rawTime := stringOrEmpty(m["time"])
		ts, _ := time.Parse(time.RFC3339Nano, rawTime)
		e := LogEntry{
			Timestamp: ts,
			Time:      rawTime,
			Level:     strings.ToUpper(stringOrEmpty(m["level"])),
			Message:   stringOrEmpty(m["msg"]),
			Raw:       raw,
		}
		var parts []string
		flattenLogAttrs("", m, &parts)
		slices.Sort(parts)
		e.Attrs = strings.Join(parts, " ")
		if e.Level == "" {
			e.Level = "INFO"
		}
		return e
	}

	now := time.Now().UTC()
	return LogEntry{
		Timestamp: now,
		Time:      now.Format(time.RFC3339),
		Level:     "INFO",
		Message:   raw,
		Raw:       raw,
	}
}

func flattenLogAttrs(prefix string, m map[string]any, out *[]string) {
	for k, v := range m {
		if prefix == "" && (k == "time" || k == "level" || k == "msg") {
			continue
		}
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		if sub, ok := v.(map[string]any); ok {
			flattenLogAttrs(fullKey, sub, out)
			continue
		}
		if s, ok := v.(string); ok && s == "" {
			continue
		}
		*out = append(*out, fmt.Sprintf("%s=%v", fullKey, v))
	}
}

func stringOrEmpty(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
