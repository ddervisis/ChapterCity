// Package view defines plain view-model structs passed from internal/web handlers to templ templates.
package view

import "github.com/ddervisis/ChapterCity/internal/domain"

// NavBadges carries live sidebar badge counts rendered in the Servarr console rail.
type NavBadges struct {
	WantedCount  int
	QueueCount   int
	HealthIssues int
}

// PageMeta holds shared document head, theme cookie, auth, and sidebar state.
type PageMeta struct {
	Title                 string
	Description           string
	ActiveNav             string // "series", "add", "wanted", "activity", "calendar", "settings", "system"
	ActiveSubNav          string // optional sub-section highlight
	ThemeChoice           domain.ThemeChoice
	CurrentPath           string
	Username              string
	AuthMethod            domain.AuthMethod
	Badges                NavBadges
	PublicExposureWarning bool
}

// WorkspaceSection describes an M0 Servarr console workspace view.
type WorkspaceSection struct {
	Eyebrow     string
	Heading     string
	Summary     string
	Milestone   string
	StatusLabel string
	Checks      []StatusCheck
}

// StatusCheck represents a single system or bootstrap diagnostic tile.
type StatusCheck struct {
	Label  string
	Value  string
	Status string // "ok", "warn", "info"
}

// AuthFormView holds state for the Login and initial Setup forms.
type AuthFormView struct {
	Username string
	Error    string
	ReturnTo string
}
