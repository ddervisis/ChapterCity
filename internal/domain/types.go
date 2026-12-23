package domain

import (
	"fmt"
	"net/url"
	"strings"
)

// ThemeChoice represents the user's selected UI color scheme.
type ThemeChoice string

const (
	// ThemeAuto follows the user's OS color scheme preference.
	ThemeAuto ThemeChoice = "auto"
	// ThemeLight forces the warm-paper light palette.
	ThemeLight ThemeChoice = "light"
	// ThemeDark forces the deep-slate dark palette with light sticker surfaces.
	ThemeDark ThemeChoice = "dark"
)

// ParseThemeChoice normalizes a raw theme string, defaulting to ThemeAuto.
func ParseThemeChoice(raw string) ThemeChoice {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(ThemeLight):
		return ThemeLight
	case string(ThemeDark):
		return ThemeDark
	default:
		return ThemeAuto
	}
}

// AuthMethod represents Chapter City's Servarr-style Web UI authentication mode.
type AuthMethod string

const (
	// AuthNone disables Web UI login for trusted LAN deployments.
	AuthNone AuthMethod = "none"
	// AuthForms enables single-admin Argon2id login backed by SQLite sessions.
	AuthForms AuthMethod = "forms"
	// AuthExternal delegates browser authentication to an upstream reverse proxy.
	AuthExternal AuthMethod = "external"
)

// ParseAuthMethod parses an authentication mode string and rejects unknown values.
func ParseAuthMethod(raw string) (AuthMethod, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(AuthNone):
		return AuthNone, nil
	case string(AuthForms):
		return AuthForms, nil
	case string(AuthExternal):
		return AuthExternal, nil
	default:
		return "", fmt.Errorf("%w: unsupported auth method %q", ErrInvalidInput, raw)
	}
}

// ValidateHTTPURL ensures raw is an absolute http or https URL with a non-empty host.
func ValidateHTTPURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("%w: empty url", ErrInvalidInput)
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: parse url: %w", ErrInvalidInput, err)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: unsupported url scheme %q", ErrInvalidInput, parsed.Scheme)
	}

	if parsed.Host == "" || parsed.Hostname() == "" {
		return fmt.Errorf("%w: url missing host", ErrInvalidInput)
	}

	return nil
}
