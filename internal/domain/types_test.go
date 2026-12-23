package domain_test

import (
	"errors"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

func TestParseThemeChoice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want domain.ThemeChoice
	}{
		{name: "empty defaults to auto", raw: "", want: domain.ThemeAuto},
		{name: "light", raw: "light", want: domain.ThemeLight},
		{name: "dark uppercase", raw: " DARK ", want: domain.ThemeDark},
		{name: "auto", raw: "auto", want: domain.ThemeAuto},
		{name: "unknown defaults to auto", raw: "sepia", want: domain.ThemeAuto},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := domain.ParseThemeChoice(tc.raw); got != tc.want {
				t.Fatalf("ParseThemeChoice(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseAuthMethod(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		want    domain.AuthMethod
		wantErr bool
	}{
		{name: "empty defaults to none", raw: "", want: domain.AuthNone},
		{name: "none", raw: "none", want: domain.AuthNone},
		{name: "forms", raw: "Forms", want: domain.AuthForms},
		{name: "external", raw: " external ", want: domain.AuthExternal},
		{name: "invalid", raw: "basic", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := domain.ParseAuthMethod(tc.raw)
			if tc.wantErr {
				if !errors.Is(err, domain.ErrInvalidInput) {
					t.Fatalf("ParseAuthMethod(%q) err = %v, want ErrInvalidInput", tc.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseAuthMethod(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("ParseAuthMethod(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestValidateHTTPURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "valid https", raw: "https://anilist.co/graphql"},
		{name: "valid http local", raw: "http://localhost:8080/api"},
		{name: "empty", raw: "", wantErr: true},
		{name: "file scheme", raw: "file:///etc/passwd", wantErr: true},
		{name: "javascript scheme", raw: "javascript:alert(1)", wantErr: true},
		{name: "missing host", raw: "https:///path", wantErr: true},
		{name: "relative path", raw: "/series/1", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := domain.ValidateHTTPURL(tc.raw)
			if tc.wantErr && err == nil {
				t.Fatalf("ValidateHTTPURL(%q) = nil, want error", tc.raw)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateHTTPURL(%q) unexpected error: %v", tc.raw, err)
			}
		})
	}
}
