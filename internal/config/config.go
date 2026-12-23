// Package config loads and persists Chapter City's minimal bootstrap configuration.
// Precedence is strictly: Environment variables > /config/config.toml > defaults.
package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

const (
	defaultAddr            = ":8080"
	defaultAppEnv          = "production"
	defaultConfigDir       = "/config"
	defaultLogLevel        = "info"
	defaultAniListRPMLimit = 60
	maxAniListRPMLimit     = 90
	apiKeyByteLength       = 32
	configFileMode         = 0o600
	configDirMode          = 0o700
)

// ServerConfig holds HTTP listener and external base URL settings.
type ServerConfig struct {
	Addr    string `toml:"addr"`
	BaseURL string `toml:"base_url"`
}

// AuthConfig holds bootstrap authentication mode and API key settings.
type AuthConfig struct {
	Method domain.AuthMethod `toml:"method"`
	APIKey string            `toml:"api_key"`
}

// LoggingConfig holds structured logging verbosity settings.
type LoggingConfig struct {
	Level string `toml:"level"`
}

// MetadataConfig holds external metadata rate-limit settings.
type MetadataConfig struct {
	AniListRPMLimit int `toml:"anilist_rpm_limit"`
}

// Config is the resolved bootstrap configuration for Chapter City.
type Config struct {
	Server   ServerConfig   `toml:"server"`
	Auth     AuthConfig     `toml:"auth"`
	Logging  LoggingConfig  `toml:"logging"`
	Metadata MetadataConfig `toml:"metadata"`

	AppEnv       string `toml:"-"`
	ConfigDir    string `toml:"-"`
	MasterKeyEnv string `toml:"-"`
}

// LoadFromEnv loads configuration using os.Getenv.
func LoadFromEnv() (*Config, error) {
	return Load(os.Getenv)
}

// ResolveAddr resolves the HTTP listen address using Env > config.toml > defaults
// without creating directories or files (safe for read-only --healthcheck probes).
func ResolveAddr(getenv func(string) string) string {
	if addr := strings.TrimSpace(getenv("APP_ADDR")); addr != "" {
		return addr
	}

	dir := defaultConfigDir
	if envDir := strings.TrimSpace(getenv("CONFIG_DIR")); envDir != "" {
		dir = envDir
	}

	data, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	if err == nil {
		var partial struct {
			Server ServerConfig `toml:"server"`
		}
		if _, decErr := toml.Decode(string(data), &partial); decErr == nil {
			if addr := strings.TrimSpace(partial.Server.Addr); addr != "" {
				return addr
			}
		}
	}

	return defaultAddr
}

// Load initializes configuration with precedence: Env vars > config.toml > defaults.
// If config.toml does not exist under CONFIG_DIR, it is auto-generated with mode 0600.
func Load(getenv func(string) string) (*Config, error) {
	cfg := defaultConfig()

	if dir := strings.TrimSpace(getenv("CONFIG_DIR")); dir != "" {
		cfg.ConfigDir = dir
	}
	if env := strings.TrimSpace(getenv("APP_ENV")); env != "" {
		cfg.AppEnv = strings.ToLower(env)
	}
	cfg.MasterKeyEnv = strings.TrimSpace(getenv("CHAPTERCITY_MASTER_KEY"))

	if err := os.MkdirAll(cfg.ConfigDir, configDirMode); err != nil {
		return nil, fmt.Errorf("create config directory %q: %w", cfg.ConfigDir, err)
	}

	configPath := cfg.ConfigPath()
	created, err := loadOrInitTOML(configPath, cfg)
	if err != nil {
		return nil, err
	}

	if cfg.Auth.APIKey == "" {
		key, keyErr := GenerateAPIKey()
		if keyErr != nil {
			return nil, keyErr
		}
		cfg.Auth.APIKey = key
		created = true
	}

	if created {
		if saveErr := cfg.Save(); saveErr != nil {
			return nil, saveErr
		}
	}

	if err := applyEnvOverrides(cfg, getenv); err != nil {
		return nil, err
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// Save atomically persists the TOML bootstrap configuration with 0600 permissions.
func (c *Config) Save() error {
	var buf bytes.Buffer
	buf.WriteString("# Chapter City bootstrap & recovery configuration.\n")
	buf.WriteString("# Environment variables override values in this file.\n\n")

	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return fmt.Errorf("encode config.toml: %w", err)
	}

	return writeFileAtomic(c.ConfigPath(), buf.Bytes(), configFileMode)
}

// Validate checks that all resolved configuration values are valid.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Server.Addr) == "" {
		return fmt.Errorf("%w: server.addr cannot be empty", domain.ErrInvalidInput)
	}

	if c.Server.BaseURL != "" {
		if err := domain.ValidateHTTPURL(c.Server.BaseURL); err != nil {
			return fmt.Errorf("invalid server.base_url: %w", err)
		}
	}

	method, err := domain.ParseAuthMethod(string(c.Auth.Method))
	if err != nil {
		return fmt.Errorf("invalid auth.method: %w", err)
	}
	c.Auth.Method = method

	if len(c.Auth.APIKey) < 32 {
		return fmt.Errorf("%w: auth.api_key must be at least 32 characters", domain.ErrInvalidInput)
	}

	if _, err := parseSlogLevel(c.Logging.Level); err != nil {
		return err
	}

	if c.Metadata.AniListRPMLimit < 1 || c.Metadata.AniListRPMLimit > maxAniListRPMLimit {
		return fmt.Errorf("%w: metadata.anilist_rpm_limit must be between 1 and %d", domain.ErrInvalidInput, maxAniListRPMLimit)
	}

	return nil
}

// IsDev reports whether Chapter City is running in development mode.
func (c *Config) IsDev() bool {
	return c.AppEnv == "development" || c.AppEnv == "dev"
}

// ConfigPath returns the full path to config.toml.
func (c *Config) ConfigPath() string {
	return filepath.Join(c.ConfigDir, "config.toml")
}

// DBPath returns the full path to chaptercity.db.
func (c *Config) DBPath() string {
	return filepath.Join(c.ConfigDir, "chaptercity.db")
}

// MasterKeyPath returns the full path to master.key.
func (c *Config) MasterKeyPath() string {
	return filepath.Join(c.ConfigDir, "master.key")
}

// LogLevel returns the parsed slog.Level for Logging.Level.
func (c *Config) LogLevel() slog.Level {
	lvl, err := parseSlogLevel(c.Logging.Level)
	if err != nil {
		return slog.LevelInfo
	}

	return lvl
}

// GenerateAPIKey returns a cryptographically random 64-character hex API key.
func GenerateAPIKey() (string, error) {
	raw := make([]byte, apiKeyByteLength)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate api key: %w", err)
	}

	return hex.EncodeToString(raw), nil
}

func defaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			Addr:    defaultAddr,
			BaseURL: "",
		},
		Auth: AuthConfig{
			Method: domain.AuthNone,
		},
		Logging: LoggingConfig{
			Level: defaultLogLevel,
		},
		Metadata: MetadataConfig{
			AniListRPMLimit: defaultAniListRPMLimit,
		},
		AppEnv:    defaultAppEnv,
		ConfigDir: defaultConfigDir,
	}
}

func loadOrInitTOML(path string, cfg *Config) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path is derived from trusted CONFIG_DIR.
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}

		return false, fmt.Errorf("read %q: %w", path, err)
	}

	if _, err := toml.Decode(string(data), cfg); err != nil {
		return false, fmt.Errorf("decode %q: %w", path, err)
	}

	return false, nil
}

func applyEnvOverrides(cfg *Config, getenv func(string) string) error {
	if addr := strings.TrimSpace(getenv("APP_ADDR")); addr != "" {
		cfg.Server.Addr = addr
	}

	if baseURL := strings.TrimSpace(getenv("APP_BASE_URL")); baseURL != "" {
		cfg.Server.BaseURL = strings.TrimRight(baseURL, "/")
	}

	if authMethod := strings.TrimSpace(getenv("CHAPTERCITY_AUTH_METHOD")); authMethod != "" {
		parsed, err := domain.ParseAuthMethod(authMethod)
		if err != nil {
			return fmt.Errorf("CHAPTERCITY_AUTH_METHOD: %w", err)
		}
		cfg.Auth.Method = parsed
	}

	if level := strings.TrimSpace(getenv("LOG_LEVEL")); level != "" {
		cfg.Logging.Level = strings.ToLower(level)
	}

	if rpmRaw := strings.TrimSpace(getenv("ANILIST_RPM_LIMIT")); rpmRaw != "" {
		rpm, err := strconv.Atoi(rpmRaw)
		if err != nil {
			return fmt.Errorf("%w: ANILIST_RPM_LIMIT must be an integer", domain.ErrInvalidInput)
		}
		cfg.Metadata.AniListRPMLimit = rpm
	}

	return nil
}

func parseSlogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "", "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("%w: unsupported log level %q", domain.ErrInvalidInput, raw)
	}
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %q to %q: %w", tmpPath, path, err)
	}
	tmpPath = ""

	return nil
}
