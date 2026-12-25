// Package notify implements Chapter City's Connections (Komga & Kavita post-import library scans,
// plus Discord, Ntfy, and Generic JSON Webhook notifications) with AES-256-GCM secret storage.
// It never imports internal/ent or internal/web.
package notify

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// ConnectionKind identifies one supported Connection adapter type.
type ConnectionKind string

// Supported Connection kinds.
const (
	KindKomga   ConnectionKind = "komga"
	KindKavita  ConnectionKind = "kavita"
	KindDiscord ConnectionKind = "discord"
	KindNtfy    ConnectionKind = "ntfy"
	KindWebhook ConnectionKind = "webhook"
)

// Valid reports whether k is a supported ConnectionKind.
func (k ConnectionKind) Valid() bool {
	switch k {
	case KindKomga, KindKavita, KindDiscord, KindNtfy, KindWebhook:
		return true
	default:
		return false
	}
}

// Label returns the human-friendly label for a ConnectionKind.
func (k ConnectionKind) Label() string {
	switch k {
	case KindKomga:
		return "Komga"
	case KindKavita:
		return "Kavita"
	case KindDiscord:
		return "Discord"
	case KindNtfy:
		return "Ntfy"
	case KindWebhook:
		return "Generic Webhook"
	default:
		return string(k)
	}
}

// EventKind identifies a lifecycle notification event subscribed to by Connections.
type EventKind string

// Supported notification event kinds.
const (
	EventGrab        EventKind = "grab"
	EventImport      EventKind = "import"
	EventUpgrade     EventKind = "upgrade"
	EventHealthIssue EventKind = "health_issue"
	EventTest        EventKind = "test"
)

// Event describes a notification or post-import scan trigger emitted by Chapter City.
type Event struct {
	Kind         EventKind `json:"event"`
	AlsoImported bool      `json:"-"` // when true on EventUpgrade, OnImport-only connections also fire once
	SeriesID     string    `json:"series_id,omitempty"`
	SeriesTitle  string    `json:"series_title,omitempty"`
	ReleaseTitle string    `json:"release_title,omitempty"`
	ChapterLabel string    `json:"chapter,omitempty"`
	QualityLabel string    `json:"quality,omitempty"`
	LibraryName  string    `json:"library,omitempty"`
	Message      string    `json:"message"`
	OccurredAt   time.Time `json:"timestamp"`
}

// Dispatcher sends best-effort lifecycle events to all enabled matching Connections.
type Dispatcher interface {
	Dispatch(ctx context.Context, ev Event)
}

// ConnectionRecord is the persistence DTO stored by Repository (keeps internal/notify free of internal/ent).
type ConnectionRecord struct {
	ID            uuid.UUID
	Name          string
	Kind          ConnectionKind
	Enabled       bool
	OnGrab        bool
	OnImport      bool
	OnUpgrade     bool
	OnHealthIssue bool
	Config        map[string]any
	SecretsEnc    string
}

// Repository persists ConnectionRecord rows in SQLite (implemented in internal/db).
type Repository interface {
	ListConnections(ctx context.Context) ([]ConnectionRecord, error)
	ListEnabledConnections(ctx context.Context) ([]ConnectionRecord, error)
	GetConnection(ctx context.Context, id uuid.UUID) (*ConnectionRecord, error)
	CreateConnection(ctx context.Context, rec ConnectionRecord) (*ConnectionRecord, error)
	UpdateConnection(ctx context.Context, rec ConnectionRecord) (*ConnectionRecord, error)
	DeleteConnection(ctx context.Context, id uuid.UUID) error
}

// ConnectionInput carries form/API fields for creating or updating a Connection.
type ConnectionInput struct {
	Name          string
	Kind          ConnectionKind
	Enabled       bool
	OnGrab        bool
	OnImport      bool
	OnUpgrade     bool
	OnHealthIssue bool
	URL           string
	LibraryID     string // optional Komga/Kavita library ID (empty = scan all)
	Topic         string // Ntfy topic name
	Username      string // optional Basic auth username (Komga/Ntfy)
	Secret        string // API key / Password / Bearer token (blank preserves existing on update)
}

// ConnectionSummary exposes non-secret (and masked-URL) Connection fields for UI & API rendering.
type ConnectionSummary struct {
	ID            uuid.UUID
	Name          string
	Kind          ConnectionKind
	Enabled       bool
	OnGrab        bool
	OnImport      bool
	OnUpgrade     bool
	OnHealthIssue bool
	URL           string // masked for Discord webhooks
	LibraryID     string
	Topic         string
	Username      string
	HasSecret     bool
}
