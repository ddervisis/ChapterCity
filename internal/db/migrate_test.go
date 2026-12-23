package db

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestPreMigrationBackupCreatedOnUpgrade(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "chaptercity.db")

	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Fresh DB migration should not create a pre-migrate backup.
	backupDir := filepath.Join(dir, "backups", "pre-migrate")
	if _, statErr := os.Stat(backupDir); !os.IsNotExist(statErr) {
		t.Fatalf("fresh install should not create pre-migrate backup, stat err = %v", statErr)
	}

	// Applying a newer migration on an already-migrated DB must snapshot first.
	upgradeFS := fstest.MapFS{
		"20261223220109_init_auth_settings.sql": {
			Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n"),
		},
		"20261224000001_test_upgrade.sql": {
			Data: []byte("-- +goose Up\nCREATE TABLE test_upgrade (id INTEGER PRIMARY KEY);\n-- +goose Down\nDROP TABLE test_upgrade;\n"),
		},
	}

	if err := store.runMigrationsFS(ctx, upgradeFS); err != nil {
		t.Fatalf("runMigrationsFS(upgrade): %v", err)
	}

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("ReadDir(pre-migrate): %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("len(pre-migrate backups) = %d, want 1", len(entries))
	}
}
