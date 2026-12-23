package db_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/ent/appsetting"
)

func TestOpenConfiguresSplitPoolsAndPragmas(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "chaptercity.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Errorf("Close() error = %v", closeErr)
		}
	})

	var journalMode string
	if err := store.Write().QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var foreignKeys int
	if err := store.Write().QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&foreignKeys); err != nil {
		t.Fatalf("query foreign_keys: %v", err)
	}
	if foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
	}

	var queryOnly int
	if err := store.Read().QueryRowContext(ctx, "PRAGMA query_only;").Scan(&queryOnly); err != nil {
		t.Fatalf("query query_only: %v", err)
	}
	if queryOnly != 1 {
		t.Fatalf("read pool query_only = %d, want 1", queryOnly)
	}

	if err := store.HealthCheck(ctx); err != nil {
		t.Fatalf("HealthCheck() error = %v", err)
	}
}

func TestSplitEntClientsAndBackupTo(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "chaptercity.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// ReadClient must reject Ent mutations because its pool has query_only=ON.
	if _, err := store.ReadClient().AppSetting.Create().
		SetSingletonKey("default").
		SetAuthUsername("blocked").
		Save(ctx); err == nil {
		t.Fatal("ReadClient permitted Ent create; expected query_only error")
	}

	// WriteClient creates and ReadClient reads back through Ent.
	if _, err := store.WriteClient().AppSetting.Create().
		SetSingletonKey("default").
		SetAuthUsername("admin").
		Save(ctx); err != nil {
		t.Fatalf("WriteClient AppSetting create: %v", err)
	}

	row, err := store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ("default")).
		Only(ctx)
	if err != nil {
		t.Fatalf("ReadClient AppSetting query: %v", err)
	}
	if row.AuthUsername != "admin" {
		t.Fatalf("AuthUsername = %q, want admin", row.AuthUsername)
	}

	// BackupTo creates a 0600 online snapshot via VACUUM INTO.
	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if err := store.BackupTo(ctx, backupPath); err != nil {
		t.Fatalf("BackupTo() error = %v", err)
	}
	info, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("backup mode = %o, want 0600", perm)
	}
}

func TestSplitPoolsHandleConcurrentEntReadsAndWrites(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "concurrent.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	var wg sync.WaitGroup
	errCh := make(chan error, 40)

	for i := range 20 {
		wg.Go(func() {
			token := fmt.Sprintf("token-%02d-%s", i, strings.Repeat("a", 32))
			if _, saveErr := store.WriteClient().UserSession.Create().
				SetTokenHash(token).
				SetUsername("admin").
				SetExpiresAt(time.Now().UTC().Add(time.Hour)).
				Save(ctx); saveErr != nil {
				errCh <- saveErr
			}
		})
	}

	for range 20 {
		wg.Go(func() {
			if _, qErr := store.ReadClient().UserSession.Query().Count(ctx); qErr != nil {
				errCh <- qErr
			}
		})
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent ent operation failed: %v", err)
	}
}
