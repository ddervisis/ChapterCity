package config_test

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

const envConfigDir = "CONFIG_DIR"

func envMap(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func TestLoadAutoGeneratesConfigWith0600Perms(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfg, err := config.Load(envMap(map[string]string{
		envConfigDir: dir,
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Server.Addr != ":8080" {
		t.Fatalf("Server.Addr = %q, want :8080", cfg.Server.Addr)
	}
	if cfg.Auth.Method != domain.AuthNone {
		t.Fatalf("Auth.Method = %q, want none", cfg.Auth.Method)
	}
	if len(cfg.Auth.APIKey) != 64 {
		t.Fatalf("len(Auth.APIKey) = %d, want 64 hex chars", len(cfg.Auth.APIKey))
	}

	info, err := os.Stat(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatalf("stat config.toml: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config.toml mode = %o, want 0600", perm)
	}

	reloaded, err := config.Load(envMap(map[string]string{
		envConfigDir: dir,
	}))
	if err != nil {
		t.Fatalf("second Load() error = %v", err)
	}
	if reloaded.Auth.APIKey != cfg.Auth.APIKey {
		t.Fatalf("reloaded API key changed: got %q, want %q", reloaded.Auth.APIKey, cfg.Auth.APIKey)
	}
}

func TestLoadPrecedenceEnvOverTOMLOverDefaults(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tomlBody := `
[server]
addr = ":9090"
base_url = "https://toml.example.com"

[auth]
method = "forms"
api_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

[logging]
level = "warn"

[metadata]
anilist_rpm_limit = 45
`
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tomlBody), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}

	cfg, err := config.Load(envMap(map[string]string{
		envConfigDir:              dir,
		"APP_ADDR":                ":7070",
		"APP_BASE_URL":            "https://env.example.com/",
		"CHAPTERCITY_AUTH_METHOD": "external",
		"LOG_LEVEL":               "debug",
		"ANILIST_RPM_LIMIT":       "75",
		"APP_ENV":                 "development",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Server.Addr != ":7070" {
		t.Fatalf("Server.Addr = %q, want :7070", cfg.Server.Addr)
	}
	if cfg.Server.BaseURL != "https://env.example.com" {
		t.Fatalf("Server.BaseURL = %q, want https://env.example.com", cfg.Server.BaseURL)
	}
	if cfg.Auth.Method != domain.AuthExternal {
		t.Fatalf("Auth.Method = %q, want external", cfg.Auth.Method)
	}
	if cfg.Logging.Level != "debug" {
		t.Fatalf("Logging.Level = %q, want debug", cfg.Logging.Level)
	}
	if cfg.Metadata.AniListRPMLimit != 75 {
		t.Fatalf("AniListRPMLimit = %d, want 75", cfg.Metadata.AniListRPMLimit)
	}
	if !cfg.IsDev() {
		t.Fatal("IsDev() = false, want true")
	}
}

func TestLoadRejectsInvalidOverrides(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "invalid auth method",
			env:  map[string]string{"CHAPTERCITY_AUTH_METHOD": "invalid"},
		},
		{
			name: "invalid log level",
			env:  map[string]string{"LOG_LEVEL": "trace"},
		},
		{
			name: "invalid anilist rpm",
			env:  map[string]string{"ANILIST_RPM_LIMIT": "120"},
		},
		{
			name: "invalid base url",
			env:  map[string]string{"APP_BASE_URL": "ftp://example.com"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := map[string]string{envConfigDir: t.TempDir()}
			maps.Copy(env, tc.env)

			if _, err := config.Load(envMap(env)); err == nil {
				t.Fatalf("Load() succeeded, want validation error")
			}
		})
	}
}

func TestResolveAddrPrecedenceAndReadOnly(t *testing.T) {
	t.Parallel()

	// Missing directory defaults to :8080 without creating files.
	missingDir := filepath.Join(t.TempDir(), "nonexistent")
	if got := config.ResolveAddr(envMap(map[string]string{envConfigDir: missingDir})); got != ":8080" {
		t.Fatalf("ResolveAddr(missing) = %q, want :8080", got)
	}
	if _, err := os.Stat(missingDir); !os.IsNotExist(err) {
		t.Fatalf("ResolveAddr must not create missing config dir, stat err = %v", err)
	}

	// Reads server.addr from config.toml.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[server]\naddr = \":9191\"\n"), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}
	if got := config.ResolveAddr(envMap(map[string]string{envConfigDir: dir})); got != ":9191" {
		t.Fatalf("ResolveAddr(toml) = %q, want :9191", got)
	}

	// APP_ADDR overrides config.toml.
	if got := config.ResolveAddr(envMap(map[string]string{
		envConfigDir: dir,
		"APP_ADDR":   "127.0.0.1:7777",
	})); got != "127.0.0.1:7777" {
		t.Fatalf("ResolveAddr(env) = %q, want 127.0.0.1:7777", got)
	}
}
