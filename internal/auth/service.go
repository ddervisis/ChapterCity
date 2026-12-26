package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/appsetting"
	"github.com/ddervisis/ChapterCity/internal/ent/usersession"
)

const (
	defaultSingletonKey = "default"
	sessionTokenBytes   = 32
	sessionTTL          = 7 * 24 * time.Hour
	minUsernameLen      = 2
	maxUsernameLen      = 64
	maxUserAgentLen     = 255
)

// Service coordinates Web UI auth modes, Argon2id credentials, Ent-backed SQLite sessions,
// login brute-force protection, API key verification, and OPDS Basic auth.
type Service struct {
	cfg         *config.Config
	store       *db.Store
	rateLimiter *LoginRateLimiter
	dummyHash   string
	cfgMu       sync.RWMutex
}

// NewService initializes the authentication service.
func NewService(cfg *config.Config, store *db.Store) (*Service, error) {
	dummyHash, err := HashPassword("chaptercity-dummy-timing-guard")
	if err != nil {
		return nil, fmt.Errorf("init dummy password hash: %w", err)
	}

	return &Service{
		cfg:         cfg,
		store:       store,
		rateLimiter: NewLoginRateLimiter(),
		dummyHash:   dummyHash,
	}, nil
}

// BootstrapSnapshot holds a concurrency-safe copy of editable bootstrap configuration fields.
type BootstrapSnapshot struct {
	ListenAddr string
	BaseURL    string
	AuthMethod domain.AuthMethod
	LogLevel   string
}

// BootstrapSnapshot returns a thread-safe snapshot of editable bootstrap settings.
func (s *Service) BootstrapSnapshot() BootstrapSnapshot {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return BootstrapSnapshot{
		ListenAddr: s.cfg.Server.Addr,
		BaseURL:    s.cfg.Server.BaseURL,
		AuthMethod: s.cfg.Auth.Method,
		LogLevel:   s.cfg.Logging.Level,
	}
}

// Method returns the configured Web UI authentication method.
func (s *Service) Method() domain.AuthMethod {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Auth.Method
}

// AdminUsername returns the configured forms-auth admin username (empty if not configured).
func (s *Service) AdminUsername(ctx context.Context) string {
	username, _, err := s.loadAdminCredentials(ctx)
	if err != nil {
		return ""
	}
	return username
}

// UpdateAdminCredentials creates or updates the forms-auth admin username and optional password.
func (s *Service) UpdateAdminCredentials(ctx context.Context, username, password string) error {
	cleanUser := strings.TrimSpace(username)
	if len(cleanUser) < minUsernameLen || len(cleanUser) > maxUsernameLen {
		return fmt.Errorf("%w: username must be %d-%d characters", domain.ErrInvalidInput, minUsernameLen, maxUsernameLen)
	}

	existingUser, existingHash, err := s.loadAdminCredentials(ctx)
	if err != nil {
		return err
	}

	hash := existingHash
	if password != "" {
		hashed, hErr := HashPassword(password)
		if hErr != nil {
			return fmt.Errorf("%w: %w", domain.ErrInvalidInput, hErr)
		}
		hash = hashed
	} else if existingUser == "" || existingHash == "" {
		return fmt.Errorf("%w: password is required when creating the administrator account", domain.ErrInvalidInput)
	}

	return s.saveAdminCredentials(ctx, cleanUser, hash)
}

func (s *Service) saveAdminCredentials(ctx context.Context, username, hash string) error {
	row, err := s.store.WriteClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		if !ent.IsNotFound(err) {
			return fmt.Errorf("query app settings: %w", err)
		}
		if _, cErr := s.store.WriteClient().AppSetting.Create().
			SetSingletonKey(defaultSingletonKey).
			SetAuthUsername(username).
			SetAuthPasswordHash(hash).
			Save(ctx); cErr != nil {
			return fmt.Errorf("create admin credentials: %w", cErr)
		}
		return nil
	}

	if _, uErr := s.store.WriteClient().AppSetting.UpdateOneID(row.ID).
		SetAuthUsername(username).
		SetAuthPasswordHash(hash).
		Save(ctx); uErr != nil {
		return fmt.Errorf("update admin credentials: %w", uErr)
	}
	return nil
}

// ValidateBootstrapSettings validates editable bootstrap fields before any side effects occur.
func (s *Service) ValidateBootstrapSettings(addr, baseURL, logLevel string, authMethod domain.AuthMethod) error {
	s.cfgMu.RLock()
	candidate := *s.cfg
	s.cfgMu.RUnlock()

	if cleanAddr := strings.TrimSpace(addr); cleanAddr != "" {
		candidate.Server.Addr = cleanAddr
	}
	candidate.Server.BaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if candidate.Server.BaseURL != "" {
		if err := domain.ValidateHTTPURL(candidate.Server.BaseURL); err != nil {
			return fmt.Errorf("%w: application URL: %w", domain.ErrInvalidInput, err)
		}
	}
	candidate.Logging.Level = strings.ToLower(strings.TrimSpace(logLevel))
	candidate.Auth.Method = authMethod
	return candidate.Validate()
}

// UpdateBootstrapSettings validates and atomically persists Host, Security Auth Method, and Logging Level to config.toml.
func (s *Service) UpdateBootstrapSettings(addr, baseURL, logLevel string, authMethod domain.AuthMethod) (restartRequired bool, err error) {
	if err := s.ValidateBootstrapSettings(addr, baseURL, logLevel, authMethod); err != nil {
		return false, err
	}

	cleanAddr := strings.TrimSpace(addr)
	cleanBaseURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	cleanLevel := strings.ToLower(strings.TrimSpace(logLevel))

	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	prevAddr := s.cfg.Server.Addr
	prevBaseURL := s.cfg.Server.BaseURL
	prevLevel := s.cfg.Logging.Level
	prevAuth := s.cfg.Auth.Method

	if cleanAddr != "" {
		s.cfg.Server.Addr = cleanAddr
	}
	s.cfg.Server.BaseURL = cleanBaseURL
	s.cfg.Logging.Level = cleanLevel
	s.cfg.Auth.Method = authMethod

	if err := s.cfg.Save(); err != nil {
		s.cfg.Server.Addr = prevAddr
		s.cfg.Server.BaseURL = prevBaseURL
		s.cfg.Logging.Level = prevLevel
		s.cfg.Auth.Method = prevAuth
		return false, fmt.Errorf("persist general settings: %w", err)
	}

	return s.cfg.Server.Addr != prevAddr || s.cfg.Server.BaseURL != prevBaseURL, nil
}

// HasAdminUser reports whether a forms-auth admin username and password hash exist in SQLite.
func (s *Service) HasAdminUser(ctx context.Context) (bool, error) {
	username, hash, err := s.loadAdminCredentials(ctx)
	if err != nil {
		return false, err
	}

	return username != "" && hash != "", nil
}

// SetupAdmin configures the initial single-admin username and Argon2id password hash.
func (s *Service) SetupAdmin(ctx context.Context, username, password string) error {
	cleanUser := strings.TrimSpace(username)
	if len(cleanUser) < minUsernameLen || len(cleanUser) > maxUsernameLen {
		return fmt.Errorf("%w: username must be %d-%d characters", domain.ErrInvalidInput, minUsernameLen, maxUsernameLen)
	}

	exists, err := s.HasAdminUser(ctx)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("%w: admin user is already configured", domain.ErrConflict)
	}

	hash, err := HashPassword(password)
	if err != nil {
		return fmt.Errorf("%w: %w", domain.ErrInvalidInput, err)
	}

	return s.saveAdminCredentials(ctx, cleanUser, hash)
}

// AuthenticateUser verifies credentials under per-IP rate limiting and creates a persistent SQLite session.
func (s *Service) AuthenticateUser(ctx context.Context, clientIP, username, password, userAgent string) (string, error) {
	if !s.rateLimiter.Allow(clientIP) {
		return "", domain.ErrRateLimited
	}

	ok, err := s.verifyAdminCredentials(ctx, username, password)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", domain.ErrUnauthorized
	}

	return s.createSession(ctx, strings.TrimSpace(username), userAgent)
}

// ValidateSession checks a raw session cookie token against SQLite via Ent and returns the username.
func (s *Service) ValidateSession(ctx context.Context, rawToken string) (string, error) {
	trimmed := strings.TrimSpace(rawToken)
	if len(trimmed) < 32 {
		return "", domain.ErrUnauthorized
	}

	sess, err := s.store.ReadClient().UserSession.Query().
		Where(usersession.TokenHashEQ(hashSessionToken(trimmed))).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return "", domain.ErrUnauthorized
		}

		return "", fmt.Errorf("query user session: %w", err)
	}

	if time.Now().UTC().After(sess.ExpiresAt.UTC()) {
		_ = s.DeleteSession(ctx, trimmed)
		return "", domain.ErrUnauthorized
	}

	return sess.Username, nil
}

// DeleteSession revokes a single session token from SQLite.
func (s *Service) DeleteSession(ctx context.Context, rawToken string) error {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return nil
	}

	if _, err := s.store.WriteClient().UserSession.Delete().
		Where(usersession.TokenHashEQ(hashSessionToken(trimmed))).
		Exec(ctx); err != nil {
		return fmt.Errorf("delete user session: %w", err)
	}

	return nil
}

// PurgeExpiredSessions removes expired rows from user_sessions and returns the number deleted.
func (s *Service) PurgeExpiredSessions(ctx context.Context) (int, error) {
	n, err := s.store.WriteClient().UserSession.Delete().
		Where(usersession.ExpiresAtLTE(time.Now().UTC())).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("purge expired sessions: %w", err)
	}

	return n, nil
}

// APIKey returns the currently active instance API key.
func (s *Service) APIKey() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Auth.APIKey
}

// RegenerateAPIKey generates a fresh 64-char hex API key and persists it atomically to config.toml.
func (s *Service) RegenerateAPIKey() (string, error) {
	next, err := config.GenerateAPIKey()
	if err != nil {
		return "", err
	}

	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	prev := s.cfg.Auth.APIKey
	s.cfg.Auth.APIKey = next
	if err := s.cfg.Save(); err != nil {
		s.cfg.Auth.APIKey = prev
		return "", fmt.Errorf("persist regenerated api key: %w", err)
	}
	return next, nil
}

// VerifyAPIKey compares a candidate API key against the configured API key in constant time.
func (s *Service) VerifyAPIKey(candidate string) bool {
	s.cfgMu.RLock()
	expected := s.cfg.Auth.APIKey
	s.cfgMu.RUnlock()
	if expected == "" || candidate == "" {
		return false
	}

	return subtle.ConstantTimeCompare([]byte(candidate), []byte(expected)) == 1
}

// VerifyOPDSBasic verifies HTTP Basic credentials for /opds/* readers:
// accepts the API key as password (or username), or valid forms-auth admin credentials
// when auth.method is "forms".
func (s *Service) VerifyOPDSBasic(ctx context.Context, clientIP, username, password string) bool {
	if s.VerifyAPIKey(password) || s.VerifyAPIKey(username) {
		return true
	}

	if s.Method() != domain.AuthForms {
		return false
	}

	if !s.rateLimiter.Allow(clientIP) {
		return false
	}

	ok, err := s.verifyAdminCredentials(ctx, username, password)
	return err == nil && ok
}

// IsLikelyPublicExposure reports whether auth.method is none/external while host or base_url looks public.
func (s *Service) IsLikelyPublicExposure(reqHost, xForwardedFor string) bool {
	snap := s.BootstrapSnapshot()
	if snap.AuthMethod == domain.AuthForms {
		return false
	}

	if snap.BaseURL != "" {
		if parsed, err := url.Parse(snap.BaseURL); err == nil {
			if isPublicHost(parsed.Hostname()) {
				return true
			}
		}
	}

	if strings.TrimSpace(xForwardedFor) != "" {
		first := strings.TrimSpace(strings.Split(xForwardedFor, ",")[0])
		if addr, err := netip.ParseAddr(first); err == nil && !isPrivateOrLocalAddr(addr) {
			return true
		}
	}

	host := reqHost
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		host = h
	}

	return isPublicHost(host)
}

func (s *Service) verifyAdminCredentials(ctx context.Context, username, password string) (bool, error) {
	storedUser, storedHash, err := s.loadAdminCredentials(ctx)
	if err != nil {
		return false, err
	}

	if storedUser == "" || storedHash == "" {
		// Run dummy Argon2id check to keep failure timing consistent.
		_, _ = VerifyPassword(password, s.dummyHash)
		return false, nil
	}

	userMatch := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(username)), []byte(storedUser)) == 1
	passMatch, err := VerifyPassword(password, storedHash)
	if err != nil {
		return false, fmt.Errorf("verify admin password: %w", err)
	}

	return userMatch && passMatch, nil
}

func (s *Service) loadAdminCredentials(ctx context.Context) (username, hash string, err error) {
	row, err := s.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return "", "", nil
		}

		return "", "", fmt.Errorf("load admin credentials: %w", err)
	}

	return row.AuthUsername, row.AuthPasswordHash, nil
}

func (s *Service) createSession(ctx context.Context, username, userAgent string) (string, error) {
	rawBytes := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(rawBytes); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}

	rawToken := hex.EncodeToString(rawBytes)
	expiresAt := time.Now().UTC().Add(sessionTTL)

	if len(userAgent) > maxUserAgentLen {
		userAgent = userAgent[:maxUserAgentLen]
	}

	if _, err := s.store.WriteClient().UserSession.Create().
		SetTokenHash(hashSessionToken(rawToken)).
		SetUsername(username).
		SetUserAgent(userAgent).
		SetExpiresAt(expiresAt).
		Save(ctx); err != nil {
		return "", fmt.Errorf("insert user session: %w", err)
	}

	return rawToken, nil
}

func hashSessionToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func isPublicHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".lan") {
		return false
	}

	if addr, err := netip.ParseAddr(h); err == nil {
		return !isPrivateOrLocalAddr(addr)
	}

	// Single-label Docker/LAN hostnames (e.g., "chaptercity") are treated as private.
	return strings.Contains(h, ".")
}

func isPrivateOrLocalAddr(addr netip.Addr) bool {
	u := addr.Unmap()
	return u.IsLoopback() || u.IsPrivate() || u.IsLinkLocalUnicast() || u.IsLinkLocalMulticast() || u.IsUnspecified()
}
