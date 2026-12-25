package notify_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	ccrypto "github.com/ddervisis/ChapterCity/internal/crypto"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/notify"
)

type mockNotifyHits struct {
	komga   atomic.Int32
	kavita  atomic.Int32
	discord atomic.Int32
	ntfy    atomic.Int32
	webhook atomic.Int32
}

func newMockNotifyServer(t *testing.T) (*httptest.Server, *mockNotifyHits) {
	t.Helper()
	hits := &mockNotifyHits{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/libraries":
			writeIfHeader(w, r.Header.Get("X-API-Key") == "komga-secret", `[{"id":"lib-1"}]`)
		case "/api/v1/libraries/lib-1/scan":
			hits.komga.Add(1)
			w.WriteHeader(http.StatusAccepted)
		case "/api/Plugin/authenticate":
			writeIfHeader(w, r.URL.Query().Get("apiKey") == "kavita-secret", `{"token":"jwt-ok"}`)
		case "/api/Library/libraries":
			writeIfHeader(w, r.Header.Get("Authorization") == "Bearer jwt-ok", `[{"id":1}]`)
		case "/api/Library/scan-all":
			if r.Header.Get("Authorization") != "Bearer jwt-ok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			hits.kavita.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/api/webhooks/12345/super-secret-token":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			hits.discord.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case "/chaptercity-alerts":
			if r.Header.Get("Authorization") != "Bearer ntfy-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			hits.ntfy.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/webhook":
			if r.Header.Get("Authorization") != "Bearer hook-secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			hits.webhook.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

func writeIfHeader(w http.ResponseWriter, ok bool, payload string) {
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_, _ = w.Write([]byte(payload))
}

func TestConnectionsCRUDTestAndDispatch(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	tmpDir := t.TempDir()
	store, err := db.Open(ctx, filepath.Join(tmpDir, "notify.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	key, err := ccrypto.LoadOrGenerateKey(tmpDir, "")
	if err != nil {
		t.Fatalf("LoadOrGenerateKey: %v", err)
	}
	cipher, err := ccrypto.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}

	srv, hits := newMockNotifyServer(t)
	svc := notify.NewService(db.NewConnectionRepository(store), cipher, srv.Client(), srv.Client(), nil)

	assertConnectionsCRUD(t, svc, srv.URL)
	assertConnectionsDispatch(t, svc, hits)
}

func assertConnectionsCRUD(t *testing.T, svc *notify.Service, baseURL string) {
	t.Helper()
	ctx := t.Context()

	conns := []notify.ConnectionInput{
		{Name: "Local Komga", Kind: notify.KindKomga, Enabled: true, OnImport: true, OnUpgrade: true, URL: baseURL, Secret: "komga-secret"},
		{Name: "Local Kavita", Kind: notify.KindKavita, Enabled: true, OnImport: true, OnUpgrade: false, URL: baseURL, Secret: "kavita-secret"},
		{Name: "Discord", Kind: notify.KindDiscord, Enabled: true, OnGrab: true, OnImport: true, URL: baseURL + "/api/webhooks/12345/super-secret-token"},
		{Name: "Ntfy", Kind: notify.KindNtfy, Enabled: true, OnImport: true, URL: baseURL, Topic: "chaptercity-alerts", Secret: "ntfy-token"},
		{Name: "Hook", Kind: notify.KindWebhook, Enabled: true, OnGrab: true, OnImport: true, URL: baseURL + "/webhook", Secret: "hook-secret"},
	}
	for _, in := range conns {
		row, cErr := svc.CreateConnection(ctx, in)
		if cErr != nil {
			t.Fatalf("CreateConnection(%s): %v", in.Name, cErr)
		}
		if in.Kind == notify.KindDiscord && (strings.Contains(row.URL, "super-secret-token") || !strings.Contains(row.URL, "REDACTED")) {
			t.Fatalf("Discord webhook URL not masked in summary: %q", row.URL)
		}
		if tErr := svc.TestConnection(ctx, row.ID); tErr != nil {
			t.Fatalf("TestConnection(%s): %v", in.Name, tErr)
		}
	}

	if masked := notify.MaskSecretURL("http://kavita:5000/api/Plugin/authenticate?apiKey=my-secret&pluginName=ChapterCity"); strings.Contains(masked, "my-secret") {
		t.Fatalf("MaskSecretURL leaked apiKey: %q", masked)
	}

	list, err := svc.ListConnections(ctx)
	if err != nil || len(list) != 5 {
		t.Fatalf("ListConnections = %d, err=%v", len(list), err)
	}
	if _, err := svc.UpdateConnection(ctx, list[0].ID, notify.ConnectionInput{
		Name:     list[0].Name,
		Kind:     list[0].Kind,
		Enabled:  true,
		OnImport: true,
		URL:      list[0].URL,
		Topic:    list[0].Topic,
	}); err != nil {
		t.Fatalf("UpdateConnection blank secret: %v", err)
	}
	if err := svc.TestConnection(ctx, list[0].ID); err != nil {
		t.Fatalf("TestConnection after blank secret update: %v", err)
	}

	assertKindSwitchClearsSecret(t, svc, list, baseURL)
}

func assertKindSwitchClearsSecret(t *testing.T, svc *notify.Service, list []notify.ConnectionSummary, baseURL string) {
	t.Helper()
	ctx := t.Context()

	// Switching Kind (Discord -> Webhook) with blank secret must clear stored encrypted webhook URL.
	for _, cn := range list {
		if cn.Kind != notify.KindDiscord {
			continue
		}
		updated, uErr := svc.UpdateConnection(ctx, cn.ID, notify.ConnectionInput{
			Name:    cn.Name,
			Kind:    notify.KindWebhook,
			Enabled: false,
			URL:     baseURL + "/webhook",
		})
		if uErr != nil || updated.HasSecret {
			t.Fatalf("Kind switch Discord->Webhook should clear secret, got %+v, err=%v", updated, uErr)
		}
		if _, rErr := svc.UpdateConnection(ctx, cn.ID, notify.ConnectionInput{
			Name:     cn.Name,
			Kind:     notify.KindDiscord,
			Enabled:  true,
			OnGrab:   true,
			OnImport: true,
			URL:      baseURL + "/api/webhooks/12345/super-secret-token",
		}); rErr != nil {
			t.Fatalf("restore Discord connection: %v", rErr)
		}
	}
}

func assertConnectionsDispatch(t *testing.T, svc *notify.Service, hits *mockNotifyHits) {
	t.Helper()
	ctx := t.Context()

	beforeDiscord, beforeNtfy, beforeHook := hits.discord.Load(), hits.ntfy.Load(), hits.webhook.Load()
	svc.Dispatch(ctx, notify.Event{
		Kind:         notify.EventUpgrade,
		AlsoImported: true,
		SeriesTitle:  "Starlight Almanac",
		ReleaseTitle: "Starlight Almanac Ch.1 [SampleGroup]",
		QualityLabel: "Direct Web Chapter",
		Message:      "Imported 1 file(s)",
	})
	if hits.komga.Load() != 1 || hits.kavita.Load() != 1 || hits.discord.Load() != beforeDiscord+1 || hits.ntfy.Load() != beforeNtfy+1 || hits.webhook.Load() != beforeHook+1 {
		t.Fatalf("unexpected dispatch counts (expected OnImport-only Kavita to fire once, Komga once): komga=%d kavita=%d discord=%d ntfy=%d hook=%d",
			hits.komga.Load(), hits.kavita.Load(), hits.discord.Load()-beforeDiscord, hits.ntfy.Load()-beforeNtfy, hits.webhook.Load()-beforeHook)
	}
}
