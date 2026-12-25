package notify

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	ccrypto "github.com/ddervisis/ChapterCity/internal/crypto"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

// Service manages Connection CRUD, AES-256-GCM secret encryption, and event dispatching.
type Service struct {
	repo       Repository
	cipher     *ccrypto.Cipher
	publicHTTP *http.Client
	localHTTP  *http.Client
	logger     *slog.Logger
}

// NewService constructs the notification & library-trigger Connections service.
func NewService(repo Repository, cipher *ccrypto.Cipher, publicHTTP, localHTTP *http.Client, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		repo:       repo,
		cipher:     cipher,
		publicHTTP: publicHTTP,
		localHTTP:  localHTTP,
		logger:     logger,
	}
}

// ListConnections returns all configured Connections with secrets & Discord webhook tokens masked.
func (s *Service) ListConnections(ctx context.Context) ([]ConnectionSummary, error) {
	rows, err := s.repo.ListConnections(ctx)
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	out := make([]ConnectionSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, toSummary(r))
	}
	return out, nil
}

// CreateConnection validates and persists a new Connection with AES-256-GCM encrypted credentials
// (including full Discord webhook URLs containing embedded secret tokens).
func (s *Service) CreateConnection(ctx context.Context, in ConnectionInput) (*ConnectionSummary, error) {
	clean, err := validateConnectionInput(in, false)
	if err != nil {
		return nil, err
	}
	secretToEncrypt, storedURL := splitSecretAndStoredURL(clean)
	enc, err := s.encryptSecret(secretToEncrypt)
	if err != nil {
		return nil, err
	}

	created, err := s.repo.CreateConnection(ctx, ConnectionRecord{
		Name:          clean.Name,
		Kind:          clean.Kind,
		Enabled:       clean.Enabled,
		OnGrab:        clean.OnGrab,
		OnImport:      clean.OnImport,
		OnUpgrade:     clean.OnUpgrade,
		OnHealthIssue: clean.OnHealthIssue,
		Config:        buildConfigMap(clean, storedURL),
		SecretsEnc:    enc,
	})
	if err != nil {
		return nil, err
	}
	sum := toSummary(*created)
	return &sum, nil
}

// UpdateConnection updates an existing Connection, preserving stored secrets (and masked Discord webhook URLs) when unchanged.
func (s *Service) UpdateConnection(ctx context.Context, id uuid.UUID, in ConnectionInput) (*ConnectionSummary, error) {
	existing, err := s.repo.GetConnection(ctx, id)
	if err != nil {
		return nil, err
	}

	preserveDiscordURL := existing.Kind == KindDiscord && in.Kind == KindDiscord &&
		(strings.TrimSpace(in.URL) == "" || strings.Contains(in.URL, "REDACTED")) &&
		existing.SecretsEnc != ""
	clean, err := validateConnectionInput(in, preserveDiscordURL)
	if err != nil {
		return nil, err
	}

	enc, storedURL, err := s.resolveUpdatedSecrets(clean, existing, preserveDiscordURL)
	if err != nil {
		return nil, err
	}

	updated, err := s.repo.UpdateConnection(ctx, ConnectionRecord{
		ID:            id,
		Name:          clean.Name,
		Kind:          clean.Kind,
		Enabled:       clean.Enabled,
		OnGrab:        clean.OnGrab,
		OnImport:      clean.OnImport,
		OnUpgrade:     clean.OnUpgrade,
		OnHealthIssue: clean.OnHealthIssue,
		Config:        buildConfigMap(clean, storedURL),
		SecretsEnc:    enc,
	})
	if err != nil {
		return nil, err
	}
	sum := toSummary(*updated)
	return &sum, nil
}

// DeleteConnection removes a Connection from SQLite.
func (s *Service) DeleteConnection(ctx context.Context, id uuid.UUID) error {
	return s.repo.DeleteConnection(ctx, id)
}

// TestConnection verifies connectivity and authentication against a saved Connection.
func (s *Service) TestConnection(ctx context.Context, id uuid.UUID) error {
	row, err := s.repo.GetConnection(ctx, id)
	if err != nil {
		return err
	}
	ad, err := s.adapterForRow(*row)
	if err != nil {
		return err
	}
	return ad.Test(ctx)
}

// Dispatch fans out an Event to all enabled Connections subscribed to ev (best-effort, bounded timeout).
func (s *Service) Dispatch(ctx context.Context, ev Event) {
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now().UTC()
	}
	dispatchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notifyTimeout)
	defer cancel()

	rows, err := s.repo.ListEnabledConnections(dispatchCtx)
	if err != nil || len(rows) == 0 {
		return
	}

	var wg sync.WaitGroup
	for _, row := range rows {
		if !rowSubscribes(row, ev) {
			continue
		}
		r := row
		wg.Go(func() {
			ad, aErr := s.adapterForRow(r)
			if aErr != nil {
				s.logger.Warn("connection adapter init failed", slog.String("connection", r.Name), slog.String("error", aErr.Error()))
				return
			}
			if sErr := ad.Send(dispatchCtx, ev); sErr != nil {
				s.logger.Warn("connection dispatch failed",
					slog.String("connection", r.Name),
					slog.String("kind", string(r.Kind)),
					slog.String("event", string(ev.Kind)),
					slog.String("error", sErr.Error()),
				)
			}
		})
	}
	wg.Wait()
}

func rowSubscribes(r ConnectionRecord, ev Event) bool {
	switch ev.Kind {
	case EventGrab:
		return r.OnGrab
	case EventImport:
		return r.OnImport
	case EventUpgrade:
		return r.OnUpgrade || (ev.AlsoImported && r.OnImport)
	case EventHealthIssue:
		return r.OnHealthIssue
	case EventTest:
		return true
	default:
		return false
	}
}

func (s *Service) adapterForRow(row ConnectionRecord) (sender, error) {
	sec, err := s.decryptSecret(row.SecretsEnc)
	if err != nil {
		return nil, fmt.Errorf("decrypt connection secret: %w", err)
	}
	targetURL := cfgString(row.Config, "url")
	if row.Kind == KindDiscord && sec != "" {
		// Discord webhook URLs carry embedded secret tokens and are stored encrypted in SecretsEnc.
		targetURL = sec
		sec = ""
	}
	cfg := adapterConfig{
		URL:       targetURL,
		LibraryID: cfgString(row.Config, "library_id"),
		Topic:     cfgString(row.Config, "topic"),
		Username:  cfgString(row.Config, "username"),
		Secret:    sec,
	}
	return buildAdapter(row.Kind, cfg, s.publicHTTP, s.localHTTP)
}

func (s *Service) encryptSecret(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || s.cipher == nil {
		return "", nil
	}
	return s.cipher.Encrypt(trimmed)
}

func (s *Service) decryptSecret(enc string) (string, error) {
	if strings.TrimSpace(enc) == "" || s.cipher == nil {
		return "", nil
	}
	return s.cipher.Decrypt(enc)
}

func (s *Service) resolveUpdatedSecrets(clean ConnectionInput, existing *ConnectionRecord, preserveDiscordURL bool) (enc, storedURL string, err error) {
	sameKind := existing.Kind == clean.Kind
	if clean.Kind == KindDiscord {
		if preserveDiscordURL && sameKind {
			return existing.SecretsEnc, cfgString(existing.Config, "url"), nil
		}
		enc, err = s.encryptSecret(clean.URL)
		return enc, MaskSecretURL(clean.URL), err
	}
	if clean.Secret != "" {
		enc, err = s.encryptSecret(clean.Secret)
		return enc, clean.URL, err
	}
	if !sameKind {
		// Never reuse an encrypted secret (e.g. a Discord webhook URL) across different connection kinds.
		return "", clean.URL, nil
	}
	return existing.SecretsEnc, clean.URL, nil
}

func splitSecretAndStoredURL(in ConnectionInput) (secret, storedURL string) {
	if in.Kind == KindDiscord {
		return in.URL, MaskSecretURL(in.URL)
	}
	return in.Secret, in.URL
}

func validateConnectionInput(in ConnectionInput, skipURLValidation bool) (ConnectionInput, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	out.Kind = ConnectionKind(strings.ToLower(strings.TrimSpace(string(in.Kind))))
	out.URL = strings.TrimSpace(in.URL)
	out.LibraryID = strings.TrimSpace(in.LibraryID)
	out.Topic = strings.TrimSpace(in.Topic)
	out.Username = strings.TrimSpace(in.Username)
	out.Secret = strings.TrimSpace(in.Secret)

	if out.Name == "" {
		return ConnectionInput{}, fmt.Errorf("%w: connection name is required", domain.ErrInvalidInput)
	}
	if !out.Kind.Valid() {
		return ConnectionInput{}, fmt.Errorf("%w: unsupported connection kind %q", domain.ErrInvalidInput, out.Kind)
	}
	if !skipURLValidation {
		if err := domain.ValidateHTTPURL(out.URL); err != nil {
			return ConnectionInput{}, err
		}
	}
	if out.Kind == KindNtfy && out.Topic == "" {
		return ConnectionInput{}, fmt.Errorf("%w: ntfy topic is required", domain.ErrInvalidInput)
	}
	return out, nil
}

func buildConfigMap(in ConnectionInput, storedURL string) map[string]any {
	m := map[string]any{"url": storedURL}
	if in.LibraryID != "" {
		m["library_id"] = in.LibraryID
	}
	if in.Topic != "" {
		m["topic"] = in.Topic
	}
	if in.Username != "" {
		m["username"] = in.Username
	}
	return m
}

func toSummary(r ConnectionRecord) ConnectionSummary {
	rawURL := cfgString(r.Config, "url")
	if r.Kind == KindDiscord {
		rawURL = MaskSecretURL(rawURL)
	}
	return ConnectionSummary{
		ID:            r.ID,
		Name:          r.Name,
		Kind:          r.Kind,
		Enabled:       r.Enabled,
		OnGrab:        r.OnGrab,
		OnImport:      r.OnImport,
		OnUpgrade:     r.OnUpgrade,
		OnHealthIssue: r.OnHealthIssue,
		URL:           rawURL,
		LibraryID:     cfgString(r.Config, "library_id"),
		Topic:         cfgString(r.Config, "topic"),
		Username:      cfgString(r.Config, "username"),
		HasSecret:     strings.TrimSpace(r.SecretsEnc) != "",
	}
}

func cfgString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}
