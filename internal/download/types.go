// Package download implements Chapter City's DownloadClient adapters (Built-in HTTP Image-to-CBZ
// Downloader, qBittorrent Web API v2, and SABnzbd) with zero internal/ent or internal/web imports.
package download

import (
	"context"
	"path"
	"path/filepath"
	"strings"
)

// ClientState represents the normalized transfer state reported by an external download client.
type ClientState string

// Normalized download client states.
const (
	StateQueued      ClientState = "queued"
	StateDownloading ClientState = "downloading"
	StateCompleted   ClientState = "completed"
	StateFailed      ClientState = "failed"
)

// AddRequest carries the release URL/magnet and metadata sent to a DownloadClient.
type AddRequest struct {
	URL      string
	Title    string
	Category string
}

// Item represents one tracked transfer polled from qBittorrent or SABnzbd.
type Item struct {
	ExternalID    string
	Name          string
	Category      string
	State         ClientState
	ProgressPct   float64
	SizeBytes     int64
	OutputPath    string
	StatusMessage string
}

// ExternalClient is implemented by qBittorrent and SABnzbd clients.
type ExternalClient interface {
	Test(ctx context.Context) error
	Add(ctx context.Context, req AddRequest) (externalID string, err error)
	List(ctx context.Context, category string) ([]Item, error)
	Remove(ctx context.Context, externalID string, deleteFiles bool) error
}

// MapRemotePath rewrites a remote download client path prefix into the local container path
// (e.g. remote "/data/completed" -> local "/downloads").
func MapRemotePath(rawPath, fromPrefix, toPrefix string) string {
	clean := strings.TrimSpace(rawPath)
	from := strings.TrimRight(strings.TrimSpace(fromPrefix), "/\\")
	to := strings.TrimRight(strings.TrimSpace(toPrefix), "/\\")
	if clean == "" || from == "" || to == "" {
		return clean
	}

	normRaw := strings.ReplaceAll(clean, "\\", "/")
	normFrom := strings.ReplaceAll(from, "\\", "/")
	normTo := strings.ReplaceAll(to, "\\", "/")

	if normRaw == normFrom {
		return filepath.FromSlash(normTo)
	}
	if rest, ok := strings.CutPrefix(normRaw, normFrom+"/"); ok {
		return filepath.FromSlash(path.Join(normTo, rest))
	}

	return clean
}
