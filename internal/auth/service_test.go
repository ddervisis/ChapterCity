package auth_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/time/rate"

	"github.com/ddervisis/ChapterCity/internal/auth"
	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

func newTestAuthService(t *testing.T, method domain.AuthMethod) (*auth.Service, *config.Config) {
	t.Helper()

	dir := t.TempDir()
	cfg, err := config.Load(func(k string) string {
		switch k {
		case "CONFIG_DIR":
			return dir
		case "CHAPTERCITY_AUTH_METHOD":
			return string(method)
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	store, err := db.Open(context.Background(), filepath.Join(dir, "chaptercity.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	svc, err := auth.NewService(cfg, store)
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}

	return svc, cfg
}

func TestArgon2idHashAndVerify(t *testing.T) {
	t.Parallel()

	hash, err := auth.HashPassword("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	ok, err := auth.VerifyPassword("correct-horse-battery-staple", hash)
	if err != nil || !ok {
		t.Fatalf("VerifyPassword(correct) = %v, %v; want true, nil", ok, err)
	}

	ok, err = auth.VerifyPassword("wrong-password-123", hash)
	if err != nil || ok {
		t.Fatalf("VerifyPassword(wrong) = %v, %v; want false, nil", ok, err)
	}

	if _, err := auth.HashPassword("short"); err == nil {
		t.Fatal("HashPassword(short) succeeded, want error")
	}
}

func TestFormsAuthSessionLifecycle(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _ := newTestAuthService(t, domain.AuthForms)

	hasAdmin, err := svc.HasAdminUser(ctx)
	if err != nil || hasAdmin {
		t.Fatalf("HasAdminUser() = %v, %v; want false, nil", hasAdmin, err)
	}

	if err := svc.SetupAdmin(ctx, "admin", "very-secure-password-123"); err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}

	if err := svc.SetupAdmin(ctx, "admin2", "another-secure-password"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate SetupAdmin err = %v, want ErrConflict", err)
	}

	token, err := svc.AuthenticateUser(ctx, "10.0.0.1", "admin", "very-secure-password-123", "TestAgent/1.0")
	if err != nil {
		t.Fatalf("AuthenticateUser(valid): %v", err)
	}

	user, err := svc.ValidateSession(ctx, token)
	if err != nil || user != "admin" {
		t.Fatalf("ValidateSession() = %q, %v; want admin, nil", user, err)
	}

	if err := svc.DeleteSession(ctx, token); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := svc.ValidateSession(ctx, token); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("ValidateSession(revoked) err = %v, want ErrUnauthorized", err)
	}
}

func TestFormsAuthRateLimitAndAPIKeys(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, cfg := newTestAuthService(t, domain.AuthForms)
	if err := svc.SetupAdmin(ctx, "admin", "very-secure-password-123"); err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}

	for range 5 {
		_, authErr := svc.AuthenticateUser(ctx, "192.168.1.99", "admin", "wrong-password-999", "Bot")
		if !errors.Is(authErr, domain.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized before limit, got %v", authErr)
		}
	}
	if _, authErr := svc.AuthenticateUser(ctx, "192.168.1.99", "admin", "wrong-password-999", "Bot"); !errors.Is(authErr, domain.ErrRateLimited) {
		t.Fatalf("6th attempt err = %v, want ErrRateLimited", authErr)
	}

	if !svc.VerifyAPIKey(cfg.Auth.APIKey) {
		t.Fatal("VerifyAPIKey(valid) = false, want true")
	}
	if svc.VerifyAPIKey("wrong-key") {
		t.Fatal("VerifyAPIKey(wrong) = true, want false")
	}
	if !svc.VerifyOPDSBasic(ctx, "10.0.0.2", "reader", cfg.Auth.APIKey) {
		t.Fatal("VerifyOPDSBasic(apikey) = false, want true")
	}
	if !svc.VerifyOPDSBasic(ctx, "10.0.0.3", "admin", "very-secure-password-123") {
		t.Fatal("VerifyOPDSBasic(admin creds) = false, want true")
	}

	assertAPIKeyRotation(t, svc)
}

func assertAPIKeyRotation(t *testing.T, svc *auth.Service) {
	t.Helper()
	oldKey := svc.APIKey()
	newKey, err := svc.RegenerateAPIKey()
	if err != nil || len(newKey) != 64 || newKey == oldKey {
		t.Fatalf("RegenerateAPIKey = %q, err=%v (old=%q)", newKey, err, oldKey)
	}
	if svc.VerifyAPIKey(oldKey) {
		t.Fatal("old API key should be rejected after rotation")
	}
	if !svc.VerifyAPIKey(newKey) {
		t.Fatal("new API key should be accepted after rotation")
	}
}

func TestLoginRateLimiterIsolation(t *testing.T) {
	t.Parallel()

	lim := auth.NewLoginRateLimiterWithParams(rate.Limit(0.001), 2)
	if !lim.Allow("1.2.3.4") {
		t.Fatal("1st attempt for 1.2.3.4 should be allowed")
	}
	if !lim.Allow("1.2.3.4") {
		t.Fatal("2nd attempt for 1.2.3.4 should be allowed")
	}
	if lim.Allow("1.2.3.4") {
		t.Fatal("3rd attempt for 1.2.3.4 should be blocked")
	}
	if !lim.Allow("5.6.7.8") {
		t.Fatal("separate IP 5.6.7.8 should not be affected")
	}
}

func TestIsLikelyPublicExposure(t *testing.T) {
	t.Parallel()

	svcNone, _ := newTestAuthService(t, domain.AuthNone)
	if svcNone.IsLikelyPublicExposure("localhost:8080", "") {
		t.Fatal("localhost should not be flagged as public exposure")
	}
	if svcNone.IsLikelyPublicExposure("192.168.1.20:8080", "") {
		t.Fatal("RFC1918 host should not be flagged as public exposure")
	}
	if !svcNone.IsLikelyPublicExposure("manga.example.com", "") {
		t.Fatal("public FQDN with auth=none should be flagged as public exposure")
	}
	if !svcNone.IsLikelyPublicExposure("localhost:8080", "203.0.113.5") {
		t.Fatal("public X-Forwarded-For with auth=none should be flagged as public exposure")
	}

	svcForms, _ := newTestAuthService(t, domain.AuthForms)
	if svcForms.IsLikelyPublicExposure("manga.example.com", "203.0.113.5") {
		t.Fatal("auth=forms should not be flagged as public exposure")
	}
}
